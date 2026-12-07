package delegation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

const (
	// MaxConclusionBytes 限制要持久化的 UTF-8 短结论。
	MaxConclusionBytes = 1024
	// MaxLogReadBytes 限制单次 Worker 日志查询的字节范围。
	MaxLogReadBytes      = 2048
	maxEvidenceDataBytes = 4096
	maxWorkerArgsBytes   = 1024
	maxReadOffset        = 1 << 30
	readStatusTool       = "get_task_status"
	readResultTool       = "read_task_result"
	readLogTool          = "read_task_log"
)

// EvidenceKind 标识从既有后台任务读取的证据类别。
type EvidenceKind string

const (
	EvidenceStatus EvidenceKind = "status"
	EvidenceResult EvidenceKind = "result"
	EvidenceLog    EvidenceKind = "log"
)

// EvidenceRef 表示宿主已读取并交给模型的来源，不包含原文。
type EvidenceRef struct {
	TaskID string       `json:"task_id"`
	Kind   EvidenceKind `json:"kind"`
	Offset int64        `json:"offset,omitempty"`
	Limit  int          `json:"limit,omitempty"`
}

// EvidenceSource 从同一台已认证的 Hand 读取冻结任务范围内的内容，并复核当前权限。
// CheckEvidence 要在每次读取后及历史证据再次交付前复核指明的来源与当前可见性。
type EvidenceSource interface {
	Check(context.Context, Record) error
	CheckEvidence(context.Context, Record, []EvidenceRef) error
	Status(context.Context, Record, string) (any, error)
	Result(context.Context, Record, string) (any, error)
	Log(context.Context, Record, string, int64, int) (any, error)
}

type evidenceArgs struct {
	TaskID string `json:"task_id"`
	Offset *int64 `json:"offset,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

func parseEvidenceArgs(tool string, input []byte) (EvidenceRef, error) {
	var args evidenceArgs
	if len(input) > maxWorkerArgsBytes || decodeWorkerObject(input, &args) != nil || args.TaskID == "" {
		return EvidenceRef{}, ErrInvalid
	}
	ref := EvidenceRef{TaskID: args.TaskID}
	switch tool {
	case readStatusTool:
		ref.Kind = EvidenceStatus
	case readResultTool:
		ref.Kind = EvidenceResult
	case readLogTool:
		if args.Offset == nil || *args.Offset < 0 || *args.Offset > maxReadOffset || args.Limit == nil || *args.Limit < 1 || *args.Limit > MaxLogReadBytes {
			return EvidenceRef{}, ErrInvalid
		}
		ref.Kind, ref.Offset, ref.Limit = EvidenceLog, *args.Offset, *args.Limit
		return ref, nil
	default:
		return EvidenceRef{}, ErrInvalid
	}
	if args.Offset != nil || args.Limit != nil {
		return EvidenceRef{}, ErrInvalid
	}
	return ref, nil
}

func validateWorkerCalls(record Record, calls []llm.ToolCall) ([]EvidenceRef, error) {
	refs := make([]EvidenceRef, len(calls))
	ids := make(map[string]struct{}, len(calls))
	for index, call := range calls {
		if call.ID == "" || len(call.ID) > 128 || strings.IndexFunc(call.ID, func(ch rune) bool { return unicode.IsControl(ch) || unicode.IsSpace(ch) }) >= 0 {
			return nil, ErrInvalid
		}
		if _, duplicate := ids[call.ID]; duplicate {
			return nil, ErrInvalid
		}
		ids[call.ID] = struct{}{}
		ref, err := parseEvidenceArgs(call.Name, []byte(call.Args))
		if err != nil {
			return nil, err
		}
		if !slices.Contains(record.Grant.TaskIDs, ref.TaskID) {
			return nil, ErrInvalid
		}
		if record.RuleOrigin != nil && (ref.Kind == EvidenceLog || ref.Kind == EvidenceResult && !record.RuleOrigin.AllowResult) {
			return nil, ErrInvalid
		}
		refs[index] = ref
	}
	return refs, nil
}

type workerReadKey struct{}

type workerRead struct {
	record          Record
	ref             EvidenceRef
	meta            lifecycle.Meta
	sequence        int
	approvalExpires time.Time
	err             error
}

type workerAuthorizer struct {
	evidence EvidenceSource
	approval *EvidenceApproval
	registry *lifecycle.LifecycleRegistry
}

func (a workerAuthorizer) Authorize(ctx context.Context, frozen executor.FrozenInvocation) executor.Authorization {
	read, ok := ctx.Value(workerReadKey{}).(*workerRead)
	if !ok {
		return executor.Authorization{Decision: "deny", ReasonCode: string(ReasonPermissionRevoked)}
	}
	ref, err := parseEvidenceArgs(frozen.Tool, frozen.Args)
	if err != nil || ref != read.ref || frozen.Meta != read.meta || frozen.TargetNode != read.record.Grant.HandID || frozen.Background != nil || frozen.RunID != "" {
		read.err = ErrForbidden
	} else {
		read.err = a.evidence.CheckEvidence(ctx, read.record, []EvidenceRef{read.ref})
	}
	if read.err != nil {
		return executor.Authorization{Decision: "deny", ReasonCode: "delegation_evidence_policy"}
	}
	if frozen.ForceUserApproval || (a.approval != nil && ref.Kind != EvidenceStatus) {
		if read.record.RuleOrigin != nil || read.record.WorkOrigin != nil {
			read.err = ErrApprovalRequired
			return executor.Authorization{Decision: "deny", ReasonCode: "delegation_approval_required"}
		}
		resolution, err := a.approval.confirm(ctx, read, frozen)
		if err != nil {
			read.err = err
			return executor.Authorization{Decision: "deny", ReasonCode: "delegation_approval_required"}
		}
		read.approvalExpires = resolution.ExpiresAt
		recheck, cancel := context.WithDeadline(ctx, resolution.ExpiresAt)
		defer cancel()
		if read.err = a.recheckApproved(recheck, read, frozen); read.err != nil {
			if ctx.Err() == nil && recheck.Err() != nil {
				read.err = ErrApprovalExpired
			}
			return executor.Authorization{Decision: "deny", ReasonCode: "delegation_approval_binding_changed"}
		}
		return executor.Authorization{Allowed: true, Decision: "allow", ReasonCode: "delegation_approval_allow_once",
			ApprovalID: resolution.ApprovalID, PolicyVersion: evidenceApprovalPolicyVersion}
	}
	return executor.Authorization{Allowed: true, Decision: "allow", ReasonCode: "delegation_evidence_policy"}
}

func (a workerAuthorizer) recheckApproved(ctx context.Context, read *workerRead, frozen executor.FrozenInvocation) error {
	if err := a.evidence.CheckEvidence(ctx, read.record, []EvidenceRef{read.ref}); err != nil {
		return err
	}
	if a.registry == nil {
		return nil
	}
	verdict, err := a.registry.Guard(ctx, lifecycle.PhaseToolBeforeExecute, lifecycle.FrozenAction{
		Meta: frozen.Meta, Kind: "tool", Resource: frozen.Tool, ArgsDigest: frozen.ArgsDigest, TargetNode: frozen.TargetNode,
		RiskLabels: frozen.RiskLabels, Purpose: frozen.Purpose, Sensitive: map[string]any{"args": frozen.Args},
	})
	if err != nil {
		return err
	}
	if verdict == lifecycle.VerdictDeny {
		return ErrForbidden
	}
	return nil
}

func workerCatalog(source EvidenceSource, origin *RuleOrigin) *executor.Catalog {
	catalog := executor.NewCatalog()
	taskID := executor.PropertySchema{Name: "task_id", Type: "string", Description: "One of the given task IDs", Review: executor.ReviewRedact}
	for _, tool := range []struct {
		name, description string
		params            *executor.ObjectSchema
	}{
		{readStatusTool, "Read an existing task status", &executor.ObjectSchema{Properties: []executor.PropertySchema{taskID}, Required: []string{"task_id"}}},
		{readResultTool, "Read a bounded existing task result if permitted", &executor.ObjectSchema{Properties: []executor.PropertySchema{taskID}, Required: []string{"task_id"}}},
		{readLogTool, "Read a bounded page of a permitted existing task log", &executor.ObjectSchema{
			Properties: []executor.PropertySchema{taskID, {Name: "offset", Type: "integer", Description: "Byte offset (0 for the first page)"},
				{Name: "limit", Type: "integer", Description: "Maximum bytes to read (1 to 2048)"}},
			Required: []string{"task_id", "offset", "limit"},
		}},
	} {
		if origin != nil && (tool.name == readLogTool || tool.name == readResultTool && !origin.AllowResult) {
			continue
		}
		catalog.MustRegister(executor.Tool{Name: tool.name, Description: tool.description, Parameters: tool.params,
			Execute: func(ctx context.Context, _ json.RawMessage) *executor.ToolResult {
				return executeEvidence(ctx, source)
			},
		})
	}
	return catalog
}

// RuleWorkerCatalogVersion 返回规则证据范围对应的只读工具目录版本。
func RuleWorkerCatalogVersion(allowResult bool) executor.CatalogVersion {
	return workerCatalog(nil, &RuleOrigin{AllowResult: allowResult}).Version()
}

// WorkWorkerCatalogVersion 返回工作步骤使用的单设备只读工具目录版本。
func WorkWorkerCatalogVersion() executor.CatalogVersion {
	return workerCatalog(nil, nil).Version()
}

func workerModelTools(snapshot executor.ToolRegistrySnapshot) []llm.ToolDef {
	tools := make([]llm.ToolDef, 0, len(snapshot.Tools))
	for _, tool := range snapshot.Tools {
		tools = append(tools, llm.ToolDef{Name: tool.Name, Description: tool.Description, Parameters: tool.SchemaParameters()})
	}
	return tools
}

func executeEvidence(ctx context.Context, source EvidenceSource) *executor.ToolResult {
	read, ok := ctx.Value(workerReadKey{}).(*workerRead)
	if !ok {
		return &executor.ToolResult{Error: "evidence denied"}
	}
	workerCtx := ctx
	if !read.approvalExpires.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, read.approvalExpires)
		defer cancel()
		if ctx.Err() != nil {
			read.err = ErrApprovalExpired
			return &executor.ToolResult{Error: "approval expired"}
		}
	}
	ref := read.ref
	var data any
	switch ref.Kind {
	case EvidenceStatus:
		data, read.err = source.Status(ctx, read.record, ref.TaskID)
	case EvidenceResult:
		data, read.err = source.Result(ctx, read.record, ref.TaskID)
	case EvidenceLog:
		data, read.err = source.Log(ctx, read.record, ref.TaskID, ref.Offset, ref.Limit)
	}
	if workerCtx.Err() == nil && ctx.Err() != nil && !read.approvalExpires.IsZero() {
		read.err = ErrApprovalExpired
	}
	if read.err != nil || data == nil {
		if read.err == nil {
			read.err = ErrEvidenceUnavailable
		}
		return &executor.ToolResult{Error: "evidence unavailable"}
	}
	output, err := projectWorkerEvidence(data)
	if err != nil {
		read.err = ErrEvidenceUnavailable
		return &executor.ToolResult{Error: "evidence unavailable"}
	}
	return &executor.ToolResult{Success: true, Output: output}
}

func (r *workerRun) readEvidence(ctx context.Context, meta lifecycle.Meta, call llm.ToolCall, ref EvidenceRef) (string, error) {
	read := &workerRead{record: r.record, ref: ref, meta: meta, sequence: r.reads}
	ctx = WithStepSequence(ctx, r.reads)
	result := r.runtime.Execute(context.WithValue(ctx, workerReadKey{}, read), executor.Invocation{
		Meta: meta, Tool: call.Name, Args: json.RawMessage(call.Args), TargetNode: r.record.Grant.HandID,
	})
	r.observe(ctx, WorkerEvidenceRead, "", "")
	const unavailable = `{"error":"evidence_unavailable"}`
	if err := context.Cause(ctx); err != nil {
		return unavailable, err
	}
	if result.ErrorCode == "audit_admission_failed" || result.ErrorCode == "terminal_audit_failed" {
		return unavailable, errors.New("delegation evidence audit failed")
	}
	if read.err != nil {
		return unavailable, read.err
	}
	if result.ExecutionOutcome != executor.ExecutionSucceeded || result.DeliveryOutcome != lifecycle.OutcomeSucceeded {
		return unavailable, ErrForbidden
	}
	if err := r.evidence.CheckEvidence(ctx, r.record, []EvidenceRef{ref}); err != nil {
		return unavailable, err
	}
	scan := security.RedactSensitiveText(result.Output)
	if scan.Unsafe || !utf8.ValidString(scan.Text) || scan.Text == "" {
		return unavailable, ErrEvidenceUnavailable
	}
	data, truncated := evidencePrefix(scan.Text, maxEvidenceDataBytes)
	index := slices.Index(r.references, ref)
	if index < 0 {
		index = len(r.references)
		r.references = append(r.references, ref)
	}
	output, err := json.Marshal(struct {
		Reference string       `json:"reference"`
		Kind      EvidenceKind `json:"kind"`
		Data      string       `json:"data"`
		Truncated bool         `json:"truncated,omitempty"`
	}{evidenceID(index), ref.Kind, data, truncated})
	if err != nil {
		return unavailable, ErrEvidenceUnavailable
	}
	return string(output), nil
}

func projectWorkerEvidence(data any) (string, error) {
	var text string
	switch value := data.(type) {
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		wire, err := json.Marshal(data)
		if err != nil || len(wire) > workerResponseBytes {
			return "", ErrEvidenceUnavailable
		}
		decoder := json.NewDecoder(bytes.NewReader(wire))
		decoder.UseNumber()
		var tree any
		if err := decoder.Decode(&tree); err != nil {
			return "", ErrEvidenceUnavailable
		}
		wire, err = json.Marshal(redactStructuredEvidence(tree))
		if err != nil {
			return "", ErrEvidenceUnavailable
		}
		text = string(wire)
	}
	if len(text) > workerResponseBytes {
		return "", ErrEvidenceUnavailable
	}
	text = strings.ToValidUTF8(text, "�")
	scan := security.RedactSensitiveText(text)
	if scan.Unsafe {
		return "", ErrEvidenceUnavailable
	}
	return scan.Text, nil
}

func redactStructuredEvidence(data any) any {
	switch value := data.(type) {
	case map[string]any:
		for key, field := range value {
			if security.IsSensitiveFieldName(key) {
				value[key] = "<redacted>"
			} else {
				value[key] = redactStructuredEvidence(field)
			}
		}
	case []any:
		for index, element := range value {
			value[index] = redactStructuredEvidence(element)
		}
	case string:
		scan := security.RedactSensitiveText(value)
		if scan.Unsafe {
			return "<redacted>"
		}
		return scan.Text
	}
	return data
}

func evidencePrefix(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit], true
}

func parseWorkerResult(content string, known []EvidenceRef) (Result, error) {
	var response struct {
		Summary    string   `json:"summary"`
		NeedsUser  *bool    `json:"needs_user"`
		References []string `json:"references"`
	}
	if err := decodeWorkerObject([]byte(content), &response); err != nil || response.NeedsUser == nil || len(response.References) > len(known) {
		return Result{}, ErrInvalid
	}
	if len(response.References) == 0 {
		return Result{}, ErrEvidenceUnavailable
	}
	summary := strings.TrimSpace(response.Summary)
	scan := security.RedactSensitiveText(summary)
	if summary == "" || len(summary) > MaxConclusionBytes || len(scan.Text) > MaxConclusionBytes || scan.Unsafe ||
		strings.IndexFunc(scan.Text, func(ch rune) bool {
			return unicode.IsControl(ch) && ch != '\n' && ch != '\t' || unicode.Is(unicode.Cf, ch)
		}) >= 0 {
		return Result{}, ErrInvalid
	}
	result := Result{Summary: scan.Text, NeedsUser: *response.NeedsUser, ReadEvidence: known}
	for _, id := range response.References {
		index := -1
		for i := range known {
			if id == evidenceID(i) {
				index = i
				break
			}
		}
		if index < 0 || slices.Contains(result.Evidence, known[index]) {
			return Result{}, ErrInvalid
		}
		result.Evidence = append(result.Evidence, known[index])
	}
	return result, nil
}

func decodeWorkerObject(data []byte, target any) error {
	if !utf8.Valid(data) {
		return ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); token != json.Delim('{') || err != nil {
		return ErrInvalid
	}
	keys := make(map[string]struct{})
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return ErrInvalid
		}
		key, ok := token.(string)
		if _, duplicate := keys[strings.ToLower(key)]; !ok || duplicate {
			return ErrInvalid
		}
		keys[strings.ToLower(key)] = struct{}{}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return ErrInvalid
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode worker object: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return ErrInvalid
	}
	return nil
}
