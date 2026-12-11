// Package llm 是 LLM 提供者的抽象层。
// 内部类型是 agentcore 唯一认识的格式；
// 每个适配器负责与对应厂商的 API 格式互转。
package llm

import (
	"context"
	"strings"
	"time"
)

// Role 表示对话中的参与者角色。
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ImageAttachment 是仅用于单次模型请求的图片输入，不持久化到会话消息表。
type ImageAttachment struct {
	MediaType  string
	Base64Data string
	Filename   string
}

// Message 是对话中的一轮。
type Message struct {
	Role               Role
	ReasoningContent   string
	ReasoningSignature string
	ReasoningBlocks    []ReasoningBlock  `json:"-"`
	ContextBlocks      string            `json:"-"` // 仅用于本地持久化与模型历史投影，不直接作为 provider 独立字段。
	Content            string            // 文本正文
	Images             []ImageAttachment `json:"-"` // 仅用于单次视觉模型请求，不持久化到 SQLite
	RequestID          string            // 仅用于本地持久化和 Face 关联，不发送给 provider
	ToolID             string            // 当 Role == RoleTool 时设置
	ToolCalls          []ToolCall        // 当 Role == RoleAssistant 且 LLM 返回了工具调用时设置
	CompactProjection  string            // 仅用于本地 Compact 来源投影，不发送给 provider
	Aborted            bool              `json:"-"` // 仅用于本地持久化与中断恢复展示，不发送给 provider
}

// ReasoningBlock 保留提供商签名绑定的单个思考块。
type ReasoningBlock struct {
	Text      string
	Signature string
	Redacted  string
}

// ToolDef 描述 LLM 可调用的工具。
type ToolDef struct {
	Name        string
	Description string
	// Parameters 是 JSON Schema 定义。
	// 后续选定了 schema 库后改用 *jsonschema.Schema。
	Parameters any
}

// ToolCall 是 LLM 返回的工具调用。
type ToolCall struct {
	ReasoningSignature string `json:"-"`
	ID                 string
	Name               string
	Args               string // JSON 字符串
}

// LLMRequest 是内部请求格式。
type LLMRequest struct {
	System          string // 会话系统提示词
	Messages        []Message
	Tools           []ToolDef
	ReasoningEffort string
	Temperature     float32
	MaxTokens       int
	// ResponseByteLimit 只在本地限制成功 HTTP 响应体，不序列化给 provider。
	ResponseByteLimit int64
	// StreamIdleTimeout 只在本地限制流式响应空闲超时，0 时使用上下文覆盖或 DefaultStreamIdleTimeout。
	StreamIdleTimeout time.Duration
}

// LLMResponse 是内部响应格式。
type LLMResponse struct {
	ReasoningContent   string
	ReasoningSignature string
	ReasoningBlocks    []ReasoningBlock `json:"-"`
	Content            string
	ToolCalls          []ToolCall
	FinishReason       string
	Usage              Usage
}

// Usage 记录单次 LLM 响应的真实 token 消耗与缓存命中统计。
// InputTokens 包含缓存读取和写入的 token。
type Usage struct {
	InputTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
	OutputTokens     int
}

// Provider 向 LLM 发请求并返回响应。
// 每个实现负责与对应厂商的 wire format 互转。
type Provider interface {
	Chat(ctx context.Context, req *LLMRequest) (*LLMResponse, error)
}

// TextDeltaFunc 接收一段按 provider 顺序产生的用户可见文本。
// 返回错误会立即终止流式请求。
type TextDeltaFunc func(delta string) error

// StreamingProvider 是支持原生增量响应的可选 Provider 能力。
type StreamingProvider interface {
	Provider
	ChatStream(ctx context.Context, req *LLMRequest, onDelta TextDeltaFunc) (*LLMResponse, error)
}

// ChatWithStreaming 优先使用原生流；同步 Provider 成功后产生一个完整文本增量。
func ChatWithStreaming(ctx context.Context, provider Provider, req *LLMRequest, onDelta TextDeltaFunc) (*LLMResponse, error) {
	if streaming, ok := provider.(StreamingProvider); ok {
		return streaming.ChatStream(ctx, req, onDelta)
	}
	response, err := provider.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	if response.Content != "" && onDelta != nil {
		if err := onDelta(response.Content); err != nil {
			return nil, err
		}
	}
	return response, nil
}

// StreamCallbacks 接收相互独立的可见文本和思考增量。
type StreamCallbacks struct {
	OnText     TextDeltaFunc
	OnThinking TextDeltaFunc
}

// CallbackProvider 可原生传输思考和文本增量。
type CallbackProvider interface {
	Provider
	ChatStreamWithCallbacks(context.Context, *LLMRequest, StreamCallbacks) (*LLMResponse, error)
}

// ChatWithCallbacks 使用最完整的流接口，并兼容旧流接口及同步 Provider。
func ChatWithCallbacks(ctx context.Context, provider Provider, req *LLMRequest, callbacks StreamCallbacks) (*LLMResponse, error) {
	if streaming, ok := provider.(CallbackProvider); ok {
		return streaming.ChatStreamWithCallbacks(ctx, req, callbacks)
	}
	if streaming, ok := provider.(StreamingProvider); ok {
		result, err := streaming.ChatStream(ctx, req, callbacks.OnText)
		if err == nil && result != nil {
			err = emitDelta(callbacks.OnThinking, result.ReasoningContent)
		}
		return result, err
	}
	result, err := provider.Chat(ctx, req)
	if err != nil || result == nil {
		return result, err
	}
	if err := emitDelta(callbacks.OnThinking, result.ReasoningContent); err != nil {
		return nil, err
	}
	if err := emitDelta(callbacks.OnText, result.Content); err != nil {
		return nil, err
	}
	return result, nil
}

func emitDelta(callback TextDeltaFunc, value string) error {
	if callback == nil || value == "" {
		return nil
	}
	return callback(value)
}

// CurrentUserTurn 返回最后一条用户消息之后的位置。没有用户消息时不回传历史思考。
func CurrentUserTurn(messages []Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == RoleUser {
			return i + 1
		}
	}
	return len(messages)
}

func thinkingBudget(effort string) int {
	switch effort {
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh":
		return 32768
	case "max":
		return 64000
	default:
		return 0
	}
}

func normalizeFinishReason(reason string) string {
	normalized := strings.ToLower(strings.TrimSpace(reason))
	switch normalized {
	case "":
		return ""
	case "length", "max_tokens":
		return "length"
	default:
		return normalized
	}
}
