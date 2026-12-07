package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/tooloutput"
)

const (
	toolOutputInlineLimit  = 4 << 10
	toolBatchInlineLimit   = 16 << 10
	toolBatchEvidenceLimit = 4 << 20
	toolOutputFallbackOK   = "tool succeeded; output evidence unavailable"
	toolOutputFallbackErr  = "tool failed; output evidence unavailable"
	toolOutputReferenceOK  = "tool succeeded; output_id=00000000000000000000000000000000"
)

type toolOutputBudget struct {
	inlineBytes   int
	evidenceBytes int
	extraTokens   int64
	baseline      string
	capture       bool
}

func (c *Core) newToolOutputBudget(ctx context.Context, preflight modelPreflight, usage llm.Usage, reply llm.Message) (*toolOutputBudget, error) {
	c.stateMu.RLock()
	runtime, capture := c.compactRuntime, !c.disableToolOutputCapture
	c.stateMu.RUnlock()
	capture = capture && tooloutput.CanRead(ctx, false)
	estimate := max(preflight.estimated, int64(usage.InputTokens)) + toolMessageTokens(reply)
	allocate := func(baseline string) *toolOutputBudget {
		budget := &toolOutputBudget{
			inlineBytes:   toolBatchInlineLimit - len(reply.ToolCalls)*len(baseline),
			evidenceBytes: toolBatchEvidenceLimit, extraTokens: int64(toolBatchInlineLimit),
			baseline: baseline, capture: capture,
		}
		if runtime.MainContextWindow > 0 {
			budget.extraTokens = runtime.InputBudget() - estimate
			for _, call := range reply.ToolCalls {
				budget.extraTokens -= toolMessageTokens(llm.Message{Role: llm.RoleTool, ToolID: call.ID, Content: baseline})
			}
		}
		return budget
	}
	if capture {
		budget := allocate(toolOutputReferenceOK)
		if budget.inlineBytes >= 0 && budget.extraTokens >= 0 {
			return budget, nil
		}
	}
	budget := allocate(toolOutputFallbackOK)
	if budget.inlineBytes < 0 || budget.extraTokens < 0 {
		return nil, compact.NewError(compact.ErrContextLimit)
	}
	return budget, nil
}

func toolMessageTokens(message llm.Message) int64 {
	tokens := (compact.TokenEstimator{}).EstimateMessage(message)
	return (tokens*110 + 99) / 100
}

func (b *toolOutputBudget) useInline(toolID, content string) bool {
	bytes := max(0, len(content)-len(b.baseline))
	tokens := max(0, toolMessageTokens(llm.Message{Role: llm.RoleTool, ToolID: toolID, Content: content})-
		toolMessageTokens(llm.Message{Role: llm.RoleTool, ToolID: toolID, Content: b.baseline}))
	if len(content) > toolOutputInlineLimit || bytes > b.inlineBytes || tokens > b.extraTokens {
		return false
	}
	b.inlineBytes -= bytes
	b.extraTokens -= tokens
	return true
}

type chatToolOutputState struct {
	pages                map[string]protocol.ToolOutputPage
	expanded             bool
	expandedTaskEvidence bool
}

type chatToolOutputStateKey struct{}

func (c *Core) withToolOutputState(ctx context.Context) context.Context {
	c.stateMu.RLock()
	db, conversation, group := c.store, c.sessionID, c.groupID
	c.stateMu.RUnlock()
	ctx = tooloutput.WithStore(ctx, db, conversation, group)
	return context.WithValue(ctx, chatToolOutputStateKey{}, &chatToolOutputState{pages: make(map[string]protocol.ToolOutputPage)})
}

func toolOutputState(ctx context.Context) *chatToolOutputState {
	state, _ := ctx.Value(chatToolOutputStateKey{}).(*chatToolOutputState)
	return state
}

// recallOutputPages 在模型请求转换之前为当轮工具回执重新读取有权查看的正文。
// 只保留上一个工具批次的引用，后续 Chat、Face 历史和 Compact 始终只看到页元数据。
func (c *Core) recallOutputPages(ctx context.Context, messages []llm.Message) []llm.Message {
	state := toolOutputState(ctx)
	if state == nil {
		return messages
	}
	state.expanded = false
	state.expandedTaskEvidence = false
	if len(state.pages) == 0 || !tooloutput.CanRead(ctx, false) {
		return messages
	}
	seen := make(map[string]bool)
	for i := len(messages) - 1; i >= 0; i-- {
		msg := &messages[i]
		page, ok := state.pages[msg.ToolID]
		if msg.Role != llm.RoleTool || !ok || seen[msg.ToolID] || msg.RequestID != requestctx.RequestID(ctx) ||
			msg.Content != encodeToolOutputPage(page) {
			continue
		}
		seen[msg.ToolID] = true
		current, err := tooloutput.Read(ctx, page.OutputID, page.Offset, page.NextOffset-page.Offset)
		if err == nil && current.Status == protocol.ToolOutputAvailable && current.Digest == page.Digest {
			msg.Content = encodeToolOutputPage(current.ToolOutputPage)
			state.expanded = true
			state.expandedTaskEvidence = state.expandedTaskEvidence || current.TaskEvidence
		}
	}
	return messages
}

func encodeToolOutputPage(page protocol.ToolOutputPage) string {
	encoded, _ := json.Marshal(page)
	return string(encoded)
}

func outputEvidenceUnavailable(success bool) string {
	if success {
		return toolOutputFallbackOK
	}
	return toolOutputFallbackErr
}

type pendingToolOutput struct {
	output   *store.ToolOutput
	tool     string
	fallback *executor.ToolResult
}

func (b *toolOutputBudget) project(ctx context.Context, call llm.ToolCall, result *executor.ToolResult) (string, *pendingToolOutput) {
	output := result.Output
	if !result.Success {
		output = result.Error
	}
	if call.Name == tooloutput.ReadToolName && result.Success {
		state := toolOutputState(ctx)
		if page, ok := result.Data.(protocol.ToolOutputPage); ok && page.NextOffset > page.Offset && state != nil {
			if text, err := tooloutput.Read(ctx, page.OutputID, page.Offset, page.NextOffset-page.Offset); err == nil &&
				text.Status == protocol.ToolOutputAvailable && b.useInline(call.ID, encodeToolOutputPage(text.ToolOutputPage)) {
				state.pages[call.ID] = page
				return output, nil
			}
			return outputEvidenceUnavailable(result.Success), nil
		}
		if b.useInline(call.ID, output) {
			return output, nil
		}
		return outputEvidenceUnavailable(result.Success), nil
	}
	if len(output) <= toolOutputInlineLimit {
		safe := security.RedactSensitiveText(strings.ToValidUTF8(output, "�"))
		if !safe.Unsafe && b.useInline(call.ID, safe.Text) {
			return safe.Text, nil
		}
	}
	if !b.capture || output == "" {
		return outputEvidenceUnavailable(result.Success), nil
	}
	var runID, taskID string
	for _, fact := range result.CompactFacts {
		if runID == "" {
			runID = fact.RunID
		}
		if taskID == "" {
			taskID = fact.TaskID
		}
	}
	if !tooloutput.CanRead(ctx, taskID != "") {
		return outputEvidenceUnavailable(result.Success), nil
	}
	evidence, err := store.NewToolOutput(output, protocol.FaceDetailModeTransparent, time.Now())
	if err != nil || len(evidence.Content) > b.evidenceBytes {
		return outputEvidenceUnavailable(result.Success), nil
	}
	evidence.RunID, evidence.TaskID = runID, taskID
	outcome := "failed"
	if result.Success {
		outcome = "succeeded"
	}
	summary := fmt.Sprintf("tool %s; output_id=%s status=%s bytes=%d digest=%s; read_tool_output reads retained text",
		outcome, evidence.ID, evidence.Status, len(evidence.Content), evidence.Digest)
	if !b.useInline(call.ID, summary) {
		summary = fmt.Sprintf("tool %s; output_id=%s", outcome, evidence.ID)
		if !b.useInline(call.ID, summary) {
			summary = fmt.Sprintf("tool %s; see tool output list", outcome)
		}
	}
	b.evidenceBytes -= len(evidence.Content)
	return summary, &pendingToolOutput{output: evidence, tool: call.Name, fallback: &executor.ToolResult{
		Success: result.Success, CompactReason: result.CompactReason,
		CompactFacts: append([]executor.CompactFact(nil), result.CompactFacts...),
	}}
}

func (c *Core) saveToolBatch(ctx context.Context, batch []llm.Message, evidence map[int]*pendingToolOutput) error {
	pending := c.prepareToolBatchPending(ctx, batch)
	err := c.saveSessionLockedWithCheckpoint(batch, pending, "", "", evidence)
	if !errors.Is(err, store.ErrToolOutputWrite) {
		return err
	}
	for index, output := range evidence {
		message := &batch[index]
		message.Content = outputEvidenceUnavailable(output.fallback.Success)
		message.CompactProjection = compact.ProjectToolResultInCatalog(c.Catalog(), output.tool, output.fallback, message.Content, "")
	}
	// 第一次事务没有生效。降级只重新提交历史，工具本身已经有终态。
	return c.saveSessionLockedWithCheckpoint(batch, c.prepareToolBatchPending(ctx, batch), "", "", nil)
}
