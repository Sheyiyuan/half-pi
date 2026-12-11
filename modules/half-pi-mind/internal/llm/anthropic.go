package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// ── Anthropic 请求体结构 ──

type anthropicRequestBody struct {
	OutputConfig *anthropicOutputConfig `json:"output_config,omitempty"`
	Thinking     *anthropicThinking     `json:"thinking,omitempty"`
	Model        string                 `json:"model"`
	MaxTokens    int                    `json:"max_tokens"`
	System       string                 `json:"system,omitempty"`
	Messages     []anthropicMessage     `json:"messages"`
	Tools        []anthropicTool        `json:"tools,omitempty"`
	Temperature  float32                `json:"temperature,omitempty"`
	Stream       bool                   `json:"stream,omitempty"`
}

type anthropicThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type anthropicOutputConfig struct {
	Effort string `json:"effort,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicBlock struct {
	Thinking  *string               `json:"thinking,omitempty"`
	Data      string                `json:"data,omitempty"`
	Signature string                `json:"signature,omitempty"`
	Type      string                `json:"type"`
	Text      string                `json:"text,omitempty"`
	Source    *anthropicImageSource `json:"source,omitempty"`
	ID        string                `json:"id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Input     map[string]any        `json:"input,omitempty"`
	ToolUseID string                `json:"tool_use_id,omitempty"`
	Content   string                `json:"content,omitempty"`
}

type anthropicImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"input_schema"`
}

// ── Anthropic 响应体结构 ──

type anthropicResponse struct {
	Type       string           `json:"type"`
	Role       string           `json:"role"`
	Content    []anthropicBlock `json:"content"`
	StopReason string           `json:"stop_reason,omitempty"`
	Usage      *anthropicUsage  `json:"usage,omitempty"`
}

type anthropicUsage struct {
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

type anthropicStreamEvent struct {
	Type         string                  `json:"type"`
	Index        int                     `json:"index,omitempty"`
	Message      *anthropicStreamMessage `json:"message,omitempty"`
	ContentBlock *anthropicBlock         `json:"content_block,omitempty"`
	Delta        *anthropicStreamDelta   `json:"delta,omitempty"`
	Usage        *anthropicUsage         `json:"usage,omitempty"`
}

type anthropicStreamMessage struct {
	Usage *anthropicUsage `json:"usage,omitempty"`
}

type anthropicStreamDelta struct {
	Thinking    string `json:"thinking,omitempty"`
	Signature   string `json:"signature,omitempty"`
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	PartialJSON string `json:"partial_json,omitempty"`
	StopReason  string `json:"stop_reason,omitempty"`
}

// ── Provider ──

type anthropicProvider struct {
	BaseURL string
	APIKey  string
	Model   string
}

// NewAnthropic 创建一个 Anthropic provider。
func NewAnthropic(baseURL, apiKey, model string) Provider {
	return &anthropicProvider{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Model:   model,
	}
}

// Chat 向 Anthropic API 发送请求并返回解析后的响应。
func (p *anthropicProvider) Chat(ctx context.Context, req *LLMRequest) (*LLMResponse, error) {
	body := p.buildRequestBody(req)
	if body.Thinking != nil && body.Thinking.Type == "enabled" && body.Thinking.BudgetTokens < 1024 {
		return nil, fmt.Errorf("Anthropic thinking requires max_tokens of at least 1025")
	}
	jsonBytes, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.BaseURL+"/v1/messages", bytes.NewReader(jsonBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", p.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

	resp, err := providerHTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := readHTTPResponse(resp, req.ResponseByteLimit)
	if err != nil {
		return nil, err
	}

	return p.parseResponse(respBytes)
}

// ChatStream 使用 Anthropic Messages SSE 接口返回可见文本并组装 tool_use。
func (p *anthropicProvider) ChatStream(ctx context.Context, req *LLMRequest, onDelta TextDeltaFunc) (*LLMResponse, error) {
	return p.ChatStreamWithCallbacks(ctx, req, StreamCallbacks{OnText: onDelta})
}

// ChatStreamWithCallbacks 传输可见文本和思考增量。
func (p *anthropicProvider) ChatStreamWithCallbacks(ctx context.Context, req *LLMRequest, callbacks StreamCallbacks) (*LLMResponse, error) {
	body := p.buildRequestBody(req)
	if body.Thinking != nil && body.Thinking.Type == "enabled" && body.Thinking.BudgetTokens < 1024 {
		return nil, fmt.Errorf("Anthropic thinking requires max_tokens of at least 1025")
	}
	body.Stream = true
	jsonBytes, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize request: %w", err)
	}
	streamCtx, watchdog := newStreamIdleWatchdog(ctx, resolveStreamIdleTimeout(ctx, req))
	defer watchdog.Stop()
	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, p.BaseURL+"/v1/messages", bytes.NewReader(jsonBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("x-api-key", p.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	resp, err := providerHTTPClient.Do(httpReq)
	if err != nil {
		return nil, watchdog.WrapErr(fmt.Errorf("HTTP request failed: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, err := readHTTPResponse(resp, 0)
		return nil, err
	}

	result := &LLMResponse{}
	tools := make(map[int]*anthropicStreamToolBuilder)
	thoughts := make(map[int]*anthropicThoughtBuilder)
	var usage anthropicUsage
	err = decodeSSE(resp.Body, func(raw sseEvent) error {
		var event anthropicStreamEvent
		if err := json.Unmarshal([]byte(raw.Data), &event); err != nil {
			return fmt.Errorf("failed to parse stream JSON: %w", err)
		}
		if event.Type == "" {
			event.Type = raw.Type
		}
		switch event.Type {
		case "message_start":
			if event.Message != nil && event.Message.Usage != nil {
				usage = *event.Message.Usage
				watchdog.Touch()
			}
		case "content_block_start":
			if event.ContentBlock == nil {
				return nil
			}
			if event.ContentBlock.Type == "thinking" || event.ContentBlock.Type == "redacted_thinking" {
				builder := &anthropicThoughtBuilder{redacted: event.ContentBlock.Data}
				thoughts[event.Index] = builder
				builder.signature.WriteString(event.ContentBlock.Signature)
				if event.ContentBlock.Data != "" || event.ContentBlock.Signature != "" {
					watchdog.Touch()
				}
				if event.ContentBlock.Thinking != nil {
					if *event.ContentBlock.Thinking != "" {
						watchdog.Touch()
					}
					builder.text.WriteString(*event.ContentBlock.Thinking)
					return emitDelta(callbacks.OnThinking, *event.ContentBlock.Thinking)
				}
				return nil
			}
			if event.ContentBlock.Type != "tool_use" {
				return nil
			}
			watchdog.Touch()
			builder := &anthropicStreamToolBuilder{id: event.ContentBlock.ID, name: event.ContentBlock.Name}
			if len(event.ContentBlock.Input) > 0 {
				encoded, err := json.Marshal(event.ContentBlock.Input)
				if err != nil {
					return fmt.Errorf("encode initial tool input: %w", err)
				}
				builder.initialArgs = string(encoded)
			}
			tools[event.Index] = builder
		case "content_block_delta":
			if event.Delta == nil {
				return nil
			}
			switch event.Delta.Type {
			case "text_delta":
				if event.Delta.Text == "" {
					return nil
				}
				watchdog.Touch()
				if err := emitDelta(callbacks.OnText, event.Delta.Text); err != nil {
					return err
				}
				result.Content += event.Delta.Text
			case "thinking_delta", "signature_delta":
				if event.Delta.Thinking != "" || event.Delta.Signature != "" {
					watchdog.Touch()
				}
				builder := thoughts[event.Index]
				if builder == nil {
					builder = &anthropicThoughtBuilder{}
					thoughts[event.Index] = builder
				}
				builder.text.WriteString(event.Delta.Thinking)
				builder.signature.WriteString(event.Delta.Signature)
				return emitDelta(callbacks.OnThinking, event.Delta.Thinking)
			case "input_json_delta":
				if event.Delta.PartialJSON != "" {
					watchdog.Touch()
				}
				builder := tools[event.Index]
				if builder == nil {
					return fmt.Errorf("tool input delta for unknown block %d", event.Index)
				}
				builder.sawDelta = true
				builder.args.WriteString(event.Delta.PartialJSON)
				if builder.args.Len() > maxStreamToolArgs {
					return fmt.Errorf("tool call %d exceeds %d bytes", event.Index, maxStreamToolArgs)
				}
			}
		case "message_delta":
			if event.Delta != nil && event.Delta.StopReason != "" {
				result.FinishReason = normalizeFinishReason(event.Delta.StopReason)
				watchdog.Touch()
			}
			if event.Usage != nil {
				usage.mergeDelta(*event.Usage)
				watchdog.Touch()
			}
		case "message_stop":
			return errSSETerminal
		case "error":
			return fmt.Errorf("Anthropic stream returned an error")
		}
		return nil
	})
	if err == nil {
		err = fmt.Errorf("Anthropic stream ended before message_stop")
	}
	if err != errSSETerminal {
		return nil, watchdog.WrapErr(err)
	}
	indices := make([]int, 0, len(tools))
	for index := range tools {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		builder := tools[index]
		if builder.id == "" || builder.name == "" {
			return nil, fmt.Errorf("tool call %d is incomplete", index)
		}
		args := builder.initialArgs
		if builder.sawDelta {
			args = builder.args.String()
		}
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			return nil, fmt.Errorf("tool call %d arguments are invalid JSON", index)
		}
		result.ToolCalls = append(result.ToolCalls, ToolCall{ID: builder.id, Name: builder.name, Args: args})
	}
	indices = indices[:0]
	for index := range thoughts {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	var reasoning, signature strings.Builder
	for _, index := range indices {
		builder := thoughts[index]
		reasoning.WriteString(builder.text.String())
		signature.WriteString(builder.signature.String())
		result.ReasoningBlocks = append(result.ReasoningBlocks, ReasoningBlock{
			Text: builder.text.String(), Signature: builder.signature.String(), Redacted: builder.redacted,
		})
	}
	result.ReasoningContent, result.ReasoningSignature = reasoning.String(), signature.String()
	result.Usage = usage.normalized()
	return result, nil
}

type anthropicThoughtBuilder struct {
	text, signature strings.Builder
	redacted        string
}

type anthropicStreamToolBuilder struct {
	id          string
	name        string
	initialArgs string
	sawDelta    bool
	args        strings.Builder
}

func (p *anthropicProvider) buildRequestBody(req *LLMRequest) *anthropicRequestBody {
	body := &anthropicRequestBody{
		Model:       p.Model,
		MaxTokens:   req.MaxTokens,
		System:      req.System,
		Temperature: req.Temperature,
	}

	if body.MaxTokens <= 0 {
		body.MaxTokens = 4096
	}

	budget := thinkingBudget(req.ReasoningEffort)
	if isAdaptiveThinkingModel(p.Model) {
		if budget > 0 || isAlwaysOnThinkingModel(p.Model) {
			body.Thinking = &anthropicThinking{Type: "adaptive"}
			body.Temperature = 0
			if budget > 0 {
				body.OutputConfig = &anthropicOutputConfig{Effort: req.ReasoningEffort}
			}
		}
	} else if budget > 0 {
		if req.MaxTokens <= 0 && body.MaxTokens <= budget {
			body.MaxTokens = budget + 4096
		}
		body.Thinking = &anthropicThinking{Type: "enabled", BudgetTokens: min(budget, body.MaxTokens-1)}
		body.Temperature = 0
	}
	turn := CurrentUserTurn(req.Messages)
	for i := 0; i < len(req.Messages); i++ {
		msg := req.Messages[i]
		var blocks []anthropicBlock

		switch msg.Role {
		case RoleAssistant:
			if body.Thinking != nil && i >= turn {
				for _, thought := range msg.ReasoningBlocks {
					if thought.Redacted != "" {
						blocks = append(blocks, anthropicBlock{Type: "redacted_thinking", Data: thought.Redacted})
					} else if thought.Signature != "" {
						text := thought.Text
						blocks = append(blocks, anthropicBlock{Type: "thinking", Thinking: &text, Signature: thought.Signature})
					}
				}
				if len(msg.ReasoningBlocks) == 0 && msg.ReasoningSignature != "" {
					blocks = append(blocks, anthropicBlock{Type: "thinking", Thinking: &msg.ReasoningContent, Signature: msg.ReasoningSignature})
				}
			}
			if msg.Content != "" {
				blocks = append(blocks, anthropicBlock{
					Type: "text",
					Text: msg.Content,
				})
			}
			for _, tc := range msg.ToolCalls {
				var input map[string]any
				if tc.Args != "" {
					json.Unmarshal([]byte(tc.Args), &input)
				}
				if input == nil {
					input = map[string]any{}
				}
				blocks = append(blocks, anthropicBlock{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: input,
				})
			}

		case RoleTool:
			for ; i < len(req.Messages) && req.Messages[i].Role == RoleTool; i++ {
				toolMsg := req.Messages[i]
				blocks = append(blocks, anthropicBlock{
					Type:      "tool_result",
					ToolUseID: toolMsg.ToolID,
					Content:   toolMsg.Content,
				})
			}
			i--

		default:
			if msg.Role == RoleUser && len(msg.Images) > 0 {
				if msg.Content != "" {
					blocks = append(blocks, anthropicBlock{
						Type: "text",
						Text: msg.Content,
					})
				}
				for _, img := range msg.Images {
					blocks = append(blocks, anthropicBlock{
						Type: "image",
						Source: &anthropicImageSource{
							Type:      "base64",
							MediaType: img.MediaType,
							Data:      img.Base64Data,
						},
					})
				}
			} else {
				blocks = append(blocks, anthropicBlock{
					Type: "text",
					Text: msg.Content,
				})
			}
		}

		if len(blocks) > 0 {
			role := "user"
			if msg.Role == RoleAssistant {
				role = "assistant"
			}
			body.Messages = append(body.Messages, anthropicMessage{
				Role:    role,
				Content: blocks,
			})
		}
	}

	for _, tool := range req.Tools {
		body.Tools = append(body.Tools, anthropicTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.Parameters,
		})
	}

	return body
}

func (p *anthropicProvider) parseResponse(bodyData []byte) (*LLMResponse, error) {
	var resp anthropicResponse
	if err := json.Unmarshal(bodyData, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse response JSON: %w", err)
	}

	result := &LLMResponse{
		FinishReason: normalizeFinishReason(resp.StopReason),
	}

	for _, block := range resp.Content {
		switch block.Type {
		case "thinking":
			text := ""
			if block.Thinking != nil {
				text = *block.Thinking
			}
			result.ReasoningContent += text
			result.ReasoningSignature += block.Signature
			result.ReasoningBlocks = append(result.ReasoningBlocks, ReasoningBlock{Text: text, Signature: block.Signature})
		case "redacted_thinking":
			result.ReasoningBlocks = append(result.ReasoningBlocks, ReasoningBlock{Redacted: block.Data})
		case "text":
			result.Content += block.Text
		case "tool_use":
			argsJSON := "{}"
			if block.Input != nil {
				if b, err := json.Marshal(block.Input); err == nil {
					argsJSON = string(b)
				}
			}
			result.ToolCalls = append(result.ToolCalls, ToolCall{
				ID:   block.ID,
				Name: block.Name,
				Args: argsJSON,
			})
		}
	}

	if resp.Usage != nil {
		result.Usage = resp.Usage.normalized()
	}

	return result, nil
}

func (u anthropicUsage) normalized() Usage {
	return Usage{
		InputTokens:     u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
		CacheReadTokens: u.CacheReadInputTokens, CacheWriteTokens: u.CacheCreationInputTokens, OutputTokens: u.OutputTokens,
	}
}

func (u *anthropicUsage) mergeDelta(delta anthropicUsage) {
	if delta.InputTokens != 0 {
		u.InputTokens = delta.InputTokens
	}
	if delta.CacheReadInputTokens != 0 {
		u.CacheReadInputTokens = delta.CacheReadInputTokens
	}
	if delta.CacheCreationInputTokens != 0 {
		u.CacheCreationInputTokens = delta.CacheCreationInputTokens
	}
	if delta.OutputTokens != 0 {
		u.OutputTokens = delta.OutputTokens
	}
}

func isAlwaysOnThinkingModel(model string) bool {
	model = strings.ToLower(model)
	return strings.Contains(model, "claude-opus-5") || strings.Contains(model, "claude-fable-5")
}

func isAdaptiveThinkingModel(model string) bool {
	model = strings.ToLower(model)
	return isAlwaysOnThinkingModel(model) || strings.Contains(model, "claude-sonnet-5") ||
		strings.Contains(model, "claude-haiku-5") || strings.Contains(model, "claude-opus-4-6") ||
		strings.Contains(model, "claude-sonnet-4-6")
}
