package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/events"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/tooloutput"
)

const doomLoopNoticeReserve = "\n[doom_loop_guard: warning (generic_repeat, repeat=999) — tool \"placeholder_tool_name\" is repeating without observable progress; change strategy or summarize findings for the user.]"

// ErrAbortedHistoryWrite 表示无法保存已中断回复或其工具结果。
var ErrAbortedHistoryWrite = errors.New("save interrupted reply")

func toolsToDefs(tools []executor.Tool) []llm.ToolDef {
	var defs []llm.ToolDef
	for _, tool := range tools {
		schema := tool.SchemaParameters()
		if props, ok := schema["properties"].(map[string]any); ok {
			if !tool.OwnsConfirm && tool.Name != delegation.ToolName {
				props["confirm"] = map[string]any{
					"type": "boolean", "description": "设为 true 会在执行前请求用户确认，用于有风险的操作",
				}
			}
			if tool.Name == "read_file" {
				delete(props, "workspace_instructions")
			}
			if tool.Annotations.WorkspaceBound {
				props["hand_id"] = map[string]any{
					"type": "string", "description": "目标 Hand ID；省略时使用当前会话默认 Hand",
				}
			}
			if tool.Name == "exec_command" && tool.Annotations.WorkspaceBound {
				props["durable"] = map[string]any{"type": "boolean", "description": "作为 Hand 持久化后台任务启动，强制确认"}
				props["task_timeout_ms"] = map[string]any{"type": "integer", "description": "持久后台任务最长运行毫秒数"}
			}
		}
		defs = append(defs, llm.ToolDef{Name: tool.Name, Description: tool.Description, Parameters: schema})
	}
	return defs
}

// Chat 处理一轮用户输入，并发布完整的 message/model/tool 生命周期。
func (c *Core) Chat(ctx context.Context, input string) (reply string, err error) {
	return c.ChatWithTransport(ctx, input, ChatTransport{})
}

// ChatWithTransport 处理一轮用户输入，并把可见流显式交给 transport。
// transport 不是 lifecycle Hook；安全 Guard、Transformer 和 Auditor 只通过 Registry 注册。
func (c *Core) ChatWithTransport(ctx context.Context, input string, transport ChatTransport) (reply string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if corelifecycle.IsHookContext(ctx) {
		return "", fmt.Errorf("synchronous lifecycle Hook reentrancy is not allowed")
	}
	c.chatMu.Lock()
	defer c.chatMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, err = c.resolveChatModel(ctx, true)
	if err != nil {
		return "", err
	}
	_, providerID, modelID := c.modelConfig(ctx)
	provider := c.llm
	if current, ok := ctx.Value(chatModelKey{}).(chatModel); ok {
		provider = current.resolution.Provider
	}
	turnReasoning := make(map[int]llm.Message)
	ctx = context.WithValue(ctx, turnReasoningKey{}, turnReasoning)
	ctx = withTurnVisionCache(ctx)
	ctx = c.withToolOutputState(ctx)
	outputState := toolOutputState(ctx)
	requestID := requestctx.RequestID(ctx)
	traceMeta := c.newChatMeta(ctx)
	c.publishLifecycle(ctx, traceMeta, corelifecycle.PhaseChatReceived, corelifecycle.RedactedEvent{})
	defer func() {
		outcome := lifecycleOutcome(ctx, err)
		if errors.Is(err, ErrAbortedHistoryWrite) {
			outcome = corelifecycle.OutcomeFailed
		}
		c.publishLifecycle(ctx, traceMeta, corelifecycle.PhaseChatFinished, corelifecycle.RedactedEvent{
			Outcome: outcome,
		})
	}()

	originalInput := input
	input, err = c.admitMessage(ctx, traceMeta, input)
	if err != nil {
		return "", err
	}
	ctx, err = c.freezeChatReports(ctx, input, originalInput)
	if err != nil {
		return "", fmt.Errorf("prepare Chat reports: %w", err)
	}
	ctx, userMessage, err := c.freezeUserContext(ctx, traceMeta.ChildMeta(corelifecycle.SourceMind).WithNode("mind"), input, requestID)
	if userMessage.Role == "" {
		return "", err
	}
	if saveErr := c.saveSessionLocked(userMessage); saveErr != nil {
		return "", saveErr
	}
	c.publishLifecycle(ctx, traceMeta, corelifecycle.PhaseMessagePersisted, corelifecycle.RedactedEvent{
		InputLength: len(input), InputDigest: corelifecycle.HashString(input),
	})
	if err != nil {
		return "", err
	}

	loopGuard := newDoomLoopGuard(c.DoomLoop)
	for step := 0; ; step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if c.MaxToolSteps > 0 && step >= c.MaxToolSteps {
			return "", fmt.Errorf("tool call loop exceeded max steps")
		}
		responseIndex := step + 1
		modelMeta := traceMeta.ChildMeta(corelifecycle.SourceMind).WithNode("mind")
		preflight, prepareErr := c.preflightModelRequest(ctx, modelMeta)
		if prepareErr != nil {
			err = prepareErr
			return "", err
		}
		if changed, compactErr := c.observeModelBudget(ctx, step == 0, preflight); compactErr != nil {
			err = compactErr
			return "", err
		} else if changed {
			if step == 0 {
				if anchorErr := c.reanchorUserContext(ctx); anchorErr != nil {
					err = anchorErr
					return "", err
				}
			}
			preflight, prepareErr = c.preflightModelRequest(ctx, modelMeta)
			if prepareErr != nil {
				err = prepareErr
				return "", err
			}
		}
		if !c.modelReportContextUnchanged(ctx, preflight) {
			preflight, prepareErr = c.preflightModelRequest(ctx, modelMeta)
			if prepareErr != nil {
				err = prepareErr
				return "", err
			}
		}
		if budgetErr := c.enforceModelBudget(ctx, preflight); budgetErr != nil {
			err = budgetErr
			return "", err
		}
		if outputState.expanded && !tooloutput.CanRead(ctx, outputState.expandedTaskEvidence) {
			err = fmt.Errorf("tool output authorization changed before provider dispatch")
			return "", err
		}
		if prepareErr = c.admitModelRequest(ctx, modelMeta, preflight); prepareErr != nil {
			err = prepareErr
			return "", err
		}
		req := preflight.request
		registry := c.lifecycleRegistry()
		buffered := registry != nil && registry.RequiresBufferedDelivery(modelMeta)
		c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseModelRequested, corelifecycle.RedactedEvent{
			InputLength: len(req.Messages), ProviderID: providerID, ModelID: modelID,
		})
		if !c.modelReportContextUnchanged(ctx, preflight) {
			err = fmt.Errorf("model report authorization changed before provider dispatch")
			return "", err
		}
		if outputState.expanded && !tooloutput.CanRead(ctx, outputState.expandedTaskEvidence) {
			err = fmt.Errorf("tool output authorization changed before provider dispatch")
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}

		var streamMu sync.Mutex
		var streamed strings.Builder
		var thinking strings.Builder
		thinkingFull := false
		streamFrozen := false
		freezeStream := func() (string, string) {
			streamMu.Lock()
			defer streamMu.Unlock()
			streamFrozen = true
			return streamed.String(), thinking.String()
		}
		resp, callErr := llm.ChatWithCallbacks(ctx, provider, req, llm.StreamCallbacks{OnThinking: func(delta string) error {
			streamMu.Lock()
			if streamFrozen || ctx.Err() != nil {
				streamFrozen = true
				streamMu.Unlock()
				if err := ctx.Err(); err != nil {
					return err
				}
				return context.Canceled
			}
			if thinkingFull {
				streamMu.Unlock()
				return nil
			}
			remaining := protocol.MaxFaceReasoningBytes - thinking.Len()
			if len(delta) > remaining {
				thinkingFull = true
				for remaining > 0 && !utf8.RuneStart(delta[remaining]) {
					remaining--
				}
				delta = delta[:remaining]
			}
			streamMu.Unlock()
			if delta != "" && !buffered && transport.ThinkingDelta != nil {
				if err := transport.ThinkingDelta(ChatTextDelta{ResponseIndex: responseIndex, Delta: delta}); err != nil {
					streamMu.Lock()
					streamFrozen = true
					streamMu.Unlock()
					return err
				}
			}
			streamMu.Lock()
			if !streamFrozen {
				thinking.WriteString(delta)
			}
			streamMu.Unlock()
			return nil
		}, OnText: func(delta string) error {
			streamMu.Lock()
			if streamFrozen || ctx.Err() != nil {
				streamFrozen = true
				streamMu.Unlock()
				if err := ctx.Err(); err != nil {
					return err
				}
				return context.Canceled
			}
			streamMu.Unlock()
			if !buffered && transport.TextDelta != nil {
				if err := transport.TextDelta(ChatTextDelta{ResponseIndex: responseIndex, Delta: delta}); err != nil {
					streamMu.Lock()
					streamFrozen = true
					streamMu.Unlock()
					return err
				}
			}
			streamMu.Lock()
			if !streamFrozen {
				streamed.WriteString(delta)
			}
			streamMu.Unlock()
			c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseModelDelta, corelifecycle.RedactedEvent{
				OutputLength: len(delta), ProviderID: providerID, ModelID: modelID,
				Sensitive: map[string]any{"delta": delta},
			})
			return nil
		}})
		streamedText, thinkingText := freezeStream()
		var deliveredText, deliveredThinking string
		if !buffered {
			deliveredText, deliveredThinking = streamedText, thinkingText
		}
		if callErr != nil {
			c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseModelFailed, corelifecycle.RedactedEvent{
				Outcome: lifecycleOutcome(ctx, callErr), ReasonCode: "provider_error",
			})
			err = fmt.Errorf("LLM call failed: %w", callErr)
			return "", c.retainAbortedPartialLocked(ctx, err, requestID, deliveredText, deliveredThinking)
		}
		if err := ctx.Err(); err != nil {
			return "", c.retainAbortedPartialLocked(ctx, err, requestID, deliveredText, deliveredThinking)
		}
		if resp == nil || streamedText != resp.Content {
			err = fmt.Errorf("LLM stream content mismatch")
			c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseModelFailed, corelifecycle.RedactedEvent{
				Outcome: corelifecycle.OutcomeFailed, ReasonCode: "stream_mismatch",
			})
			return "", err
		}
		c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseModelResponseReceived, corelifecycle.RedactedEvent{
			OutputLength: len(resp.Content), InputDigest: corelifecycle.HashString(resp.Content),
			ProviderID: providerID, ModelID: modelID,
			Sensitive: map[string]any{"content": resp.Content},
		})
		c.recordUsageAnchor(ctx, preflight, resp.Usage)
		c.recordChatUsage(ctx, resp.Usage, transport.UsageRecorded)
		if resp.FinishReason == "length" && strings.TrimSpace(resp.Content) == "" && len(resp.ToolCalls) == 0 {
			err = fmt.Errorf("model output hit max_tokens limit before producing an answer (increase max_tokens or lower reasoning_effort)")
			c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseModelFailed, corelifecycle.RedactedEvent{
				Outcome: corelifecycle.OutcomeFailed, ReasonCode: "max_tokens_exhausted",
				ProviderID: providerID, ModelID: modelID,
			})
			return "", err
		}
		content, reasoningView, deliveryErr := c.prepareAssistantDelivery(ctx, modelMeta, resp.Content, thinkingText)
		if deliveryErr != nil {
			return "", c.retainAbortedPartialLocked(ctx, deliveryErr, requestID, deliveredText, deliveredThinking)
		}
		if err := ctx.Err(); err != nil {
			return "", c.retainAbortedPartialLocked(ctx, err, requestID, deliveredText, deliveredThinking)
		}
		resp.Content = content
		assistantMsg := llm.Message{
			Role: llm.RoleAssistant, Content: content, RequestID: requestID,
			ReasoningContent: reasoningView, ToolCalls: resp.ToolCalls,
		}
		var outputBudget *toolOutputBudget
		if len(resp.ToolCalls) > 0 {
			notice := ""
			if loopGuard.mayWarnNext() {
				notice = doomLoopNoticeReserve
			}
			outputBudget, err = c.newToolOutputBudget(ctx, preflight, resp.Usage, assistantMsg, notice)
			if err != nil {
				return "", c.retainAbortedPartialLocked(ctx, err, requestID, deliveredText, deliveredThinking)
			}
		}
		var pendingSteers []SteerMessage
		if len(resp.ToolCalls) == 0 {
			drain := transport.DrainFinalSteers
			if drain == nil {
				drain = transport.DrainSteers
			}
			if drain != nil {
				pendingSteers = drain()
			}
			if len(pendingSteers) == 0 {
				err = c.saveFinalReplyLocked(ctx, assistantMsg)
			} else {
				err = c.saveSessionLocked(assistantMsg)
			}
			if err != nil {
				return "", err
			}
			if len(pendingSteers) > 0 {
				c.retainTurnReasoning(turnReasoning, assistantMsg, resp, 1)
			}
		}
		retainUncommittedReply := func(err error) error {
			if len(resp.ToolCalls) == 0 {
				return err
			}
			return c.retainAbortedPartialLocked(ctx, err, requestID, deliveredText, deliveredThinking)
		}
		if buffered {
			if err := ctx.Err(); err != nil {
				return "", retainUncommittedReply(err)
			}
			if transport.ThinkingDelta != nil && reasoningView != "" {
				if callbackErr := transport.ThinkingDelta(ChatTextDelta{ResponseIndex: responseIndex, Delta: reasoningView}); callbackErr != nil {
					return "", retainUncommittedReply(callbackErr)
				}
			}
			deliveredThinking = reasoningView
			if err := ctx.Err(); err != nil {
				return "", retainUncommittedReply(err)
			}
			if transport.TextDelta != nil && content != "" {
				if callbackErr := transport.TextDelta(ChatTextDelta{ResponseIndex: responseIndex, Delta: content}); callbackErr != nil {
					return "", retainUncommittedReply(callbackErr)
				}
			}
			deliveredText = content
		}
		if transport.ResponseCompleted != nil {
			if callbackErr := transport.ResponseCompleted(ChatResponse{
				ResponseIndex: responseIndex, Content: content, HasToolCalls: len(resp.ToolCalls) > 0,
			}); callbackErr != nil {
				return "", retainUncommittedReply(fmt.Errorf("complete LLM stream response: %w", callbackErr))
			}
		}
		c.publishLifecycle(ctx, modelMeta, corelifecycle.PhaseAssistantDelivered, corelifecycle.RedactedEvent{
			OutputLength: len(content), InputDigest: corelifecycle.HashString(content),
			ProviderID: providerID, ModelID: modelID,
			Sensitive: map[string]any{"content": content},
		})
		if len(resp.ToolCalls) == 0 {
			if len(pendingSteers) == 0 {
				return content, nil
			}
			input, _, err = c.applyPendingSteers(ctx, traceMeta, requestID, transport, pendingSteers)
			if err != nil {
				return "", err
			}
			loopGuard.Reset()
			continue
		}
		batch := make([]llm.Message, 1, 1+len(resp.ToolCalls))
		batch[0] = assistantMsg
		evidence := make(map[int]*pendingToolOutput)
		for callIdx, call := range resp.ToolCalls {
			if err := ctx.Err(); err != nil {
				return "", c.interruptToolBatchLocked(ctx, err, batch, evidence, deliveredText, deliveredThinking)
			}
			cleanArgs, forceApproval := c.prepareToolArgs(call.Name, call.Args)
			preDecision := loopGuard.BeforeDispatch(call.Name, cleanArgs)
			if preDecision.Action == doomLoopActionCircuitBreaker {
				if len(batch) > 1 {
					skipMsg := "tool call skipped: doom-loop circuit breaker triggered"
					for _, skipped := range resp.ToolCalls[callIdx:] {
						batch = append(batch, llm.Message{
							Role: llm.RoleTool, ToolID: skipped.ID, Content: skipMsg, RequestID: requestID,
						})
					}
					if err = c.saveToolBatch(ctx, batch, evidence); err != nil {
						return "", err
					}
				}
				summaryMeta := traceMeta.ChildMeta(corelifecycle.SourceMind).WithNode("mind")
				summary, reasoning, deliveryErr := c.prepareAssistantDelivery(ctx, summaryMeta, doomLoopCircuitBreakerSummary(preDecision), "")
				if deliveryErr != nil {
					return "", deliveryErr
				}
				finalMsg := llm.Message{Role: llm.RoleAssistant, Content: summary, ReasoningContent: reasoning, RequestID: requestID}
				if err = c.saveFinalReplyLocked(ctx, finalMsg); err != nil {
					return "", err
				}
				if transport.ThinkingDelta != nil && reasoning != "" {
					if callbackErr := transport.ThinkingDelta(ChatTextDelta{ResponseIndex: responseIndex + 1, Delta: reasoning}); callbackErr != nil {
						return "", callbackErr
					}
				}
				if transport.TextDelta != nil && summary != "" {
					if callbackErr := transport.TextDelta(ChatTextDelta{ResponseIndex: responseIndex + 1, Delta: summary}); callbackErr != nil {
						return "", callbackErr
					}
				}
				if transport.ResponseCompleted != nil {
					if callbackErr := transport.ResponseCompleted(ChatResponse{
						ResponseIndex: responseIndex + 1, Content: summary, HasToolCalls: false,
					}); callbackErr != nil {
						return "", fmt.Errorf("complete LLM stream response: %w", callbackErr)
					}
				}
				c.publishLifecycle(ctx, summaryMeta, corelifecycle.PhaseAssistantDelivered, corelifecycle.RedactedEvent{
					OutputLength: len(summary), InputDigest: corelifecycle.HashString(summary),
					ProviderID: providerID, ModelID: modelID, Sensitive: map[string]any{"content": summary},
				})
				return summary, nil
			}
			outputState.callSeq++
			if c.Debug {
				c.publish(events.LevelDebug, events.TypeToolCall, fmt.Sprintf("%s(%s)", call.Name, corelifecycle.HashDigest(cleanArgs)))
			}
			if transport.ToolCalled != nil {
				transport.ToolCalled(ChatToolCall{Tool: call.Name, ArgsDigest: corelifecycle.HashDigest(cleanArgs), Args: append(json.RawMessage(nil), cleanArgs...)})
			}
			toolMeta := modelMeta.ChildMeta(corelifecycle.SourceMind).WithNode("mind")
			catalogVersion := executor.CatalogVersion{
				Revision: preflight.environment.ToolRevision, Digest: preflight.environment.ToolDigest,
			}
			toolCtx := executor.WithCatalogVersion(ctx, catalogVersion)
			if call.Name == delegation.ToolName {
				toolCtx = delegation.WithCallSequence(toolCtx, outputState.callSeq, catalogVersion)
			}
			const captureLimit = store.MaxToolOutputCaptureBytes / 2
			if limit := executor.FinalOutputLimit(toolCtx); limit == 0 || limit > captureLimit {
				toolCtx = executor.WithFinalOutputLimit(toolCtx, captureLimit)
			}
			if transport.ToolProgress != nil {
				toolCtx = executor.WithProgress(toolCtx, func(progress executor.Progress) {
					transport.ToolProgress(ChatToolProgress{Tool: call.Name, Kind: progress.Kind, Data: progress.Data})
				})
			}
			var result *executor.ToolResult
			if preDecision.Action == doomLoopActionCritical {
				result = &executor.ToolResult{Success: false, Error: doomLoopCriticalError(preDecision)}
			} else {
				result = c.executeToolWithMeta(toolCtx, call.Name, cleanArgs, forceApproval, input, toolMeta)
				if postDecision := loopGuard.AfterDispatch(call.Name, cleanArgs, result); postDecision.Action == doomLoopActionWarning {
					outputState.loopNotices[outputState.callSeq] = doomLoopWarningNotice(postDecision)
				}
			}
			output, artifact := outputBudget.project(toolCtx, call, result)
			ref := ""
			if artifact != nil {
				evidence[len(batch)] = artifact
				ref = artifact.output.ID
			}
			if transport.ToolCompleted != nil {
				stdout, stderr := result.Output, result.Error
				if stdout == stderr {
					stdout = ""
				}
				transport.ToolCompleted(ChatToolResult{
					Tool: call.Name, Success: result.Success, Stdout: stdout, Stderr: stderr,
					Blocks: c.artifactDisplayBlocks(toolCtx, call.Name, result),
				})
			}
			if c.Debug {
				c.publish(events.LevelDebug, events.TypeToolResult, fmt.Sprintf("%s success=%t", call.Name, result.Success))
			}
			batch = append(batch, llm.Message{
				Role: llm.RoleTool, ToolID: call.ID, Content: output, RequestID: requestID,
				CompactProjection: compact.ProjectToolResultInCatalog(c.Catalog(), call.Name, result, output, ref),
			})
		}
		if err := ctx.Err(); err != nil {
			return "", c.interruptToolBatchLocked(ctx, err, batch, evidence, deliveredText, deliveredThinking)
		}
		if err = c.saveToolBatch(ctx, batch, evidence); err != nil {
			return "", err
		}
		c.retainTurnReasoning(turnReasoning, assistantMsg, resp, len(batch))
		steeredInput, applied, steerErr := c.applyPendingSteers(ctx, traceMeta, requestID, transport, nil)
		if steerErr != nil {
			return "", steerErr
		}
		if applied > 0 {
			input = steeredInput
			loopGuard.Reset()
		}
	}
}

func (c *Core) interruptToolBatchLocked(ctx context.Context, cause error, batch []llm.Message, evidence map[int]*pendingToolOutput, content, reasoning string) error {
	assistant := &batch[0]
	if len(batch) == 1 {
		return c.retainAbortedPartialLocked(ctx, cause, assistant.RequestID, content, reasoning)
	}
	assistant.Aborted = errors.Is(cause, context.Canceled)
	for _, skipped := range assistant.ToolCalls[len(batch)-1:] {
		batch = append(batch, llm.Message{
			Role: llm.RoleTool, ToolID: skipped.ID, RequestID: assistant.RequestID,
			Content: "tool call cancelled before execution: " + cause.Error(),
		})
	}
	if err := c.saveToolBatch(context.WithoutCancel(ctx), batch, evidence); err != nil {
		return fmt.Errorf("%w: %w", ErrAbortedHistoryWrite, err)
	}
	return cause
}

func (c *Core) retainAbortedPartialLocked(ctx context.Context, cause error, requestID, content, reasoning string) error {
	if !errors.Is(cause, context.Canceled) && !errors.Is(ctx.Err(), context.Canceled) {
		return cause
	}
	if !errors.Is(cause, context.Canceled) {
		cause = context.Canceled
	}
	if strings.TrimSpace(content) == "" && strings.TrimSpace(reasoning) == "" {
		return cause
	}
	// 中断保留的半截回复绝不携带未配对的 ToolCalls，避免破坏后续轮次的消息顺序。
	partial := llm.Message{
		Role:             llm.RoleAssistant,
		Content:          content,
		ReasoningContent: reasoning,
		RequestID:        requestID,
		Aborted:          true,
	}
	if err := c.saveFinalReplyLocked(ctx, partial); err != nil {
		return fmt.Errorf("%w: %w", ErrAbortedHistoryWrite, err)
	}
	return cause
}

func (c *Core) retainTurnReasoning(turnReasoning map[int]llm.Message, message llm.Message, response *llm.LLMResponse, batchSize int) {
	message.ReasoningContent, message.ReasoningSignature = response.ReasoningContent, response.ReasoningSignature
	message.ReasoningBlocks = response.ReasoningBlocks
	if c.store == nil || c.sessionID == "" {
		c.history[len(c.history)-batchSize] = message
	} else {
		turnReasoning[c.persistedSeq-batchSize+1] = message
	}
}

func (c *Core) applyPendingSteers(ctx context.Context, traceMeta corelifecycle.Meta, requestID string, transport ChatTransport, pending []SteerMessage) (lastInput string, applied int, err error) {
	if pending == nil && transport.DrainSteers != nil {
		pending = transport.DrainSteers()
	}
	for _, steer := range pending {
		if err := ctx.Err(); err != nil {
			return "", applied, err
		}
		admitted, err := c.admitMessage(ctx, traceMeta, steer.Content)
		if err != nil {
			return "", applied, err
		}
		if strings.TrimSpace(admitted) == "" || len(admitted) > protocol.MaxFaceChatContentBytes {
			return "", applied, fmt.Errorf("admitted Chat steer is empty or exceeds %d bytes", protocol.MaxFaceChatContentBytes)
		}
		if err := ctx.Err(); err != nil {
			return "", applied, err
		}
		message := llm.Message{Role: llm.RoleUser, Content: admitted, RequestID: requestID}
		if err := c.saveSessionLocked(message); err != nil {
			return "", applied, err
		}
		messageSeq := len(c.history)
		if c.store != nil && c.sessionID != "" {
			messageSeq = c.persistedSeq
		}
		c.publishLifecycle(ctx, traceMeta, corelifecycle.PhaseMessagePersisted, corelifecycle.RedactedEvent{
			InputLength: len(admitted), InputDigest: corelifecycle.HashString(admitted),
		})
		if transport.SteerApplied != nil {
			transport.SteerApplied(ChatSteerApplied{
				SteerID: steer.SteerID, Content: admitted, MessageSeq: messageSeq,
				AppliedAt: time.Now().UTC().Format(time.RFC3339Nano),
			})
		}
		lastInput = admitted
		applied++
	}
	return lastInput, applied, nil
}

func (c *Core) admitMessage(ctx context.Context, meta corelifecycle.Meta, input string) (string, error) {
	registry := c.lifecycleRegistry()
	if registry != nil {
		action, err := registry.Transform(ctx, corelifecycle.PhaseMessageBeforeAccept, corelifecycle.MutableAction{
			Meta: meta, Kind: "message", Fields: map[string]any{"content": input},
		})
		if err != nil {
			return "", fmt.Errorf("message transform failed: %w", err)
		}
		var ok bool
		input, ok = action.Fields["content"].(string)
		if !ok {
			return "", fmt.Errorf("message transformer returned invalid content")
		}
		verdict, guardErr := registry.Guard(ctx, corelifecycle.PhaseMessageBeforeAccept, corelifecycle.FrozenAction{
			Meta: meta, Kind: "message", Resource: meta.ConversationID,
			ArgsDigest: corelifecycle.HashString(input), Sensitive: map[string]any{"content": input},
		})
		if guardErr != nil || verdict == corelifecycle.VerdictDeny || verdict == corelifecycle.VerdictRequireApproval {
			return "", fmt.Errorf("message denied by input policy")
		}
	}
	if !utf8.ValidString(input) || len(input) > maxChatMessageBytes {
		return "", fmt.Errorf("message is invalid or exceeds %d bytes", maxChatMessageBytes)
	}
	if err := c.commitLifecycleAudit(ctx, meta, corelifecycle.PhaseMessageAdmitted, corelifecycle.AuditMutation{
		ActionKind: "message", ResourceName: meta.ConversationID,
		InputDigest: corelifecycle.HashString(input), Decision: "allow", ReasonCode: "message_admitted",
	}); err != nil {
		return "", fmt.Errorf("message admission audit failed: %w", err)
	}
	c.publishLifecycle(ctx, meta, corelifecycle.PhaseMessageAdmitted, corelifecycle.RedactedEvent{
		InputLength: len(input), InputDigest: corelifecycle.HashString(input),
	})
	return input, nil
}

func (c *Core) transformModelRequest(ctx context.Context, meta corelifecycle.Meta, messages []llm.Message) (*llm.LLMRequest, error) {
	request, _, err := c.buildModelRequest(ctx, meta, messages)
	return request, err
}

func (c *Core) buildModelRequest(ctx context.Context, meta corelifecycle.Meta, messages []llm.Message) (*llm.LLMRequest, modelReportContext, error) {
	registry := c.lifecycleRegistry()
	req, reportContext, err := c.assembleModelRequest(ctx, meta, messages, registry)
	if err != nil {
		return nil, modelReportContext{}, err
	}
	verdict, err := registry.Guard(ctx, corelifecycle.PhaseModelBeforeRequest, corelifecycle.FrozenAction{
		Meta: meta, Kind: "model_request", Resource: "llm", ArgsDigest: corelifecycle.HashString(req.System),
	})
	if err != nil || verdict == corelifecycle.VerdictDeny || verdict == corelifecycle.VerdictRequireApproval {
		return nil, modelReportContext{}, fmt.Errorf("model request denied")
	}
	return req, reportContext, nil
}

// assembleModelRequest 也用于用户消息落库前预估报告预算。派发前仍需完整预检与准入。
func (c *Core) assembleModelRequest(ctx context.Context, meta corelifecycle.Meta, messages []llm.Message, registry *corelifecycle.LifecycleRegistry) (*llm.LLMRequest, modelReportContext, error) {
	runtime, _, _ := c.modelConfig(ctx)
	tools := toolsToDefs(c.Catalog().Tools())
	req := &llm.LLMRequest{Messages: cloneMessages(messages), Tools: c.visibleModelTools(ctx, tools)}
	historyReports, historyDigest := c.projectHistoricalReports(ctx, req.Messages)
	if err := c.projectAttachedArtifacts(ctx, req.Messages); err != nil {
		return nil, modelReportContext{}, err
	}
	llm.MaterializeContextBlocks(req.Messages)
	if model, ok := ctx.Value(chatModelKey{}).(chatModel); ok {
		req.ReasoningEffort = model.resolution.ReasoningEffort
		req.Temperature = float32(model.resolution.Model.Temperature)
	}
	selectTurnReasoning(req.Messages)
	if runtime.MainMaxTokens > 0 {
		req.MaxTokens = runtime.MainMaxTokens
		if reserved := int(runtime.ReservedOutputTokens); reserved > 0 && reserved < req.MaxTokens {
			req.MaxTokens = reserved
		}
	}
	if registry == nil {
		return nil, modelReportContext{}, fmt.Errorf("model request lifecycle is unavailable")
	}
	action, err := registry.Transform(ctx, corelifecycle.PhaseModelBeforeRequest, corelifecycle.MutableAction{
		Meta: meta, Kind: "model_request", Fields: map[string]any{
			"system": req.System, "messages": cloneMessages(req.Messages), "tools": req.Tools,
		},
	})
	if err != nil {
		return nil, modelReportContext{}, fmt.Errorf("model request transform failed: %w", err)
	}
	var ok bool
	if req.System, ok = action.Fields["system"].(string); !ok || !utf8.ValidString(req.System) {
		return nil, modelReportContext{}, fmt.Errorf("model request transformer returned invalid system prompt")
	}
	if req.Messages, ok = action.Fields["messages"].([]llm.Message); !ok {
		return nil, modelReportContext{}, fmt.Errorf("model request transformer returned invalid messages")
	}
	req.Messages = cloneMessages(req.Messages)
	selectTurnReasoning(req.Messages)
	if req.Tools, ok = action.Fields["tools"].([]llm.ToolDef); !ok {
		return nil, modelReportContext{}, fmt.Errorf("model request transformer returned invalid tools")
	}
	if req.Tools, err = cloneToolDefs(req.Tools); err != nil {
		return nil, modelReportContext{}, err
	}
	req.Tools = c.visibleModelTools(ctx, req.Tools)
	reportContext := c.projectModelReports(ctx, req, runtime.InputBudget())
	reportContext.history, reportContext.historyDigest = historyReports, historyDigest
	if err := validateModelRequest(req); err != nil {
		return nil, modelReportContext{}, err
	}
	return req, reportContext, nil
}

// SetExposeUseHand 配置是否向模型公开自定义 Hand 工具调用入口。
func (c *Core) SetExposeUseHand(expose bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.exposeUseHand = expose
}

// SetEnableWebTools 配置是否向模型公开 Mind 的网络工具。
func (c *Core) SetEnableWebTools(enable bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.enableWebTools = enable
}

func (c *Core) visibleModelTools(ctx context.Context, defs []llm.ToolDef) []llm.ToolDef {
	c.stateMu.RLock()
	exposeUseHand, enableWebTools := c.exposeUseHand, c.enableWebTools
	c.stateMu.RUnlock()
	hasGrant := delegation.HasGrant(ctx)
	return slices.DeleteFunc(defs, func(def llm.ToolDef) bool {
		switch def.Name {
		case "use_hand":
			return !exposeUseHand
		case "exec_cmd", "exec_ps":
			return true
		case "web_search", "web_fetch":
			return !enableWebTools
		case delegation.ToolName:
			return !hasGrant
		default:
			return false
		}
	})
}

func (c *Core) preflightModelRequest(ctx context.Context, meta corelifecycle.Meta) (modelPreflight, error) {
	messages, contextVersion, degraded, err := c.rawContextView(ctx)
	if err != nil {
		return modelPreflight{}, err
	}
	messages = c.recallOutputPages(ctx, messages)
	environment := c.captureModelEnvironment(contextVersion)
	if turn, ok := ctx.Value(frozenReportTurnKey{}).(frozenReportTurn); ok && turn.mode != environment.Mode {
		return modelPreflight{}, fmt.Errorf("security mode changed before model preflight")
	}
	req, reportContext, err := c.buildModelRequest(ctx, meta, messages)
	if err != nil {
		return modelPreflight{}, err
	}
	c.stateMu.RLock()
	anchor := c.usageAnchor
	c.stateMu.RUnlock()
	_, providerID, modelID := c.modelConfig(ctx)
	estimator := compact.TokenEstimator{}
	estimated, _ := estimator.EstimateWithAnchor(*req, providerID, modelID, anchor)
	return modelPreflight{
		request: req, fingerprint: estimator.Fingerprint(*req),
		environment: environment, estimated: estimated, degraded: degraded, reports: reportContext,
	}, nil
}

func (c *Core) admitModelRequest(ctx context.Context, meta corelifecycle.Meta, preflight modelPreflight) error {
	if preflight.request == nil || !c.modelEnvironmentUnchanged(preflight.environment) || !c.modelReportContextUnchanged(ctx, preflight) ||
		(compact.TokenEstimator{}).Fingerprint(*preflight.request) != preflight.fingerprint {
		return fmt.Errorf("model request context changed before admission")
	}
	_, providerID, modelID := c.modelConfig(ctx)
	details := map[string]any{
		"provider_id": providerID, "model_id": modelID,
		"tool_catalog_revision": preflight.environment.ToolRevision, "tool_catalog_digest": preflight.environment.ToolDigest,
	}
	if preflight.reports.audit.Version != 0 {
		details["model_report_context"] = preflight.reports.audit
	}
	if err := c.commitLifecycleAudit(ctx, meta, corelifecycle.PhaseModelRequested, corelifecycle.AuditMutation{
		ActionKind: "model_request", ResourceName: "llm",
		InputDigest: corelifecycle.HashString(preflight.request.System), Decision: "allow", ReasonCode: "model_request_admitted",
		Details: details,
	}); err != nil {
		return fmt.Errorf("model request admission audit failed: %w", err)
	}
	return nil
}

func (c *Core) observeModelBudget(ctx context.Context, first bool, preflight modelPreflight) (bool, error) {
	c.stateMu.RLock()
	coordinator := c.compaction
	c.stateMu.RUnlock()
	runtime, _, _ := c.modelConfig(ctx)
	if coordinator == nil {
		return false, nil
	}
	return coordinator.ObserveModelBudget(ctx, BudgetObservation{
		FirstRequest: first, EstimatedTokens: preflight.estimated,
		HighLimit: runtime.HighLimit(), HardLimit: runtime.InputBudget(), Degraded: preflight.degraded != "",
	})
}

func (c *Core) enforceModelBudget(ctx context.Context, preflight modelPreflight) error {
	runtime, _, _ := c.modelConfig(ctx)
	if runtime.MainContextWindow == 0 || preflight.estimated <= runtime.InputBudget() {
		return nil
	}
	if preflight.degraded != "" {
		return compact.NewError(compact.ErrRepairRequired)
	}
	return compact.NewError(compact.ErrContextLimit)
}

func (c *Core) recordUsageAnchor(ctx context.Context, preflight modelPreflight, usage llm.Usage) {
	if usage.InputTokens <= 0 {
		return
	}
	_, providerID, modelID := c.modelConfig(ctx)
	c.stateMu.Lock()
	c.usageAnchor = &compact.UsageAnchor{
		ProviderID: providerID, ModelID: modelID,
		Fingerprint: preflight.fingerprint, InputTokens: int64(usage.InputTokens),
	}
	c.stateMu.Unlock()
}

type coreModelContextTransformer struct{ core *Core }

func (coreModelContextTransformer) ID() string { return "builtin.agentcore-model-context" }

func (t coreModelContextTransformer) Transform(_ context.Context, action corelifecycle.MutableAction) (corelifecycle.MutableAction, error) {
	if t.core == nil || action.Kind != "model_request" {
		return corelifecycle.MutableAction{}, fmt.Errorf("invalid model context action")
	}
	action.Fields["system"], _ = t.core.promptSnapshot()
	return action, nil
}

func cloneMessages(source []llm.Message) []llm.Message {
	clone := append([]llm.Message(nil), source...)
	for i := range clone {
		clone[i].ToolCalls = append([]llm.ToolCall(nil), source[i].ToolCalls...)
		clone[i].ReasoningBlocks = slices.Clone(source[i].ReasoningBlocks)
		clone[i].Images = slices.Clone(source[i].Images)
	}
	return clone
}

func cloneToolDefs(source []llm.ToolDef) ([]llm.ToolDef, error) {
	clone := append([]llm.ToolDef(nil), source...)
	for i := range clone {
		encoded, err := json.Marshal(source[i].Parameters)
		if err != nil {
			return nil, fmt.Errorf("clone tool schema %q: %w", source[i].Name, err)
		}
		var parameters any
		if err := json.Unmarshal(encoded, &parameters); err != nil {
			return nil, fmt.Errorf("clone tool schema %q: %w", source[i].Name, err)
		}
		clone[i].Parameters = parameters
	}
	return clone, nil
}

func validateModelRequest(request *llm.LLMRequest) error {
	const (
		maxMessages          = 10_000
		maxTools             = 512
		maxModelRequestBytes = 8 << 20
	)
	if request == nil || !utf8.ValidString(request.System) || len(request.System) > maxModelRequestBytes {
		return fmt.Errorf("model request has invalid system prompt")
	}
	total := len(request.System)
	if len(request.Messages) > maxMessages || len(request.Tools) > maxTools {
		return fmt.Errorf("model request exceeds item limits")
	}
	var totalImageBytes int
	for _, message := range request.Messages {
		switch message.Role {
		case llm.RoleSystem, llm.RoleUser, llm.RoleAssistant, llm.RoleTool:
		default:
			return fmt.Errorf("model request contains invalid message role %q", message.Role)
		}
		limit := maxChatMessageBytes
		if message.Role == llm.RoleUser {
			// XML 转义和引用会扩展已单独校验过的用户正文。
			limit += 2 << 20
		}
		if message.ContextBlocks != "" || !utf8.ValidString(message.Content) || len(message.Content) > limit {
			return fmt.Errorf("model request contains invalid message content")
		}
		if len(message.Images) > 0 {
			if message.Role != llm.RoleUser {
				return fmt.Errorf("model request contains images on non-user message")
			}
			for _, img := range message.Images {
				if !isSupportedVisionMediaType(img.MediaType) || img.Base64Data == "" {
					return fmt.Errorf("model request contains invalid image attachment")
				}
				totalImageBytes += len(img.Base64Data)
			}
			if totalImageBytes > maxModelImageBase64Bytes {
				return fmt.Errorf("model request image payload exceeds %d bytes", maxModelImageBase64Bytes)
			}
		}
		total += len(message.Content) + len(message.ReasoningContent) + len(message.ReasoningSignature)
		for _, block := range message.ReasoningBlocks {
			total += len(block.Redacted)
		}
		for _, call := range message.ToolCalls {
			total += len(call.ReasoningSignature)
		}
	}
	for _, tool := range request.Tools {
		if tool.Name == "" || !utf8.ValidString(tool.Name) || !utf8.ValidString(tool.Description) {
			return fmt.Errorf("model request contains invalid tool definition")
		}
		encoded, err := json.Marshal(tool.Parameters)
		if err != nil {
			return fmt.Errorf("model request contains invalid tool schema: %w", err)
		}
		total += len(tool.Name) + len(tool.Description) + len(encoded)
	}
	if total > maxModelRequestBytes {
		return fmt.Errorf("model request exceeds %d bytes", maxModelRequestBytes)
	}
	return nil
}

func (c *Core) prepareAssistantDelivery(ctx context.Context, meta corelifecycle.Meta, content, thinking string) (string, string, error) {
	registry := c.lifecycleRegistry()
	if registry == nil {
		return content, thinking, nil
	}
	fields := map[string]any{"content": content}
	if thinking != "" {
		fields["reasoning_content"] = thinking
	}
	action, err := registry.Transform(ctx, corelifecycle.PhaseAssistantBeforeDeliver, corelifecycle.MutableAction{
		Meta: meta, Kind: "assistant_response", Fields: fields,
	})
	if err != nil {
		return "", "", fmt.Errorf("assistant response transform failed: %w", err)
	}
	transformed, ok := action.Fields["content"].(string)
	if !ok || !utf8.ValidString(transformed) {
		return "", "", fmt.Errorf("assistant response transformer returned invalid content")
	}
	reasoning := ""
	checked := map[string]any{"content": transformed}
	digest := corelifecycle.HashString(transformed)
	if value, present := action.Fields["reasoning_content"]; present {
		reasoning, ok = value.(string)
		if !ok || !utf8.ValidString(reasoning) || len(reasoning) > protocol.MaxFaceReasoningBytes {
			return "", "", fmt.Errorf("assistant response transformer returned invalid reasoning_content")
		}
		if reasoning != "" {
			checked["reasoning_content"] = reasoning
			encoded, _ := json.Marshal(checked)
			digest = corelifecycle.HashDigest(encoded)
		}
	}
	verdict, err := registry.Guard(ctx, corelifecycle.PhaseAssistantBeforeDeliver, corelifecycle.FrozenAction{
		Meta: meta, Kind: "assistant_response", Resource: "llm",
		ArgsDigest: digest, Sensitive: checked,
	})
	if err != nil || verdict == corelifecycle.VerdictDeny || verdict == corelifecycle.VerdictRequireApproval {
		return "", "", fmt.Errorf("assistant response denied")
	}
	if err := c.commitLifecycleAudit(ctx, meta, corelifecycle.PhaseAssistantDelivered, corelifecycle.AuditMutation{
		ActionKind: "assistant_response", ResourceName: "llm",
		InputDigest: digest, Decision: "allow", ReasonCode: "assistant_delivery_admitted",
	}); err != nil {
		return "", "", fmt.Errorf("assistant delivery audit failed: %w", err)
	}
	return transformed, reasoning, nil
}

func (c *Core) prepareToolArgs(toolName, encoded string) (json.RawMessage, bool) {
	var rawArgs map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &rawArgs); err != nil || rawArgs == nil {
		return json.RawMessage(encoded), false
	}
	c.stateMu.RLock()
	catalog := c.catalog
	c.stateMu.RUnlock()
	tool, found := catalog.Find(toolName)
	stripInternalArgs(tool.Parameters, rawArgs)
	if toolName == "use_hand" {
		var name string
		var nested map[string]json.RawMessage
		if json.Unmarshal(rawArgs["tool"], &name) == nil && json.Unmarshal(rawArgs["args"], &nested) == nil && nested != nil {
			if remote, ok := catalog.Find(name); ok {
				stripInternalArgs(remote.Parameters, nested)
				rawArgs["args"], _ = json.Marshal(nested)
			}
		}
	}
	confirm := string(rawArgs["confirm"])
	forceApproval := confirm == "true"
	if (confirm == "true" || confirm == "false") && (!found || !tool.OwnsConfirm) {
		delete(rawArgs, "confirm")
	} else {
		forceApproval = false
	}
	cleanArgs, _ := json.Marshal(rawArgs)
	return cleanArgs, forceApproval
}

func stripInternalArgs(schema *executor.ObjectSchema, args map[string]json.RawMessage) {
	if schema == nil {
		return
	}
	for _, property := range schema.Properties {
		if property.Internal {
			delete(args, property.Name)
		} else if property.Items != nil {
			var items []json.RawMessage
			if json.Unmarshal(args[property.Name], &items) != nil || items == nil {
				continue
			}
			for i, item := range items {
				var nested map[string]json.RawMessage
				if json.Unmarshal(item, &nested) == nil && nested != nil {
					stripInternalArgs(property.Items, nested)
					items[i], _ = json.Marshal(nested)
				}
			}
			args[property.Name], _ = json.Marshal(items)
		}
	}
}
