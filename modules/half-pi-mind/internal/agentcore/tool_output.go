package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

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
	toolOutputInlineLimit  = 32 << 10
	toolBatchInlineLimit   = 128 << 10
	toolBatchEvidenceLimit = 4 << 20
	toolOutputPreviewSide  = 12 << 10
	toolOutputRecallBytes  = 64 << 10
	toolOutputEvictionNote = "earlier page omitted from context to save tokens; do not re-read unless needed"
	toolOutputPageTooLarge = "page details exceed the model budget; request a smaller limit if needed"
	toolOutputFallbackOK   = "tool succeeded; output evidence unavailable"
	toolOutputFallbackErr  = "tool failed; output evidence unavailable"
	toolOutputReferenceOK  = "tool succeeded; output_id=00000000000000000000000000000000"
)

type toolOutputBudget struct {
	inlineBytes   int
	evidenceBytes int
	extraTokens   int64
	baseline      string
	notice        string
	capture       bool
}

func (c *Core) newToolOutputBudget(ctx context.Context, preflight modelPreflight, usage llm.Usage, reply llm.Message, notice string) (*toolOutputBudget, error) {
	c.stateMu.RLock()
	capture := !c.disableToolOutputCapture
	c.stateMu.RUnlock()
	runtime, _, _ := c.modelConfig(ctx)
	capture = capture && tooloutput.CanRead(ctx, false)
	estimate := max(preflight.estimated, int64(usage.InputTokens)) + toolMessageTokens(reply)
	allocate := func(baseline string) *toolOutputBudget {
		budget := &toolOutputBudget{
			inlineBytes:   toolBatchInlineLimit - len(reply.ToolCalls)*len(baseline),
			evidenceBytes: toolBatchEvidenceLimit, extraTokens: int64(toolBatchInlineLimit),
			baseline: baseline, notice: notice, capture: capture,
		}
		if runtime.MainContextWindow > 0 {
			budget.extraTokens = runtime.InputBudget() - estimate
			for _, call := range reply.ToolCalls {
				budget.extraTokens -= toolMessageTokens(llm.Message{Role: llm.RoleTool, ToolID: call.ID, Content: baseline})
			}
		}
		if notice != "" {
			budget.inlineBytes -= len(notice)
			budget.extraTokens -= toolMessageTokens(llm.Message{Content: notice})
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
	if len(content)+len(b.notice) > toolOutputInlineLimit || bytes > b.inlineBytes || tokens > b.extraTokens {
		return false
	}
	b.inlineBytes -= bytes
	b.extraTokens -= tokens
	return true
}

type chatOutputPage struct {
	protocol.ToolOutputPage
	note string
}

type chatToolOutputState struct {
	callSeq              int
	pages                map[int]chatOutputPage
	loopNotices          map[int]string
	expanded             bool
	expandedTaskEvidence bool
}

type chatToolOutputStateKey struct{}

func (c *Core) withToolOutputState(ctx context.Context) context.Context {
	c.stateMu.RLock()
	db, conversation, group := c.store, c.sessionID, c.groupID
	c.stateMu.RUnlock()
	ctx = tooloutput.WithStore(ctx, db, conversation, group)
	return context.WithValue(ctx, chatToolOutputStateKey{}, &chatToolOutputState{
		pages: make(map[int]chatOutputPage), loopNotices: make(map[int]string),
	})
}

func toolOutputState(ctx context.Context) *chatToolOutputState {
	state, _ := ctx.Value(chatToolOutputStateKey{}).(*chatToolOutputState)
	return state
}

// recallOutputPages 在模型请求转换之前为当轮工具回执重新读取有权查看的正文。
// 从本轮最新的页开始展开，后续 Chat、Face 历史和 Compact 始终只看到页元数据。
func (c *Core) recallOutputPages(ctx context.Context, messages []llm.Message) []llm.Message {
	state := toolOutputState(ctx)
	if state == nil {
		return messages
	}
	state.expanded = false
	state.expandedTaskEvidence = false
	if len(state.pages) == 0 && len(state.loopNotices) == 0 {
		return messages
	}
	canRead := len(state.pages) > 0 && tooloutput.CanRead(ctx, false)
	remaining, callSeq := toolOutputRecallBytes, state.callSeq
	for i := len(messages) - 1; i >= 0 && callSeq > 0; i-- {
		msg := &messages[i]
		if msg.Role == llm.RoleUser {
			break
		}
		if msg.Role != llm.RoleTool {
			continue
		}
		if page, ok := state.pages[callSeq]; canRead && ok && msg.RequestID == requestctx.RequestID(ctx) &&
			msg.Content == encodeToolOutputPage(page.ToolOutputPage) {
			length := page.NextOffset - page.Offset
			switch {
			case page.note != "":
				msg.Content = encodeToolOutputPageNote(page.ToolOutputPage, page.note)
			case length > remaining:
				remaining = 0
				msg.Content = encodeToolOutputPageNote(page.ToolOutputPage, toolOutputEvictionNote)
			default:
				if current, err := tooloutput.Read(ctx, page.OutputID, page.Offset, length); err == nil &&
					current.Status == protocol.ToolOutputAvailable && current.Digest == page.Digest {
					msg.Content = encodeToolOutputPage(current.ToolOutputPage)
					remaining -= len(current.Details)
					state.expanded = true
					state.expandedTaskEvidence = state.expandedTaskEvidence || current.TaskEvidence
				}
			}
		}
		if notice := state.loopNotices[callSeq]; notice != "" {
			msg.Content += notice
		}
		callSeq--
	}
	return messages
}

func encodeToolOutputPage(page protocol.ToolOutputPage) string {
	encoded, _ := json.Marshal(page)
	return string(encoded)
}

func encodeToolOutputPageNote(page protocol.ToolOutputPage, note string) string {
	encoded, _ := json.Marshal(struct {
		protocol.ToolOutputPage
		Note string `json:"note"`
	}{page, note})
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

func toolResultText(result *executor.ToolResult) string {
	if result.Success {
		return result.Output
	}
	return result.Error
}

func (b *toolOutputBudget) project(ctx context.Context, call llm.ToolCall, result *executor.ToolResult) (string, *pendingToolOutput) {
	output := toolResultText(result)
	if call.Name == tooloutput.ReadToolName && result.Success {
		state := toolOutputState(ctx)
		if page, ok := result.Data.(protocol.ToolOutputPage); ok && page.NextOffset > page.Offset && state != nil {
			if text, err := tooloutput.Read(ctx, page.OutputID, page.Offset, page.NextOffset-page.Offset); err == nil &&
				text.Status == protocol.ToolOutputAvailable && text.Digest == page.Digest {
				if b.useInline(call.ID, encodeToolOutputPage(text.ToolOutputPage)) {
					state.pages[state.callSeq] = chatOutputPage{ToolOutputPage: page}
					return output, nil
				}
				if b.useInline(call.ID, encodeToolOutputPageNote(page, toolOutputPageTooLarge)) {
					state.pages[state.callSeq] = chatOutputPage{ToolOutputPage: page, note: toolOutputPageTooLarge}
					return output, nil
				}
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
	summary := b.spillPreview(call.ID, evidence)
	if summary == "" {
		summary = fmt.Sprintf("tool %s; output_id=%s status=%s bytes=%d digest=%s; read_tool_output reads retained text",
			outcome, evidence.ID, evidence.Status, len(evidence.Content), evidence.Digest)
		if !b.useInline(call.ID, summary) {
			summary = fmt.Sprintf("tool %s; output_id=%s", outcome, evidence.ID)
			if !b.useInline(call.ID, summary) {
				summary = fmt.Sprintf("tool %s; see tool output list", outcome)
			}
		}
	}
	b.evidenceBytes -= len(evidence.Content)
	return summary, &pendingToolOutput{output: evidence, tool: call.Name, fallback: &executor.ToolResult{
		Success: result.Success, CompactReason: result.CompactReason,
		CompactFacts: append([]executor.CompactFact(nil), result.CompactFacts...),
	}}
}

func (b *toolOutputBudget) spillPreview(toolID string, evidence *store.ToolOutput) string {
	// 使用已通过证据存储脱敏检查的正文，避免截断跨边界的秘密。
	content := evidence.Content
	marker := func(omitted int) string {
		return fmt.Sprintf("\n... [truncated %d bytes; output_id=%s; total_bytes=%d; use read_tool_output to inspect omitted middle] ...\n",
			omitted, evidence.ID, len(content))
	}
	room := min(toolOutputInlineLimit-len(b.notice), b.inlineBytes+len(b.baseline)) - len(marker(len(content)))
	for retained := min(2*toolOutputPreviewSide, room, len(content)-1); retained >= 2; retained /= 2 {
		headEnd, tailStart := retained/2, len(content)-(retained-retained/2)
		for !utf8.RuneStart(content[headEnd]) {
			headEnd--
		}
		for tailStart < len(content) && !utf8.RuneStart(content[tailStart]) {
			tailStart++
		}
		if headEnd == 0 || tailStart == len(content) {
			break
		}
		preview := string(content[:headEnd]) + marker(tailStart-headEnd) + string(content[tailStart:])
		if b.useInline(toolID, preview) {
			return preview
		}
	}
	return ""
}

func (c *Core) saveToolBatch(ctx context.Context, batch []llm.Message, evidence map[int]*pendingToolOutput) error {
	save := func(evidence map[int]*pendingToolOutput) error {
		if batch[0].Aborted {
			return c.saveReplyBatchLocked(ctx, batch, evidence)
		}
		return c.saveSessionLockedWithCheckpoint(batch, c.prepareToolBatchPending(ctx, batch), "", "", evidence)
	}
	err := save(evidence)
	if !errors.Is(err, store.ErrToolOutputWrite) {
		return err
	}
	for index, output := range evidence {
		message := &batch[index]
		message.Content = outputEvidenceUnavailable(output.fallback.Success)
		message.CompactProjection = compact.ProjectToolResultInCatalog(c.Catalog(), output.tool, output.fallback, message.Content, "")
	}
	// 第一次事务没有生效。降级只重新提交历史，工具本身已经有终态。
	return save(nil)
}
