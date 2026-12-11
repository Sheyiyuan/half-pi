// Package executor 定义工具类型、工具注册表和工具执行器接口。
package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// ToolResult 是工具执行结果。Output 是 LLM 可读的文本，Blocks 是经过安全交付链的语义展示块。
type ToolResult struct {
	Success           bool
	Output            string
	Data              any // 结构化输出，用于 Face 渲染（JSON 序列化）
	Blocks            []ResultBlock
	Error             string
	ProgressDigest    string `json:"-"` // 工具在格式化前计算的稳定进展摘要，仅供重复调用检测。
	CompactReason     string
	CompactFacts      []CompactFact
	CompactProjection CompactProjection
}

// ResultBlockKind 是工具语义展示块的稳定类型。
type ResultBlockKind string

const (
	// ResultBlockDiff 表示可直接渲染的 unified diff 文本。
	ResultBlockDiff ResultBlockKind = "diff"
	// ResultBlockFileList 表示严格 JSON 编码的目录候选数组。
	ResultBlockFileList ResultBlockKind = "file_list"
	// ResultBlockFileObservation 携带先读后写守卫的内部文件指纹。
	ResultBlockFileObservation ResultBlockKind = "file_observation"
	// ResultBlockArtifact 携带已发布文件的轻量元数据。
	ResultBlockArtifact ResultBlockKind = "artifact"
)

// MaxResultBlockBytes 限制单个工具语义展示块的 UTF-8 字节数。
const MaxResultBlockBytes = 1 << 20

// MaxResultBlocks 限制单次工具结果携带的语义块数量。
const MaxResultBlocks = 8

// ResultBlock 是工具在执行侧生成、并参与结果 Transformer 的语义展示内容。
type ResultBlock struct {
	Kind      ResultBlockKind `json:"kind"`
	Title     string          `json:"title,omitempty"`
	Content   string          `json:"content"`
	Truncated bool            `json:"truncated,omitempty"`
	Warnings  []string        `json:"warnings,omitempty"`
}

// CompactFact 是工具可提交给中央 Compact projector 的强类型候选事实。
type CompactFact struct {
	Kind         string
	Path         string
	HandID       string
	RunID        string
	TaskID       string
	Tool         string
	Status       string
	Count        int64
	Truncated    bool
	ExitCategory string
	ToolNames    []string
}

// CompactProjection 绑定最终工具输出，并携带尚未由中央策略放行的候选事实。
type CompactProjection struct {
	OutputBytes    int
	OutputDigest   string
	ReasonCategory string
	CandidateFacts []CompactFact
}

// Progress 是工具执行期间产生的可选增量信息。
type Progress struct {
	Kind string
	Data string
}

// ProgressFunc 接收工具执行期间的增量信息。调用方应快速返回，并允许并发调用。
type ProgressFunc func(Progress)

type progressContextKey struct{}
type finalOutputLimitContextKey struct{}

// WithProgress 返回携带可选进度回调的 context。
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressContextKey{}, fn)
}

// ReportProgress 向 context 中的回调报告进度；未配置回调时无操作。
func ReportProgress(ctx context.Context, progress Progress) {
	if fn := progressFunc(ctx); fn != nil {
		fn(progress)
	}
}

func progressFunc(ctx context.Context) ProgressFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(progressContextKey{}).(ProgressFunc)
	return fn
}

// WithFinalOutputLimit 限制工具为最终结果保留的输出字节数；流式进度不受影响。
func WithFinalOutputLimit(ctx context.Context, limit int64) context.Context {
	if limit <= 0 {
		return ctx
	}
	return context.WithValue(ctx, finalOutputLimitContextKey{}, limit)
}

// FinalOutputLimit 返回最终结果输出的可选保留上限。
func FinalOutputLimit(ctx context.Context) int64 {
	limit, _ := ctx.Value(finalOutputLimitContextKey{}).(int64)
	return limit
}

// Decision 是安全检查的决策结果。
type Decision int

const (
	DecisionAllow Decision = iota
	DecisionDeny
	DecisionConfirm
)

// ToolCheck 是工具执行前的安全检查函数。
// 返回 Decision 和原因说明。DecisionAllow 时执行，否则拦截。
type ToolCheck func(args json.RawMessage) (Decision, string)

// ToolPolicyCheck 使用调用方提供的安全策略执行检查。
type ToolPolicyCheck func(args json.RawMessage, policy *security.Policy) (Decision, string)

// FileObservation 记录文件读写后的规范路径与完整内容摘要。
type FileObservation struct {
	CanonicalPath string `json:"canonical_path"`
	SHA256        string `json:"sha256,omitempty"`
	Size          int64  `json:"size"`
	MtimeUnixNs   int64  `json:"mtime_unix_ns"`
	HashSkipped   bool   `json:"hash_skipped,omitempty"`
}

// ToolAnnotations 描述工具的能力分组与副作用元注解。
type ToolAnnotations struct {
	Group          string `json:"group,omitempty"`
	WorkspaceBound bool   `json:"workspace_bound,omitempty"`
	ReadOnly       bool   `json:"read_only,omitempty"`
	Destructive    bool   `json:"destructive,omitempty"`
	Idempotent     bool   `json:"idempotent,omitempty"`
}

// Tool 定义一个可被 LLM 调用的工具。
type Tool struct {
	Name           string
	Description    string
	Parameters     *ObjectSchema
	Annotations    ToolAnnotations
	DefaultConfirm bool      // true 时每次调用都需用户确认
	OwnsConfirm    bool      // true 时 confirm 是工具参数，由工具自行完成审批
	Check          ToolCheck // 执行前安全检查，nil 表示不检查
	PolicyCheck    ToolPolicyCheck
	Execute        func(ctx context.Context, args json.RawMessage) *ToolResult
}

// ObjectSchema 描述 JSON Schema object 类型。
type ObjectSchema struct {
	Properties []PropertySchema
	Required   []string
}

// ReviewExposure 定义字段进入隔离 AI Reviewer 证书时的投影视图。
type ReviewExposure string

const (
	// ReviewInclude 传递字段值；这是非敏感字段的默认值。
	ReviewInclude ReviewExposure = "include"
	// ReviewRedact 只传递固定占位符，不传原值。
	ReviewRedact ReviewExposure = "redact"
	// ReviewRequireUser 不把字段交给 Reviewer，并强制升级到用户审批。
	ReviewRequireUser ReviewExposure = "require_user"
)

// PropertySchema 描述一个属性的 JSON Schema。
type PropertySchema struct {
	Name        string
	Type        string
	Description string
	Review      ReviewExposure
	// Internal 仅允许受信任的调用方填充，不进入模型参数定义。
	Internal bool
	// Items 描述数组元素的对象结构。
	Items *ObjectSchema
	// Display 控制 Face 透明模式中的用户展示策略；为空表示 show。
	Display DisplayExposure
}

// ProjectReviewArgs 按工具 schema 生成 Reviewer 可见参数投影。
// complete=false 表示存在必须由用户查看、不能交给 Reviewer 的字段。
func ProjectReviewArgs(tool Tool, args json.RawMessage) (projected json.RawMessage, complete bool, err error) {
	var values map[string]any
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.UseNumber()
	if err := decoder.Decode(&values); err != nil {
		return nil, false, fmt.Errorf("decode review args: %w", err)
	}
	if values == nil || decoder.Decode(&struct{}{}) == nil {
		return nil, false, fmt.Errorf("decode review args: expected one object")
	}
	if tool.Parameters == nil {
		if len(values) != 0 {
			return json.RawMessage(`{}`), false, nil
		}
		return json.RawMessage(`{}`), true, nil
	}
	complete = projectReviewObject(tool.Parameters, values)
	projected, err = json.Marshal(values)
	if err != nil {
		return nil, false, fmt.Errorf("encode review args: %w", err)
	}
	return projected, complete, nil
}

func projectReviewObject(schema *ObjectSchema, values map[string]any) bool {
	complete := true
	for _, property := range schema.Properties {
		value, exists := values[property.Name]
		if !exists {
			continue
		}
		switch property.Review {
		case ReviewRedact:
			values[property.Name] = "[redacted]"
		case ReviewRequireUser:
			delete(values, property.Name)
			complete = false
		default:
			if property.Items != nil {
				items, _ := value.([]any)
				for _, item := range items {
					if object, ok := item.(map[string]any); ok && !projectReviewObject(property.Items, object) {
						complete = false
					}
				}
			}
		}
	}
	return complete
}

// ToolExecutor 是工具执行器的接口。
type ToolExecutor interface {
	ExecuteTool(ctx context.Context, name string, args json.RawMessage) *ToolResult
	Tools() []Tool
}

// CheckTool 在进程默认目录中对工具参数执行 Tool.Check 和 DefaultConfirm。
func CheckTool(name string, args json.RawMessage) (Tool, Decision, string, bool) {
	return DefaultCatalog().CheckTool(name, args)
}

// CheckTool 对工具参数执行 Tool.Check 和 DefaultConfirm，供需要自定义审批流的调用方复用。
func (c *Catalog) CheckTool(name string, args json.RawMessage) (Tool, Decision, string, bool) {
	tool, ok := c.Find(name)
	if !ok {
		return Tool{}, DecisionDeny, fmt.Sprintf("unknown tool: %s", name), false
	}
	decision, reason := toolDecision(tool, args)
	return tool, decision, reason, true
}

// CheckToolWithPolicy 在进程默认目录中使用显式策略检查工具。
func CheckToolWithPolicy(name string, args json.RawMessage, policy *security.Policy) (Tool, Decision, string, bool) {
	return DefaultCatalog().CheckToolWithPolicy(name, args, policy)
}

// CheckToolWithPolicy 使用显式策略检查工具，避免不同会话共享全局安全模式。
func (c *Catalog) CheckToolWithPolicy(name string, args json.RawMessage, policy *security.Policy) (Tool, Decision, string, bool) {
	tool, ok := c.Find(name)
	if !ok {
		return Tool{}, DecisionDeny, "unknown tool: " + name, false
	}
	decision, reason := tool.CheckWithPolicy(args, policy)
	return tool, decision, reason, true
}

// CheckWithPolicy 用已解析的工具定义执行确定性检查。
func (t Tool) CheckWithPolicy(args json.RawMessage, policy *security.Policy) (Decision, string) {
	if t.PolicyCheck == nil {
		return toolDecision(t, args)
	}
	decision, reason := t.PolicyCheck(args, policy)
	if decision == DecisionAllow && t.DefaultConfirm {
		return DecisionConfirm, "该操作默认需用户确认"
	}
	return decision, reason
}

func toolDecision(tool Tool, args json.RawMessage) (Decision, string) {
	if tool.Check != nil {
		decision, reason := tool.Check(args)
		if decision != DecisionAllow {
			return decision, reason
		}
	}
	if tool.DefaultConfirm {
		return DecisionConfirm, "该操作默认需用户确认"
	}
	return DecisionAllow, ""
}

// SchemaParameters 返回参数的 JSON Schema。
func (t *Tool) SchemaParameters() map[string]any {
	return schemaParameters(t.Parameters, false)
}

func schemaParameters(schema *ObjectSchema, includeInternal bool) map[string]any {
	props := make(map[string]any)
	params := map[string]any{"type": "object", "properties": props}
	if schema == nil {
		return params
	}
	for _, p := range schema.Properties {
		if p.Internal && !includeInternal {
			continue
		}
		field := map[string]any{"type": p.Type, "description": p.Description}
		if p.Items != nil {
			field["items"] = schemaParameters(p.Items, includeInternal)
		}
		props[p.Name] = field
	}
	var required []string
	for _, name := range schema.Required {
		if _, visible := props[name]; visible {
			required = append(required, name)
		}
	}
	if len(required) > 0 {
		params["required"] = required
	}
	return params
}
