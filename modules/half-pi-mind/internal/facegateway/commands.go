package facegateway

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func (g *Gateway) handleCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	switch env.Type {
	case protocol.TypeFaceModelList, protocol.TypeFaceProviderUpsert, protocol.TypeFaceProviderDelete,
		protocol.TypeFaceProviderTest, protocol.TypeFaceProviderModels, protocol.TypeFaceModelUpsert, protocol.TypeFaceModelDelete,
		protocol.TypeFaceModelDefaultSet, protocol.TypeFaceConversationSettingsSet:
		g.handleModelCommand(state, identity, env)
	case protocol.TypeFaceProjectList, protocol.TypeFaceProjectUpsert, protocol.TypeFaceProjectDelete:
		g.handleProjectCommand(state, identity, env)
	case protocol.TypeFaceSettingsGet, protocol.TypeFaceSettingsSet:
		g.handleSettingsCommand(state, identity, env)
	case protocol.TypeFaceChat:
		g.handleChat(state, identity, env)
	case protocol.TypeFaceChatCancel:
		g.handleChatCancel(state, identity, env)
	case protocol.TypeFaceChatSteer:
		g.handleChatSteer(state, identity, env)
	case protocol.TypeFaceChatStreamGet:
		g.handleChatStreamGet(state, identity, env)
	case protocol.TypeFaceChatReceiptGet:
		g.handleChatReceiptGet(state, identity, env)
	case protocol.TypeFaceCapabilitiesGet:
		g.handleCapabilitiesGet(state, identity, env)
	case protocol.TypeFaceConversationList:
		g.handleConversationList(state, identity, env)
	case protocol.TypeFaceConversationCreate:
		g.handleConversationCreate(state, identity, env)
	case protocol.TypeFaceConversationSnapshot:
		g.handleConversationSnapshot(state, identity, env)
	case protocol.TypeFaceConversationRename:
		g.handleConversationRename(state, identity, env)
	case protocol.TypeFaceConversationMessages:
		g.handleConversationMessages(state, identity, env)
	case protocol.TypeFaceConversationToolHistory:
		g.handleConversationToolHistory(state, identity, env)
	case protocol.TypeFaceReportList:
		g.handleReportList(state, identity, env)
	case protocol.TypeFaceRuleAnalysisSet:
		g.handleRuleAnalysisSet(state, identity, env)
	case protocol.TypeFaceWorkCreate:
		g.handleWorkCreate(state, identity, env)
	case protocol.TypeFaceWorkGet:
		g.handleWorkGet(state, identity, env)
	case protocol.TypeFaceWorkTakeover:
		g.handleWorkControl(state, identity, env, work.ControlTakeover, protocol.FaceOperationWorkTakeover)
	case protocol.TypeFaceWorkResume:
		g.handleWorkControl(state, identity, env, work.ControlResume, protocol.FaceOperationWorkResume)
	case protocol.TypeFaceWorkCancel:
		g.handleWorkControl(state, identity, env, work.ControlCancel, protocol.FaceOperationWorkCancel)
	case protocol.TypeFaceWorkList:
		g.handleWorkList(state, identity, env)
	case protocol.TypeFaceDelegationList:
		g.handleDelegationList(state, identity, env)
	case protocol.TypeFaceDelegationGet:
		g.handleDelegationGet(state, identity, env)
	case protocol.TypeFaceDelegationCancel:
		g.handleDelegationCancel(state, identity, env)
	case protocol.TypeFaceToolOutputRead:
		g.handleToolOutputRead(state, identity, env)
	case protocol.TypeFaceToolOutputList:
		g.handleToolOutputList(state, identity, env)
	case protocol.TypeFaceArtifactList, protocol.TypeFaceArtifactGet, protocol.TypeFaceArtifactDelete:
		g.handleArtifactCommand(state, identity, env)
	case protocol.TypeFaceConversationCompact:
		g.handleConversationCompact(state, identity, env)
	case protocol.TypeFaceCompactStatus:
		g.handleCompactStatus(state, identity, env)
	case protocol.TypeFaceSubscribe:
		g.handleSubscribe(state, identity, env)
	case protocol.TypeFaceApprovalResolve:
		g.handleApprovalResolve(state, identity, env)
	case protocol.TypeFaceHandList:
		g.handleHandList(state, identity, env)
	case protocol.TypeFaceHandGet:
		g.handleHandGet(state, identity, env)
	case protocol.TypeFaceHandSelect:
		g.handleHandSelect(state, identity, env)
	case protocol.TypeFaceHandCredentialList, protocol.TypeFaceHandAdd, protocol.TypeFaceHandRemove:
		g.handleHandManageCommand(state, identity, env)
	case protocol.TypeFaceSecretList, protocol.TypeFaceSecretUpsert, protocol.TypeFaceSecretVerify, protocol.TypeFaceSecretDelete:
		g.handleSecretCommand(state, identity, env)
	case protocol.TypeFacePathComplete:
		g.handlePathComplete(state, identity, env)
	case protocol.TypeFaceSkillList:
		g.handleSkillList(state, identity, env)
	case protocol.TypeFaceRunGet:
		g.handleRunGet(state, identity, env)
	case protocol.TypeFaceRunCancel:
		g.handleRunCancel(state, identity, env)
	case protocol.TypeFaceTaskList:
		g.handleTaskList(state, identity, env)
	case protocol.TypeFaceTaskGet:
		g.handleTaskGet(state, identity, env)
	case protocol.TypeFaceTaskLog:
		g.handleTaskLog(state, identity, env)
	case protocol.TypeFaceTaskCancel:
		g.handleTaskCancel(state, identity, env)
	case protocol.TypeFaceTaskResult:
		g.handleTaskResult(state, identity, env)
	default:
		meta := decodeMeta(env.Payload)
		if scope := commandScope(env.Type); scope != "" && !g.requireScope(state, identity, meta, scope) {
			return
		}
		g.sendError(state, meta, protocol.FaceErrorInternal, "Face operation is not implemented", false)
	}
}

func (g *Gateway) handleCapabilitiesGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceCapabilitiesGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	if !g.sendAccepted(state, meta, protocol.FaceOperationCapabilitiesGet, 0) {
		return
	}
	state.mu.Lock()
	nextFeatures := make(map[protocol.FaceFeature]struct{}, len(state.features)+len(request.AcceptFeatures))
	maps.Copy(nextFeatures, state.features)
	for _, feature := range request.AcceptFeatures {
		switch protocol.FaceFeature(feature) {
		case protocol.FaceFeatureProjects, protocol.FaceFeatureSettings, protocol.FaceFeatureChatUsage, protocol.FaceFeatureChatSteer, protocol.FaceFeatureModels, protocol.FaceFeatureChatThinking, protocol.FaceFeatureHistoryPaging, protocol.FaceFeatureChatReceipts, protocol.FaceFeatureChatCorrelation,
			protocol.FaceFeatureContextCompaction, protocol.FaceFeatureToolVisibility,
			protocol.FaceFeatureHandSelection, protocol.FaceFeaturePathCompletion,
			protocol.FaceFeatureSkillReferences, protocol.FaceFeatureToolResultBlocks, protocol.FaceFeatureTaskResults, protocol.FaceFeatureReports,
			protocol.FaceFeatureToolOutput, protocol.FaceFeatureDelegations,
			protocol.FaceFeatureChatAbortRetention, protocol.FaceFeatureHandSandbox:
			nextFeatures[protocol.FaceFeature(feature)] = struct{}{}
		}
	}
	if _, ok := nextFeatures[protocol.FaceFeatureDelegations]; ok &&
		slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureDelegationApprovals)) {
		nextFeatures[protocol.FaceFeatureDelegationApprovals] = struct{}{}
	}
	if _, ok := nextFeatures[protocol.FaceFeatureDelegationApprovals]; ok &&
		slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureDelegationApprovalState)) {
		nextFeatures[protocol.FaceFeatureDelegationApprovalState] = struct{}{}
	}
	_, hasReports := nextFeatures[protocol.FaceFeatureReports]
	var maxArtifactBytes int64
	if g.artifacts != nil && slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureArtifacts)) {
		nextFeatures[protocol.FaceFeatureArtifacts] = struct{}{}
	}
	if g.managementService() != nil && slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureHandsManage)) {
		nextFeatures[protocol.FaceFeatureHandsManage] = struct{}{}
	}
	if g.managementService() != nil && slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureSecrets)) {
		nextFeatures[protocol.FaceFeatureSecrets] = struct{}{}
	}
	if _, ok := nextFeatures[protocol.FaceFeatureArtifacts]; ok {
		maxArtifactBytes = g.artifacts.MaxFileBytes()
	}
	if hasReports && slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureWork)) {
		nextFeatures[protocol.FaceFeatureWork] = struct{}{}
	}
	if _, hasWork := nextFeatures[protocol.FaceFeatureWork]; hasWork &&
		slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureWorkControl)) {
		nextFeatures[protocol.FaceFeatureWorkControl] = struct{}{}
	}
	if _, hasWorkControl := nextFeatures[protocol.FaceFeatureWorkControl]; hasWorkControl &&
		slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureWorkCancel)) {
		nextFeatures[protocol.FaceFeatureWorkCancel] = struct{}{}
	}
	if hasReports && slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureRuleReports)) {
		nextFeatures[protocol.FaceFeatureRuleReports] = struct{}{}
	}
	_, hasRuleReports := nextFeatures[protocol.FaceFeatureRuleReports]
	_, hasDelegations := nextFeatures[protocol.FaceFeatureDelegations]
	if hasRuleReports && hasDelegations && slices.Contains(request.AcceptFeatures, string(protocol.FaceFeatureRuleAnalysis)) {
		nextFeatures[protocol.FaceFeatureRuleAnalysis] = struct{}{}
	}
	features := []protocol.FaceFeature{
		protocol.FaceFeatureChatStream,
		protocol.FaceFeatureChatStreamResume,
		protocol.FaceFeatureRunProgress,
		protocol.FaceFeatureMessagePaging,
	}
	if _, ok := nextFeatures[protocol.FaceFeatureHistoryPaging]; ok {
		features = append(features, protocol.FaceFeatureHistoryPaging)
	}
	if _, ok := nextFeatures[protocol.FaceFeatureContextCompaction]; ok {
		features = append(features, protocol.FaceFeatureContextCompaction)
	}
	if _, ok := nextFeatures[protocol.FaceFeatureToolVisibility]; ok {
		features = append(features, protocol.FaceFeatureToolVisibility)
	}
	for _, feature := range []protocol.FaceFeature{
		protocol.FaceFeatureModels, protocol.FaceFeatureChatThinking, protocol.FaceFeatureChatUsage, protocol.FaceFeatureChatSteer, protocol.FaceFeatureProjects, protocol.FaceFeatureSettings,
		protocol.FaceFeatureChatReceipts, protocol.FaceFeatureChatCorrelation, protocol.FaceFeatureHandSelection, protocol.FaceFeaturePathCompletion, protocol.FaceFeatureSkillReferences,
		protocol.FaceFeatureToolResultBlocks, protocol.FaceFeatureTaskResults, protocol.FaceFeatureReports,
		protocol.FaceFeatureToolOutput, protocol.FaceFeatureDelegations, protocol.FaceFeatureDelegationApprovals,
		protocol.FaceFeatureDelegationApprovalState, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis, protocol.FaceFeatureWork,
		protocol.FaceFeatureWorkControl, protocol.FaceFeatureWorkCancel, protocol.FaceFeatureArtifacts, protocol.FaceFeatureHandsManage, protocol.FaceFeatureSecrets,
		protocol.FaceFeatureChatAbortRetention, protocol.FaceFeatureHandSandbox,
	} {
		if _, ok := nextFeatures[feature]; ok {
			features = append(features, feature)
		}
	}
	if _, ok := nextFeatures[protocol.FaceFeatureRuleAnalysis]; !ok && len(identity.Scopes) > 1 && hasScope(identity, protocol.FaceScopeRulesManage) {
		identity.Scopes = slices.DeleteFunc(slices.Clone(identity.Scopes), func(scope protocol.FaceScope) bool {
			return scope == protocol.FaceScopeRulesManage
		})
	}
	_, hasModels := nextFeatures[protocol.FaceFeatureModels]
	_, hasSettings := nextFeatures[protocol.FaceFeatureSettings]
	if !hasModels && !hasSettings && len(identity.Scopes) > 1 && hasScope(identity, protocol.FaceScopeModelsManage) {
		identity.Scopes = slices.DeleteFunc(slices.Clone(identity.Scopes), func(scope protocol.FaceScope) bool {
			return scope == protocol.FaceScopeModelsManage
		})
	}
	if _, ok := nextFeatures[protocol.FaceFeatureHandsManage]; !ok && len(identity.Scopes) > 1 && hasScope(identity, protocol.FaceScopeHandsManage) {
		identity.Scopes = slices.DeleteFunc(slices.Clone(identity.Scopes), func(scope protocol.FaceScope) bool {
			return scope == protocol.FaceScopeHandsManage
		})
	}
	if _, ok := nextFeatures[protocol.FaceFeatureSecrets]; !ok && len(identity.Scopes) > 1 && hasScope(identity, protocol.FaceScopeSecretsManage) {
		identity.Scopes = slices.DeleteFunc(slices.Clone(identity.Scopes), func(scope protocol.FaceScope) bool {
			return scope == protocol.FaceScopeSecretsManage
		})
	}
	streamBytes, streamChunks := protocol.MaxFaceChatStreamBytes, protocol.MaxFaceChatStreamChunks
	if _, thinking := nextFeatures[protocol.FaceFeatureChatThinking]; thinking {
		streamBytes += protocol.MaxFaceThinkingStreamBytes
		streamChunks = protocol.MaxFaceThinkingStreamChunks
	}
	result, err := resultEnvelope(meta, protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesResult{
		Revision: protocol.FaceProtocolRevision,
		Identity: identity,
		Features: features,
		Limits: protocol.FaceProtocolLimits{
			MaxChatContentBytes: protocol.MaxFaceChatContentBytes,
			MaxChatDeltaBytes:   protocol.MaxFaceChatDeltaBytes,
			MaxChatStreamBytes:  streamBytes,
			MaxChatStreamChunks: streamChunks,
			MaxMessageListLimit: protocol.MaxFaceMessageListLimit,
			MaxToolArgsBytes:    protocol.MaxFaceToolArgsBytes,
			MaxToolOutputBytes:  protocol.MaxFaceToolOutputBytes,
			MaxArtifactBytes:    maxArtifactBytes,
		},
	})
	// 发布者与协商共用连接锁，因此新能力的事件只能排在协商结果之后。
	if err == nil && g.enqueueLocked(state, *result) {
		state.features = nextFeatures
	}
	state.mu.Unlock()
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "Face result projection failed")
	}
}

func (g *Gateway) handleChatStreamGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceChatStreamGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) || !g.requireConversation(state, meta) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationChatStreamGet, 0) {
		return
	}
	result, ok := g.chats.streamSnapshot(request.ConversationID, request.TargetRequestID, g.legacyChatPrincipalID(state, identity), g.connectionHasFeature(state, protocol.FaceFeatureChatThinking))
	if !ok {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInvalidRequest, "Chat stream is unavailable")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationChatStreamGet, result)
}

func (g *Gateway) handleConversationList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceConversationList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationConversationList, 0) {
		return
	}
	sessions, err := g.store.ListSessions(g.conversations.GroupID())
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation list failed")
		return
	}
	result := protocol.ConversationListResult{Conversations: make([]protocol.ConversationSummary, 0, len(sessions))}
	projects := g.connectionHasFeature(state, protocol.FaceFeatureProjects)
	for _, session := range sessions {
		summary, err := g.conversationSummary(session, projects)
		if err != nil {
			g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation list failed")
			return
		}
		result.Conversations = append(result.Conversations, summary)
	}
	g.sendResult(state, meta, protocol.FaceOperationConversationList, result)
}

func (g *Gateway) handleConversationCreate(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceConversationCreate](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsWrite) {
		return
	}
	if request.ProjectID != "" {
		if !g.requireFeature(state, meta, protocol.FaceFeatureProjects) {
			return
		}
		project, err := g.store.GetProject(state.ctx, request.ProjectID)
		if err != nil {
			g.sendError(state, meta, protocol.FaceErrorInternal, "project lookup failed", false)
			return
		}
		if project == nil {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "project not found", false)
			return
		}
	}
	if request.ActiveHandID != "" {
		if !g.requireScope(state, identity, meta, protocol.FaceScopeHandsRead) ||
			!g.requireFeature(state, meta, protocol.FaceFeatureHandSelection) {
			return
		}
		if peer := g.hub.PeerByType(hub.PeerHand, request.ActiveHandID); peer == nil {
			g.sendError(state, meta, protocol.FaceErrorHandOffline, "Hand is not online", false)
			return
		}
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationConversationCreate, 0) {
		return
	}
	actor, err := g.conversations.CreateWithOptions(conversation.CreateOptions{
		Name: strings.TrimSpace(request.Name), ActiveHand: request.ActiveHandID, ProjectID: request.ProjectID,
	})
	if errors.Is(err, store.ErrProjectValidation) {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInvalidRequest, "project not found")
		return
	}
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation creation failed")
		return
	}
	session, err := g.store.GetSession(actor.Core().SessionID())
	if err != nil || session == nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation creation failed")
		return
	}
	summary, err := g.conversationSummary(*session, g.connectionHasFeature(state, protocol.FaceFeatureProjects))
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation creation failed")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationConversationCreate, protocol.ConversationCreateResult{Conversation: summary})
}

func (g *Gateway) handleConversationRename(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceConversationRename](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsWrite) || !g.requireConversation(state, meta) {
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "conversation name is required", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationConversationRename, 0) {
		return
	}
	if err := g.conversations.Rename(request.ConversationID, name); err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation rename failed")
		return
	}
	session, err := g.store.GetSession(request.ConversationID)
	if err != nil || session == nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation rename failed")
		return
	}
	summary, err := g.conversationSummary(*session, g.connectionHasFeature(state, protocol.FaceFeatureProjects))
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation rename failed")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationConversationRename, protocol.ConversationRenameResult{Conversation: summary})
}

func (g *Gateway) handleConversationSnapshot(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceConversationSnapshot](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) || !g.requireConversation(state, meta) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationConversationSnapshot, g.version.Load()) {
		return
	}
	snapshot, err := g.snapshotForRequest(identity, request.ConversationID, request.RequestID, g.historyView(state, identity))
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	payload := protocol.FaceSnapshot{RequestID: request.RequestID, Snapshot: snapshot}
	if err := g.sendHistoryPayload(state, protocol.TypeFaceSnapshot, payload); err != nil {
		g.failHistory(state, meta, err)
	}
}

func (g *Gateway) handleConversationMessages(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceConversationMessages](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) || !g.requireConversation(state, meta) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationConversationMessages, 0) {
		return
	}
	limit := request.Limit
	if limit == 0 {
		limit = protocol.DefaultFaceMessageListLimit
	}
	result := protocol.ConversationMessagesResult{Messages: []protocol.FaceMessage{}}
	wrapper, err := historyResult(meta, result)
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	size, err := historyJSONSize(wrapper)
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	result.Messages, result.HasMore, err = g.historyMessagePage(request.ConversationID, request.BeforeSeq, limit, faceHistoryBudget-size-messagePaginationBytes, g.historyView(state, identity))
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	if result.HasMore {
		result.NextBeforeSeq = result.Messages[0].Seq
	}
	if err := g.sendHistoryResult(state, meta, protocol.FaceOperationConversationMessages, result); err != nil {
		g.failHistory(state, meta, err)
	}
}

func (g *Gateway) handleConversationToolHistory(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceConversationToolHistory](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) || !g.requireConversation(state, meta) ||
		!g.requireFeature(state, meta, protocol.FaceFeatureHistoryPaging) {
		return
	}
	var before *store.ToolDisplayAnchor
	if request.Cursor != "" {
		var ok bool
		before, ok = g.decodeToolHistoryCursor(request.Cursor, request.ConversationID)
		if !ok {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "invalid tool history cursor", false)
			return
		}
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationConversationToolHistory, 0) {
		return
	}
	limit := request.Limit
	if limit == 0 {
		limit = protocol.DefaultFaceToolHistoryLimit
	}
	result := protocol.ConversationToolHistoryResult{ToolHistory: []protocol.ToolHistoryProjection{}}
	wrapper, err := historyResult(meta, result)
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	size, err := historyJSONSize(wrapper)
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	result.ToolHistory, result.NextCursor, err = g.historyToolPage(request.ConversationID, before, limit, faceHistoryBudget-size, g.historyView(state, identity))
	if err != nil {
		g.failHistory(state, meta, err)
		return
	}
	if err := g.sendHistoryResult(state, meta, protocol.FaceOperationConversationToolHistory, result); err != nil {
		g.failHistory(state, meta, err)
	}
}

func (g *Gateway) handleSubscribe(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceSubscribe](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	filter, code, message := g.validateSubscription(state, identity, request)
	if code != "" {
		g.sendError(state, meta, code, message, false)
		return
	}
	state.mu.Lock()
	state.identity = identity
	state.filter = filter
	state.subscribed = true
	accepted, err := protocol.NewEnvelope("", protocol.TypeFaceAccepted, protocol.FaceAccepted{
		RequestID: request.RequestID, Operation: protocol.FaceOperationSubscribe, SnapshotVersion: g.version.Load(),
	})
	if err == nil {
		g.enqueueLocked(state, *accepted)
	}
	state.mu.Unlock()
}

func (g *Gateway) handleHandList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceHandList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeHandsRead) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationHandList, 0) {
		return
	}
	peers := g.hub.PeersByType(hub.PeerHand)
	sort.Slice(peers, func(i, j int) bool { return peers[i].ID < peers[j].ID })
	result := protocol.HandListResult{Hands: make([]protocol.HandSummary, 0, len(peers))}
	showSandbox := g.connectionHasFeature(state, protocol.FaceFeatureHandSandbox)
	for _, peer := range peers {
		result.Hands = append(result.Hands, projectStaticHand(peer, showSandbox))
	}
	g.sendResult(state, meta, protocol.FaceOperationHandList, result)
}

func (g *Gateway) handleHandGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceHandGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeHandsRead) {
		return
	}
	peer := g.hub.PeerByType(hub.PeerHand, request.HandID)
	if peer == nil {
		g.sendError(state, meta, protocol.FaceErrorHandNotFound, "Hand is not online", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationHandGet, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, handQueryTimeout)
	info, err := g.authority.GetHandInfo(ctx, request.HandID)
	cancel()
	if err != nil {
		g.sendCommandFailure(state, meta, err, protocol.FaceErrorHandOffline, "Hand information is unavailable")
		return
	}
	hand := projectStaticHand(peer, g.connectionHasFeature(state, protocol.FaceFeatureHandSandbox))
	hand.Hostname, hand.OS, hand.Tools = info.Host, info.OS, info.Tools
	if hand.Tools == nil {
		hand.Tools = []protocol.ToolInfo{}
	}
	g.sendResult(state, meta, protocol.FaceOperationHandGet, protocol.HandGetResult{Hand: hand})
}

func (g *Gateway) handleRunGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceRunGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeRunsRead) || !g.requireConversation(state, meta) {
		return
	}
	run, found, err := g.lookupRun(request.RunID)
	if err != nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "run lookup failed", true)
		return
	}
	if !found || run.conversationID != request.ConversationID {
		g.sendError(state, meta, protocol.FaceErrorRunNotFound, "run was not found", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationRunGet, 0) {
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationRunGet, protocol.RunGetResult{Run: run.summary})
}

func (g *Gateway) handleTaskList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceTaskList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) || !g.requireConversation(state, meta) {
		return
	}
	result, err := g.listTasks(request)
	if err != nil {
		if errors.Is(err, errInvalidTaskCursor) {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "invalid task cursor", false)
			return
		}
		if !g.sendAccepted(state, meta, protocol.FaceOperationTaskList, 0) {
			return
		}
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "task list failed")
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationTaskList, 0) {
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationTaskList, result)
}

func (g *Gateway) handleTaskGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceTaskGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) || !g.requireConversation(state, meta) {
		return
	}
	if !g.requireTask(state, meta, request.TaskID) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationTaskGet, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	task, err := g.tasks.Get(ctx, request.ConversationID, request.TaskID)
	cancel()
	if err != nil {
		g.sendCommandFailure(state, meta, err, protocol.FaceErrorTaskStale, "task status is unavailable")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationTaskGet, protocol.TaskGetResult{Task: projectTask(task)})
}

func (g *Gateway) handleTaskLog(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceTaskLog](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) || !g.requireConversation(state, meta) {
		return
	}
	if !g.requireTask(state, meta, request.TaskID) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationTaskLog, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	log, err := g.tasks.ReadLog(ctx, request.ConversationID, request.TaskID, request.Offset, request.Limit)
	cancel()
	if err != nil {
		code := protocol.FaceErrorLogUnavailable
		if errors.Is(err, remoteexec.ErrHandOffline) {
			code = protocol.FaceErrorHandOffline
		}
		g.sendCommandFailure(state, meta, err, code, "task log is unavailable")
		return
	}
	task, taskErr := g.store.GetRemoteTask(request.TaskID)
	if taskErr != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "task detail mode is unavailable")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationTaskLog,
		projectTaskLog(log, task.DetailMode, g.connectionDetailMode(state)))
}

func projectTaskLog(log protocol.TaskLogResp, admissionMode, connectionMode protocol.FaceDetailMode) protocol.TaskLogResult {
	data := log.Data
	if data == nil {
		data = []byte{}
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	dataBytes := len(data)
	if admissionMode != protocol.FaceDetailModeTransparent || connectionMode != protocol.FaceDetailModeTransparent {
		data = []byte{}
	}
	return protocol.TaskLogResult{
		TaskID: log.TaskID, Offset: log.Offset, NextOffset: log.NextOffset,
		Data: data, DataBytes: dataBytes, Digest: digest, EOF: log.EOF, Truncated: log.Truncated,
	}
}

func (g *Gateway) requireScope(state *connection, identity protocol.FaceIdentity, meta protocol.FaceCommandMeta, scope protocol.FaceScope) bool {
	if hasScope(identity, scope) {
		return true
	}
	g.sendError(state, meta, protocol.FaceErrorForbidden, "Face scope is required", false)
	return false
}

func (g *Gateway) requireConversation(state *connection, meta protocol.FaceCommandMeta) bool {
	visible, err := g.conversationVisible(meta.ConversationID)
	if err != nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "conversation lookup failed", true)
		return false
	}
	if !visible {
		g.sendError(state, meta, protocol.FaceErrorConversationNotFound, "conversation was not found", false)
		return false
	}
	return true
}

func (g *Gateway) conversationVisible(conversationID string) (bool, error) {
	session, err := g.store.GetSession(conversationID)
	return session != nil && session.GroupID == g.conversations.GroupID(), err
}

func (g *Gateway) requireTask(state *connection, meta protocol.FaceCommandMeta, taskID string) bool {
	task, err := g.store.GetRemoteTask(taskID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		g.sendError(state, meta, protocol.FaceErrorInternal, "task lookup failed", true)
		return false
	}
	if err != nil || task.SessionID != meta.ConversationID {
		g.sendError(state, meta, protocol.FaceErrorTaskNotFound, "task was not found", false)
		return false
	}
	return true
}

func (g *Gateway) sendCommandFailure(state *connection, meta protocol.FaceCommandMeta, err error, code protocol.FaceErrorCode, message string) {
	status := protocol.FaceResultFailed
	if errors.Is(err, context.Canceled) {
		status, code = protocol.FaceResultCancelled, protocol.FaceErrorCancelled
	} else if errors.Is(err, context.DeadlineExceeded) {
		status, code = protocol.FaceResultTimedOut, protocol.FaceErrorTimeout
	}
	g.sendFailedResult(state, meta, status, code, message)
}

func (g *Gateway) validateSubscription(state *connection, identity protocol.FaceIdentity, request protocol.FaceSubscribe) (subscription, protocol.FaceErrorCode, string) {
	filter := subscription{
		conversations: make(map[string]struct{}, len(request.ConversationIDs)),
		events:        make(map[protocol.FaceEventType]struct{}, len(request.EventTypes)),
		transients:    make(map[protocol.FaceTransientType]struct{}, len(request.TransientTypes)),
		detailMode:    request.DetailMode,
	}
	if filter.detailMode == "" {
		filter.detailMode = defaultDetailMode(identity)
	}
	if identity.Profile == protocol.FaceProfileObserver && filter.detailMode == protocol.FaceDetailModeTransparent {
		return subscription{}, protocol.FaceErrorForbidden, "observer profile cannot use transparent tool details"
	}
	for _, conversationID := range request.ConversationIDs {
		session, err := g.store.GetSession(conversationID)
		if err != nil {
			return subscription{}, protocol.FaceErrorInternal, "conversation lookup failed"
		}
		if session == nil || session.GroupID != g.conversations.GroupID() {
			return subscription{}, protocol.FaceErrorConversationNotFound, "conversation was not found"
		}
		filter.conversations[conversationID] = struct{}{}
	}
	for _, eventType := range request.EventTypes {
		if eventType == protocol.FaceEventArtifactReady && !g.connectionHasFeature(state, protocol.FaceFeatureArtifacts) {
			return subscription{}, protocol.FaceErrorInvalidRequest, "artifacts feature was not negotiated"
		}
		if eventType == protocol.FaceEventChatSteered && !g.connectionHasFeature(state, protocol.FaceFeatureChatSteer) {
			return subscription{}, protocol.FaceErrorInvalidRequest, "Chat steer feature was not negotiated"
		}
		if isCompactEvent(eventType) && !g.connectionHasFeature(state, protocol.FaceFeatureContextCompaction) {
			return subscription{}, protocol.FaceErrorInvalidRequest, "Compact feature was not negotiated"
		}
		if eventType == protocol.FaceEventReportChanged {
			if !g.connectionHasFeature(state, protocol.FaceFeatureReports) {
				return subscription{}, protocol.FaceErrorInvalidRequest, "reports feature was not negotiated"
			}
			if len(visibleReportSubjects(identity, g.connectionHasFeature(state, protocol.FaceFeatureDelegations),
				g.connectionHasFeature(state, protocol.FaceFeatureRuleReports), g.connectionHasFeature(state, protocol.FaceFeatureWork))) == 0 {
				return subscription{}, protocol.FaceErrorForbidden, "report subject scope is required"
			}
		}
		if eventType == protocol.FaceEventDelegationChanged {
			if !g.connectionHasFeature(state, protocol.FaceFeatureDelegations) {
				return subscription{}, protocol.FaceErrorInvalidRequest, "delegations feature was not negotiated"
			}
			if !canReadDelegations(identity) {
				return subscription{}, protocol.FaceErrorForbidden, "delegation scopes are required"
			}
		}
		scope := eventScope(eventType)
		if scope != "" && !hasScope(identity, scope) {
			return subscription{}, protocol.FaceErrorForbidden, "event scope is required"
		}
		filter.events[eventType] = struct{}{}
	}
	for _, transient := range request.TransientTypes {
		scope := transientScope(transient)
		if scope != "" && !hasScope(identity, scope) {
			return subscription{}, protocol.FaceErrorForbidden, "transient stream scope is required"
		}
		filter.transients[transient] = struct{}{}
	}
	return filter, "", ""
}

func transientScope(transient protocol.FaceTransientType) protocol.FaceScope {
	switch transient {
	case protocol.FaceTransientChatDelta:
		return protocol.FaceScopeSessionsRead
	case protocol.FaceTransientChatToolProgress:
		return protocol.FaceScopeChat
	case protocol.FaceTransientRunProgress:
		return protocol.FaceScopeRunsOutput
	default:
		return ""
	}
}

func eventScope(eventType protocol.FaceEventType) protocol.FaceScope {
	switch eventType {
	case protocol.FaceEventArtifactReady:
		return protocol.FaceArtifactScope
	case protocol.FaceEventChatStarted, protocol.FaceEventChatSteered, protocol.FaceEventChatToolCalled, protocol.FaceEventChatToolCompleted,
		protocol.FaceEventChatCompleted, protocol.FaceEventChatFailed, protocol.FaceEventChatCancelled:
		return protocol.FaceScopeChat
	case protocol.FaceEventApprovalRequested, protocol.FaceEventApprovalResolved:
		return protocol.FaceScopeApprove
	case protocol.FaceEventRemoteRunChanged:
		return protocol.FaceScopeRunsRead
	case protocol.FaceEventHandConnected, protocol.FaceEventHandDisconnected:
		return protocol.FaceScopeHandsRead
	case protocol.FaceEventChatUsage, protocol.FaceEventConversationChanged, protocol.FaceEventReportChanged, protocol.FaceEventDelegationChanged:
		return protocol.FaceScopeSessionsRead
	case protocol.FaceEventTaskChanged:
		return protocol.FaceScopeTasksRead
	case protocol.FaceEventCompactRequested, protocol.FaceEventCompactStarted,
		protocol.FaceEventCompactCompleted, protocol.FaceEventCompactFailed:
		return protocol.FaceScopeSessionsRead
	default:
		return ""
	}
}

func commandScope(messageType string) protocol.FaceScope {
	switch messageType {
	case protocol.TypeFaceChat, protocol.TypeFaceChatCancel, protocol.TypeFaceChatSteer:
		return protocol.FaceScopeChat
	case protocol.TypeFaceChatStreamGet, protocol.TypeFaceConversationList, protocol.TypeFaceConversationSnapshot,
		protocol.TypeFaceConversationMessages, protocol.TypeFaceConversationToolHistory, protocol.TypeFaceReportList,
		protocol.TypeFaceDelegationList, protocol.TypeFaceDelegationGet:
		return protocol.FaceScopeSessionsRead
	case protocol.TypeFaceConversationCreate, protocol.TypeFaceConversationRename:
		return protocol.FaceScopeSessionsWrite
	case protocol.TypeFaceConversationCompact:
		return protocol.FaceScopeSessionsWrite
	case protocol.TypeFaceCompactStatus:
		return protocol.FaceScopeSessionsRead
	case protocol.TypeFaceApprovalResolve:
		return protocol.FaceScopeApprove
	case protocol.TypeFaceRunGet:
		return protocol.FaceScopeRunsRead
	case protocol.TypeFaceRunCancel:
		return protocol.FaceScopeRunsCancel
	case protocol.TypeFaceHandList, protocol.TypeFaceHandGet:
		return protocol.FaceScopeHandsRead
	case protocol.TypeFaceHandCredentialList, protocol.TypeFaceHandAdd, protocol.TypeFaceHandRemove:
		return protocol.FaceScopeHandsManage
	case protocol.TypeFaceSecretList, protocol.TypeFaceSecretUpsert, protocol.TypeFaceSecretVerify, protocol.TypeFaceSecretDelete:
		return protocol.FaceScopeSecretsManage
	case protocol.TypeFaceHandSelect:
		return protocol.FaceScopeSessionsWrite
	case protocol.TypeFacePathComplete:
		return protocol.FaceScopePathsComplete
	case protocol.TypeFaceSkillList:
		return protocol.FaceScopeSkillsUse
	case protocol.TypeFaceRuleAnalysisSet:
		return protocol.FaceScopeRulesManage
	case protocol.TypeFaceWorkCreate, protocol.TypeFaceWorkTakeover, protocol.TypeFaceWorkResume, protocol.TypeFaceWorkCancel:
		return protocol.FaceScopeChat
	case protocol.TypeFaceWorkGet, protocol.TypeFaceWorkList:
		return protocol.FaceScopeTasksRead
	case protocol.TypeFaceTaskList, protocol.TypeFaceTaskGet, protocol.TypeFaceTaskLog:
		return protocol.FaceScopeTasksRead
	case protocol.TypeFaceTaskResult:
		return protocol.FaceScopeTasksRead
	case protocol.TypeFaceTaskCancel, protocol.TypeFaceDelegationCancel:
		return protocol.FaceScopeTasksCancel
	default:
		return ""
	}
}

func isCompactEvent(eventType protocol.FaceEventType) bool {
	switch eventType {
	case protocol.FaceEventCompactRequested, protocol.FaceEventCompactStarted,
		protocol.FaceEventCompactCompleted, protocol.FaceEventCompactFailed:
		return true
	default:
		return false
	}
}

func projectStaticHand(peer *hub.Peer, showSandbox bool) protocol.HandSummary {
	hand := protocol.HandSummary{HandID: peer.ID, Connected: true, Tools: []protocol.ToolInfo{}}
	if peer.Info != nil {
		hand.Hostname, hand.OS, hand.Arch = peer.Info.Hostname, peer.Info.OS, peer.Info.Arch
		if showSandbox && peer.Info.Sandbox != nil {
			sb := *peer.Info.Sandbox
			hand.Sandbox = &sb
		}
	}
	return hand
}
