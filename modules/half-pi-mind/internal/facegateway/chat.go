package facegateway

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/agentcore"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func (g *Gateway) handleChat(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceChat](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeChat) || !g.requireConversation(state, meta) {
		return
	}
	if len(request.ArtifactIDs) > 0 && !g.requireFeature(state, meta, protocol.FaceFeatureArtifacts) {
		return
	}
	if len(request.SkillReferences) > 0 {
		if !g.requireFeature(state, meta, protocol.FaceFeatureSkillReferences) ||
			!g.requireScope(state, identity, meta, protocol.FaceScopeSkillsUse) {
			return
		}
	}
	if len(request.PathReferences) > 0 {
		if !g.requireFeature(state, meta, protocol.FaceFeaturePathCompletion) ||
			!g.requireScope(state, identity, meta, protocol.FaceScopePathsComplete) ||
			!g.requireScope(state, identity, meta, protocol.FaceScopeHandsRead) {
			return
		}
	}
	if request.Delegation != nil {
		if !g.requireFeature(state, meta, protocol.FaceFeatureDelegations) ||
			!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) ||
			!g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) {
			return
		}
		slices.Sort(request.Delegation.TaskIDs)
	}
	digest, err := faceCommandDigest(protocol.FaceOperationChat, request)
	if err != nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "Chat request registration failed", true)
		return
	}
	waiter := chatWaiter{connection: state, acknowledge: func(accepted protocol.FaceAccepted) bool {
		if !g.connectionHasFeature(state, protocol.FaceFeatureChatCorrelation) {
			accepted.ChatID = ""
		}
		return g.sendPayload(state, protocol.TypeFaceAccepted, accepted)
	}}
	if replay, ok := g.chats.replayChat(identity, request, digest, waiter); ok {
		g.sendRequestAdmission(state, meta, replay)
		return
	}
	attachments, err := g.conversations.ResolveArtifacts(state.ctx, request.ConversationID, identity.ID, request.ArtifactIDs)
	if err != nil {
		if replay, ok := g.chats.replayChat(identity, request, digest, waiter); ok {
			g.sendRequestAdmission(state, meta, replay)
			return
		}
		if errors.Is(err, artifact.ErrNotFound) || errors.Is(err, artifact.ErrGone) {
			g.sendError(state, meta, protocol.FaceErrorArtifactNotFound, "chat attachment was not found", false)
		} else {
			g.sendError(state, meta, protocol.FaceErrorInternal, "chat attachment lookup failed", true)
		}
		return
	}
	var grant *delegation.Grant
	if request.Delegation != nil {
		grant = g.resolveChatDelegation(state, identity, meta, request.Delegation)
		if grant == nil {
			return
		}
	}
	actor, err := g.conversations.Get(request.ConversationID)
	if err != nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "conversation runtime is unavailable", true)
		return
	}
	activated, err := g.conversations.ResolveSkillReferences(request.SkillReferences)
	if err != nil {
		if replay, ok := g.chats.replayChat(identity, request, digest, waiter); ok {
			g.sendRequestAdmission(state, meta, replay)
			return
		}
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, err.Error(), false)
		return
	}
	paths := make([]agentcore.BoundPath, 0, len(request.PathReferences))
	for _, reference := range request.PathReferences {
		paths = append(paths, agentcore.BoundPath{Token: reference.Token, HandID: reference.HandID, Path: reference.Path})
	}
	admission := g.chats.beginChat(identity, request, digest, waiter, actor,
		g.connectionHasFeature(state, protocol.FaceFeatureContextCompaction))
	if g.sendRequestAdmission(state, meta, admission) {
		return
	}
	admission.record.detailMode = g.connectionDetailMode(state)
	admission.record.resultBlocks = g.connectionHasFeature(state, protocol.FaceFeatureToolResultBlocks)
	admission.record.skills = append([]agentcore.ActivatedSkill(nil), activated...)
	admission.record.paths = append([]agentcore.BoundPath(nil), paths...)
	access := g.chatAccess(state, identity, request.ConversationID, admission.record.detailMode)
	chatID := admission.record.correlationID()
	g.publishChatEvent(request.ConversationID, chatID, protocol.FaceEventChatStarted,
		"Chat started", protocol.FaceEventLevelInfo, protocol.ChatStartedEventData{RequestID: chatID})
	go g.runChat(admission.record, actor, request.Content, access, grant, attachments)
}

func (g *Gateway) runChat(record *requestRecord, actor *conversation.Actor, content string, access requestctx.AccessLookup, grant *delegation.Grant, attachments []protocol.ArtifactRef) {
	chatID := record.correlationID()
	stream := newChatStreamWriter(g, record)
	ctx := requestctx.WithRequestID(record.ctx, chatID)
	ctx = requestctx.WithPrincipalID(ctx, record.key.identityID)
	ctx = requestctx.WithSource(ctx, "face")
	ctx = requestctx.WithAccess(ctx, access)
	ctx = requestctx.WithFaceChatCheckpoint(ctx, record.key.requestID)
	if grant != nil {
		ctx = delegation.WithGrant(ctx, g.delegations, *grant)
	}
	ctx = requestctx.WithToolDetailMode(ctx, string(record.detailMode))
	ctx = agentcore.WithExplicitReferences(ctx, record.skills, record.paths)
	ctx = agentcore.WithAttachedArtifacts(ctx, attachments)
	ctx = agentcore.WithChatReportWatermark(ctx, record.reportWatermark)
	transport := agentcore.ChatTransport{
		TextDelta:         stream.Write,
		ThinkingDelta:     stream.WriteThinking,
		ResponseCompleted: stream.Complete,
		DrainSteers: func() []agentcore.SteerMessage {
			return g.chats.drainSteers(record, false)
		},
		DrainFinalSteers: func() []agentcore.SteerMessage {
			return g.chats.drainSteers(record, true)
		},
		SteerApplied: func(applied agentcore.ChatSteerApplied) {
			g.chats.markSteerApplied(record, applied.SteerID)
			g.version.Add(1)
			g.publishChatEvent(record.conversationID, chatID, protocol.FaceEventChatSteered,
				"Chat steer applied", protocol.FaceEventLevelInfo, protocol.FaceChatSteered{
					ConversationID: record.conversationID, RequestID: chatID,
					SteerID: applied.SteerID, Content: applied.Content, MessageSeq: applied.MessageSeq, AppliedAt: applied.AppliedAt,
				})
		},
		UsageRecorded: func(usage agentcore.ChatUsage) {
			g.version.Add(1)
			g.publishChatEvent(record.conversationID, chatID, protocol.FaceEventChatUsage,
				"Chat model usage recorded", protocol.FaceEventLevelInfo, protocol.ChatUsageEventData{
					RequestID: chatID, Turn: projectChatUsage(usage.Turn, usage.ContextWindow),
					Cumulative: projectChatUsage(usage.Cumulative, 0), Turns: usage.Turns, ContextWindow: usage.ContextWindow,
				})
		},
		ToolCalled: func(call agentcore.ChatToolCall) {
			ordinal := record.toolOrdinal.Add(1)
			record.currentTool.Store(ordinal)
			record.toolProgressSeq.Store(0)
			record.toolProgressLen.Store(0)
			argsView := (*protocol.ToolArgsView)(nil)
			projectionVersion := ""
			view := coreexec.DisplayArgs{
				ProjectionVersion: coreexec.DisplayProjectionVersion, Fields: make(map[string]coreexec.DisplayField),
				Bytes: len(call.Args), Truncated: len(call.Args) > protocol.MaxFaceToolArgsBytes,
				Warnings: []string{"tool_arguments_unavailable"},
			}
			if tool, found := actor.Core().Catalog().Find(call.Tool); found {
				if projected, projectionErr := coreexec.ProjectDisplayArgs(tool, call.Args); projectionErr == nil {
					view = projected
				}
			}
			if record.detailMode == protocol.FaceDetailModeTransparent {
				argsView = protocolToolArgsView(view)
				projectionVersion = view.ProjectionVersion
			}
			_ = g.store.CreateToolDisplayProjection(store.ToolDisplayProjection{
				ConversationID: record.conversationID, RequestID: chatID, Ordinal: ordinal,
				Tool: call.Tool, DetailMode: record.detailMode, ArgsDigest: call.ArgsDigest, Args: argsView,
				ArgsBytes: view.Bytes, ArgsTruncated: view.Truncated,
				ProjectionVersion: projectionVersion, ScanWarnings: view.Warnings, CreatedAt: time.Now().UTC(),
			})
			g.publishChatEvent(record.conversationID, chatID, protocol.FaceEventChatToolCalled,
				"Chat called a tool", protocol.FaceEventLevelInfo, protocol.ChatToolCalledEventData{
					RequestID: chatID, Tool: call.Tool, ArgsDigest: call.ArgsDigest,
					Args: argsView, ProjectionVersion: projectionVersion, ScanWarnings: view.Warnings,
					ArgsBytes: view.Bytes, ArgsTruncated: view.Truncated,
				})
		},
		ToolProgress: func(progress agentcore.ChatToolProgress) {
			if record.detailMode != protocol.FaceDetailModeTransparent || progress.Data == "" {
				return
			}
			g.publishToolProgress(record, progress)
		},
		ToolCompleted: func(result agentcore.ChatToolResult) {
			blocks := result.Blocks
			hasArtifact := slices.ContainsFunc(blocks, func(block coreexec.ResultBlock) bool { return block.Kind == coreexec.ResultBlockArtifact })
			if !record.resultBlocks {
				blocks = nil
				for _, block := range result.Blocks {
					if block.Kind == coreexec.ResultBlockArtifact {
						blocks = append(blocks, block)
					}
				}
			}
			if hasArtifact {
				result.Stdout, result.Stderr = "", ""
			}
			view := projectChatToolOutput(result.Stdout, result.Stderr, blocks)
			projectionVersion := ""
			warnings := view.Warnings
			outputView := projectArtifactResult(protocolToolOutputView(view), record.detailMode == protocol.FaceDetailModeTransparent, true,
				func(protocol.ToolResultBlock) bool { return true })
			if outputView != nil {
				projectionVersion = coreexec.DisplayProjectionVersion
			}
			errorCategory := ""
			if !result.Success {
				errorCategory = "tool_error"
			}
			_ = g.store.CompleteToolDisplayProjection(record.conversationID, chatID, record.currentTool.Load(),
				outputView, result.Success, projectionVersion, warnings, view.OutputBytes, view.Digest, view.Truncated,
				errorCategory, time.Now().UTC())
			g.publish(domainEvent{
				conversationID: record.conversationID, requestID: chatID, typ: protocol.FaceEventChatToolCompleted,
				source: "chat", message: "Chat tool completed", artifactPrincipalID: record.key.identityID,
				data: protocol.ChatToolCompletedEventData{
					RequestID: chatID, Tool: result.Tool, Success: result.Success,
					Result: outputView, ProjectionVersion: projectionVersion, ScanWarnings: warnings,
					OutputBytes: view.OutputBytes, OutputDigest: view.Digest, Truncated: view.Truncated,
					ErrorCategory: errorCategory,
				},
			})
		},
	}
	reply, err := actor.ChatWithLease(ctx, content, transport, record.lease)
	if closeErr := stream.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	result := chatResult(record, reply, err)
	result, waiters, completed, commitErr := g.chats.completeChat(record, boundedChatResult(result), err, func(finalResult protocol.FaceResult) {
		g.publishChatStreamEnd(streamEndLocked(record, finalResult), record.thinkingChunks)
		finalResult.RequestID = chatID
		eventType, message, level, data := chatTerminalEvent(finalResult)
		g.publishChatEvent(record.conversationID, chatID, eventType, message, level, data)
	})
	if !completed {
		return
	}
	if commitErr != nil {
		g.publishChatReconciliation(record.conversationID)
	}
	for waiter := range waiters {
		if !g.canDeliverChatResult(waiter, record.key.identityID) {
			continue
		}
		if commitErr != nil {
			meta := protocol.FaceCommandMeta{RequestID: record.key.requestID, ConversationID: record.conversationID}
			g.sendError(waiter, meta, protocol.FaceErrorRequestInProgress, "Chat outcome could not be confirmed", false)
			continue
		}
		g.sendProtocolResult(waiter, result)
	}
}

func (g *Gateway) canDeliverChatResult(state *connection, principalID string) bool {
	if state.peer.PrincipalID != principalID {
		return false
	}
	identity, err := g.store.FaceIdentityByLabel(state.peer.ID)
	return err == nil && identity != nil && identity.ID == principalID && hasScope(*identity, protocol.FaceScopeChat)
}

func chatResult(record *requestRecord, reply string, err error) protocol.FaceResult {
	requestID := record.key.requestID
	result := protocol.FaceResult{
		RequestID: requestID, ConversationID: record.conversationID,
		Status: protocol.FaceResultSucceeded, Content: reply,
	}
	if err == nil {
		return result
	}
	if errors.Is(err, agentcore.ErrAbortedHistoryWrite) {
		result.Status, result.ErrorCode, result.Error = protocol.FaceResultFailed, protocol.FaceErrorInternal, "Chat interruption could not be saved"
		result.Content = ""
		return result
	}
	if errors.Is(err, context.Canceled) {
		result.Status, result.ErrorCode, result.Error = protocol.FaceResultCancelled, protocol.FaceErrorCancelled, "Chat was cancelled"
		result.Content = ""
		return result
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, llm.ErrStreamIdleTimeout) {
		result.Status, result.ErrorCode, result.Error = protocol.FaceResultTimedOut, protocol.FaceErrorTimeout, "Chat timed out"
		result.Content = ""
		return result
	}
	var missingKey *modelregistry.MissingAPIKeyError
	if errors.As(err, &missingKey) {
		result.Status, result.ErrorCode, result.Error = protocol.FaceResultFailed, protocol.FaceErrorInvalidRequest, missingKey.Error()
		result.Content = ""
		return result
	}
	if code, message, ok := compactFaceError(err); ok {
		if record.compactErrors {
			result.Status, result.ErrorCode, result.Error = compactResultStatus(code), code, message
		} else {
			result.Status, result.ErrorCode, result.Error = protocol.FaceResultFailed, protocol.FaceErrorInternal,
				"Chat could not continue within the model context budget"
		}
		result.Content = ""
		return result
	}
	result.Status, result.ErrorCode, result.Error = protocol.FaceResultFailed, protocol.FaceErrorInternal, "Chat failed"
	result.Content = ""
	return result
}

func chatTerminalEvent(result protocol.FaceResult) (protocol.FaceEventType, string, protocol.FaceEventLevel, any) {
	switch result.Status {
	case protocol.FaceResultSucceeded:
		return protocol.FaceEventChatCompleted, "Chat completed", protocol.FaceEventLevelInfo,
			protocol.ChatCompletedEventData{RequestID: result.RequestID}
	case protocol.FaceResultCancelled:
		return protocol.FaceEventChatCancelled, "Chat cancelled", protocol.FaceEventLevelWarn,
			protocol.ChatCancelledEventData{RequestID: result.RequestID, Reason: "cancelled by Face"}
	case protocol.FaceResultTimedOut:
		return protocol.FaceEventChatFailed, "Chat timed out", protocol.FaceEventLevelError,
			protocol.ChatFailedEventData{RequestID: result.RequestID, Code: protocol.FaceErrorTimeout}
	default:
		return protocol.FaceEventChatFailed, "Chat failed", protocol.FaceEventLevelError,
			protocol.ChatFailedEventData{RequestID: result.RequestID, Code: protocol.FaceErrorInternal}
	}
}

func (g *Gateway) handleChatSteer(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceChatSteer](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureChatSteer) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeChat) || !g.requireConversation(state, meta) {
		return
	}
	result, code, message := g.chats.enqueueSteer(request.ConversationID, request.TargetRequestID,
		request.SteerID, request.Content, g.legacyChatPrincipalID(state, identity))
	if code != "" {
		g.sendError(state, meta, code, message, code == protocol.FaceErrorBusy)
		return
	}
	if g.sendAccepted(state, meta, protocol.FaceOperationChatSteer, 0) {
		g.sendResult(state, meta, protocol.FaceOperationChatSteer, result)
	}
}

func (g *Gateway) handleChatCancel(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceChatCancel](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeChat) || !g.requireConversation(state, meta) {
		return
	}
	digest, err := faceCommandDigest(protocol.FaceOperationChatCancel, request)
	if err != nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "Chat cancellation registration failed", true)
		return
	}
	admission := g.chats.beginCancel(identity, request, digest, state, g.legacyChatPrincipalID(state, identity))
	if g.sendRequestAdmission(state, meta, admission.requestAdmission) {
		return
	}
	if !g.sendPayload(state, protocol.TypeFaceAccepted, admission.record.accepted) {
		g.chats.abortCancel(admission.record, admission.target)
		return
	}
	content := "Chat already completed"
	if !admission.alreadyTerminal {
		g.chats.cancelTarget(admission.target)
		content = "Chat cancellation requested"
	}
	result := protocol.FaceResult{
		RequestID: request.RequestID, ConversationID: request.ConversationID,
		Status: protocol.FaceResultSucceeded, Content: content,
	}
	origin, completed := g.chats.complete(admission.record, result)
	if completed && origin != nil {
		g.sendProtocolResult(origin, result)
	}
}

func (g *Gateway) legacyChatPrincipalID(state *connection, identity protocol.FaceIdentity) string {
	if g.connectionHasFeature(state, protocol.FaceFeatureChatCorrelation) {
		return ""
	}
	return identity.ID
}

func (g *Gateway) sendRequestAdmission(state *connection, meta protocol.FaceCommandMeta, admission requestAdmission) bool {
	if admission.handled {
		return true
	}
	if admission.code != "" {
		g.sendError(state, meta, admission.code, admission.message, admission.retryable)
		return true
	}
	if admission.result != nil {
		g.sendProtocolResult(state, *admission.result)
		return true
	}
	if admission.accepted != nil {
		g.sendPayload(state, protocol.TypeFaceAccepted, *admission.accepted)
		return true
	}
	return false
}

func (g *Gateway) sendProtocolResult(state *connection, result protocol.FaceResult) bool {
	if result.ChatID != "" && !g.connectionHasFeature(state, protocol.FaceFeatureChatCorrelation) {
		result.ChatID = ""
	}
	return g.sendPayload(state, protocol.TypeFaceResult, result)
}

func (g *Gateway) publishChatEvent(conversationID, requestID string, typ protocol.FaceEventType, message string, level protocol.FaceEventLevel, data any) {
	g.publish(domainEvent{
		conversationID: conversationID, requestID: requestID, typ: typ,
		source: "chat", message: message, level: level, data: data,
	})
}

func protocolToolArgsView(view coreexec.DisplayArgs) *protocol.ToolArgsView {
	fields := make(map[string]protocol.ToolFieldView, len(view.Fields))
	for name, field := range view.Fields {
		fields[name] = protocol.ToolFieldView{
			State: protocol.ToolDisplayState(field.State), Value: field.Value, Preview: field.Preview,
			Bytes: field.Bytes, Truncated: field.Truncated,
		}
	}
	return &protocol.ToolArgsView{
		ProjectionVersion: view.ProjectionVersion, Fields: fields, Bytes: view.Bytes,
		Truncated: view.Truncated, Warnings: append([]string(nil), view.Warnings...),
	}
}

func protocolToolOutputView(view coreexec.DisplayOutput) *protocol.ToolOutputView {
	result := &protocol.ToolOutputView{
		Stdout: view.Stdout, Stderr: view.Stderr, StdoutBytes: view.StdoutBytes, StderrBytes: view.StderrBytes,
		OutputBytes: view.OutputBytes, Digest: view.Digest, Truncated: view.Truncated,
		Warnings: append([]string(nil), view.Warnings...),
	}
	for _, block := range view.Blocks {
		if block.Kind == coreexec.ResultBlockFileObservation || block.Kind == coreexec.ResultBlockArtifact && block.Truncated {
			continue
		}
		result.Blocks = append(result.Blocks, protocol.ToolResultBlock{
			Kind: protocol.ToolResultBlockKind(block.Kind), Title: block.Title, Content: block.Content,
			Bytes: block.Bytes, Truncated: block.Truncated, Warnings: append([]string(nil), block.Warnings...),
		})
	}
	return result
}

func projectChatToolOutput(stdout, stderr string, blocks []coreexec.ResultBlock) coreexec.DisplayOutput {
	blocks, _ = coreexec.StripInternalBlocks(blocks)
	safeStdout, safeStderr := security.RedactSensitiveText(stdout), security.RedactSensitiveText(stderr)
	changed := safeStdout.Found || safeStderr.Found
	var safeBlocks []coreexec.ResultBlock
	for _, block := range blocks {
		if block.Kind == coreexec.ResultBlockArtifact {
			safeBlocks = append(safeBlocks, block)
			continue
		}
		title, content := security.RedactSensitiveText(block.Title), security.RedactSensitiveText(block.Content)
		if title.Found || content.Found {
			changed = true
			// 文件列表是结构化 JSON，正文脱敏后省略整块以保留协议契约。
			if block.Kind == coreexec.ResultBlockFileList && content.Found {
				continue
			}
			block.Title = historyUTF8Prefix(title.Text, 1024)
			block.Content = historyUTF8Prefix(content.Text, coreexec.MaxResultBlockBytes)
			block.Truncated = block.Truncated || len(block.Content) < len(content.Text)
		}
		safeBlocks = append(safeBlocks, block)
	}
	if !changed {
		return coreexec.ProjectDisplayOutputWithBlocks(stdout, stderr, blocks)
	}
	// 在有界投影前脱敏，避免显示跨截断边界的凭据片段。
	view := coreexec.ProjectDisplayOutputWithBlocks(safeStdout.Text, safeStderr.Text, safeBlocks)
	original := coreexec.ProjectDisplayOutputWithBlocks(stdout, stderr, blocks)
	view.StdoutBytes, view.StderrBytes = original.StdoutBytes, original.StderrBytes
	view.OutputBytes, view.Digest = original.OutputBytes, original.Digest
	view.Warnings = append(view.Warnings, "sensitive_output_redacted")
	return view
}

func (g *Gateway) publishToolProgress(record *requestRecord, progress agentcore.ChatToolProgress) {
	remaining := progress.Data
	for remaining != "" {
		requested := min(len(remaining), protocol.MaxFaceChatDeltaBytes)
		allowed := reserveProgressBytes(&record.toolProgressLen, int64(requested), protocol.MaxFaceToolOutputBytes)
		if allowed == 0 {
			return
		}
		length := allowed
		for length > 0 && !utf8.ValidString(remaining[:length]) {
			length--
		}
		if length == 0 {
			return
		}
		if length < allowed {
			record.toolProgressLen.Add(int64(length - allowed))
		}
		chunk := remaining[:length]
		remaining = remaining[length:]
		seq := record.toolProgressSeq.Add(1)
		g.publishTransient(protocol.FaceTransientChatToolProgress, protocol.FaceScopeChat, record.conversationID,
			protocol.TypeFaceChatToolProgress, protocol.FaceChatToolProgress{
				ConversationID: record.conversationID, RequestID: record.correlationID(), Tool: progress.Tool,
				Seq: seq, Kind: progress.Kind, Data: chunk,
			})
	}
}

func reserveProgressBytes(used *atomic.Int64, requested int64, limit int) int {
	for {
		current := used.Load()
		if current >= int64(limit) {
			return 0
		}
		allowed := min(requested, int64(limit)-current)
		if used.CompareAndSwap(current, current+allowed) {
			return int(allowed)
		}
	}
}

func projectChatUsage(usage llm.Usage, contextWindow int) protocol.FaceUsage {
	return protocol.FaceUsage{
		InputTokens: usage.InputTokens, CacheReadTokens: usage.CacheReadTokens, CacheWriteTokens: usage.CacheWriteTokens,
		OutputTokens: usage.OutputTokens, ContextWindow: contextWindow,
	}
}
