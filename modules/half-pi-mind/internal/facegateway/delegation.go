package facegateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func canReadDelegations(identity protocol.FaceIdentity) bool {
	return hasScope(identity, protocol.FaceScopeSessionsRead) && hasScope(identity, protocol.FaceScopeTasksRead)
}

func (g *Gateway) requireDelegations(state *connection, identity protocol.FaceIdentity, meta protocol.FaceCommandMeta) bool {
	return g.requireFeature(state, meta, protocol.FaceFeatureDelegations) &&
		g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) &&
		g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) &&
		g.requireConversation(state, meta)
}

func (g *Gateway) resolveChatDelegation(state *connection, identity protocol.FaceIdentity, meta protocol.FaceCommandMeta,
	request *protocol.FaceDelegationAuthorization) *delegation.Grant {
	ctx, cancel := context.WithTimeout(state.ctx, handQueryTimeout)
	defer cancel()
	if g.delegations == nil || g.delegationAllowed == nil || g.delegationGrant == nil ||
		!g.delegationAllowed(ctx, meta.ConversationID, identity.ID) {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "delegation pilot is unavailable for this Chat", false)
		return nil
	}
	grant, err := g.delegationGrant(ctx, meta.ConversationID, request.HandID, request.TaskIDs)
	switch {
	case err == nil:
		return &grant
	case errors.Is(err, delegation.ErrDeviceUnavailable):
		g.sendError(state, meta, protocol.FaceErrorHandOffline, "delegation Hand is offline or unavailable", true)
	case errors.Is(err, delegation.ErrForbidden), errors.Is(err, delegation.ErrNotFound):
		g.sendError(state, meta, protocol.FaceErrorForbidden, "delegation evidence is unavailable for this Chat", false)
	case errors.Is(err, delegation.ErrInvalid), errors.Is(err, delegation.ErrDeviceChanged):
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "delegation Hand or evidence binding is invalid", false)
	case errors.Is(err, context.DeadlineExceeded):
		g.sendError(state, meta, protocol.FaceErrorTimeout, "delegation Hand validation timed out", true)
	default:
		g.sendError(state, meta, protocol.FaceErrorInternal, "delegation authorization could not be verified", true)
	}
	return nil
}

type delegationCursor struct {
	Feature        protocol.FaceFeature `json:"feature"`
	ConversationID string               `json:"conversation_id"`
	ParentChatID   string               `json:"parent_chat_id,omitempty"`
	IncludeRule    bool                 `json:"include_rule,omitempty"`
	Sequence       int64                `json:"sequence"`
}

func (g *Gateway) handleDelegationList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceDelegationList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireDelegations(state, identity, meta) {
		return
	}
	cursor := delegationCursor{
		Feature: protocol.FaceFeatureDelegations, ConversationID: request.ConversationID, ParentChatID: request.ParentChatID,
		IncludeRule: request.ParentChatID == "" && g.connectionHasFeature(state, protocol.FaceFeatureRuleAnalysis),
	}
	if request.Cursor != "" {
		raw, ok := g.verifyCursor(request.Cursor)
		anchor, err := protocol.StrictDecode[delegationCursor](raw)
		if !ok || err != nil || anchor.Feature != cursor.Feature || anchor.ConversationID != cursor.ConversationID ||
			anchor.ParentChatID != cursor.ParentChatID || anchor.IncludeRule != cursor.IncludeRule || anchor.Sequence <= 0 {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "invalid delegation cursor", false)
			return
		}
		cursor.Sequence = anchor.Sequence
	}
	limit := request.Limit
	if limit == 0 {
		limit = protocol.DefaultFaceDelegationListLimit
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationDelegationList, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	records, hasMore, err := g.store.ListFaceDelegations(ctx, request.ConversationID, g.conversations.GroupID(),
		request.ParentChatID, cursor.Sequence, limit, cursor.IncludeRule)
	if err != nil {
		g.sendCommandFailure(state, meta, err, protocol.FaceErrorInternal, "delegations are unavailable")
		return
	}
	page := protocol.FaceDelegationListResult{Delegations: make([]protocol.FaceDelegation, 0, len(records))}
	for _, record := range records {
		page.Delegations = append(page.Delegations, g.projectDelegationApproval(state, identity, record, projectDelegation(record)))
	}
	if hasMore {
		cursor.Sequence = records[len(records)-1].Sequence
		raw, err := json.Marshal(cursor)
		if err != nil {
			g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "delegation cursor projection failed")
			return
		}
		page.NextCursor = g.signCursor(raw)
	}
	g.sendResult(state, meta, protocol.FaceOperationDelegationList, page)
}

func (g *Gateway) handleDelegationGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceDelegationGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireDelegations(state, identity, meta) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	record, err := g.store.GetFaceDelegation(ctx, request.ConversationID, g.conversations.GroupID(), request.DelegationID,
		g.connectionHasFeature(state, protocol.FaceFeatureRuleAnalysis))
	if err != nil {
		g.sendDelegationError(state, meta, err)
		return
	}
	transparent := identity.Profile != protocol.FaceProfileObserver &&
		g.connectionDetailMode(state) == protocol.FaceDetailModeTransparent
	view := g.projectDelegationDetail(ctx, record, transparent)
	current, err := g.store.FaceIdentityByLabel(state.peer.ID)
	if err != nil {
		g.sendDelegationError(state, meta, err)
		return
	}
	if current == nil || current.ID != identity.ID || current.ID != state.peer.PrincipalID {
		g.sendError(state, meta, protocol.FaceErrorUnauthorized, "Face identity is no longer authorized", false)
		return
	}
	if !canReadDelegations(*current) {
		g.sendDelegationError(state, meta, delegation.ErrForbidden)
		return
	}
	if transparent && (current.Profile == protocol.FaceProfileObserver || g.connectionDetailMode(state) != protocol.FaceDetailModeTransparent) {
		view = projectDelegation(record)
	}
	view = g.projectDelegationApproval(state, *current, record, view)
	if g.sendAccepted(state, meta, protocol.FaceOperationDelegationGet, 0) {
		g.sendResult(state, meta, protocol.FaceOperationDelegationGet, view)
	}
}

func (g *Gateway) handleDelegationCancel(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceDelegationCancel](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireDelegations(state, identity, meta) || !g.requireScope(state, identity, meta, protocol.FaceScopeTasksCancel) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	record, err := g.store.CancelFaceDelegation(ctx, identity.ID, request.RequestID, request.ConversationID,
		g.conversations.GroupID(), request.DelegationID, time.Now(), g.connectionHasFeature(state, protocol.FaceFeatureRuleAnalysis))
	if err != nil {
		g.sendDelegationError(state, meta, err)
		return
	}
	if g.sendAccepted(state, meta, protocol.FaceOperationDelegationCancel, 0) {
		g.sendResult(state, meta, protocol.FaceOperationDelegationCancel, g.projectDelegationApproval(state, identity, record, projectDelegation(record)))
	}
}

func (g *Gateway) sendDelegationError(state *connection, meta protocol.FaceCommandMeta, err error) {
	switch {
	case errors.Is(err, delegation.ErrNotFound):
		g.sendError(state, meta, protocol.FaceErrorDelegationNotFound, "delegation was not found", false)
	case errors.Is(err, delegation.ErrForbidden):
		g.sendError(state, meta, protocol.FaceErrorForbidden, "delegation scopes are required", false)
	case errors.Is(err, delegation.ErrConflict):
		g.sendError(state, meta, protocol.FaceErrorRequestConflict, "request ID is already bound to a different delegation", false)
	case errors.Is(err, context.DeadlineExceeded):
		g.sendError(state, meta, protocol.FaceErrorTimeout, "delegation command timed out", true)
	default:
		g.sendError(state, meta, protocol.FaceErrorInternal, "delegation command could not be confirmed", true)
	}
}

func projectDelegation(record delegation.Record) protocol.FaceDelegation {
	view := protocol.FaceDelegation{
		DelegationID: record.ID, ParentChatID: record.Parent.ChatID, HandID: record.Grant.HandID, Version: record.Version,
		Status: protocol.FaceDelegationStatus(record.Status), Reason: string(record.Reason), CreatedAt: record.CreatedAt,
		StartedAt: timePointer(record.StartedAt), CancelRequestedAt: timePointer(record.CancelRequestedAt),
		FinishedAt: timePointer(record.FinishedAt), ReportID: record.ReportID,
		NeedsAction: record.Status == delegation.StatusFailed || record.Status == delegation.StatusInterrupted,
	}
	if origin := record.RuleOrigin; origin != nil {
		view.ParentChatID = ""
		view.Origin = protocol.FaceDelegationOriginRuleTrigger
		view.TriggerID = origin.TriggerID
		view.SourceReportID = origin.SourceReportID
	}
	return view
}

func (g *Gateway) projectDelegationApproval(state *connection, identity protocol.FaceIdentity, record delegation.Record, view protocol.FaceDelegation) protocol.FaceDelegation {
	if record.Status != delegation.StatusAwaitingApproval {
		return view
	}
	if !g.connectionHasFeature(state, protocol.FaceFeatureDelegationApprovals) {
		view.Status = protocol.FaceDelegationRunning
		return view
	}
	if record.ApprovalID == "" || !record.CancelRequestedAt.IsZero() || !time.Now().Before(record.ApprovalExpiresAt) {
		return view
	}
	switch record.ApprovalState {
	case delegation.ApprovalPending:
		if identity.ID == state.peer.PrincipalID && g.canCurrentFaceResolveDelegationApproval(identity) {
			view.ApprovalID = record.ApprovalID
		}
	case delegation.ApprovalGranted:
		view.ApprovalGranted = g.connectionHasFeature(state, protocol.FaceFeatureDelegationApprovalState)
	}
	return view
}

func (g *Gateway) projectDelegationDetail(ctx context.Context, record delegation.Record, transparent bool) protocol.FaceDelegation {
	view := projectDelegation(record)
	if record.Result == nil {
		return view
	}
	readConclusion := g.canReadDelegationConclusion(ctx, record, transparent)
	for _, ref := range record.Result.Evidence {
		if record.RuleOrigin != nil && ref.Kind != delegation.EvidenceStatus && !readConclusion {
			continue
		}
		if !g.delegationTaskEvidenceAllowed(ctx, record, ref.Kind, ref.TaskID, transparent) {
			continue
		}
		evidence := protocol.FaceReportEvidenceRef{Kind: protocol.FaceReportEvidenceKind("task_" + string(ref.Kind)), ID: ref.TaskID}
		if !slices.Contains(view.Evidence, evidence) {
			view.Evidence = append(view.Evidence, evidence)
		}
	}
	if readConclusion {
		view.Conclusion = record.Result.Summary
		view.NeedsAction = view.NeedsAction || record.Result.NeedsUser
	}
	return view
}

func (g *Gateway) canReadDelegationConclusion(ctx context.Context, record delegation.Record, transparent bool) bool {
	if record.RuleOrigin != nil {
		return g.canReadRuleAnalysisConclusion(ctx, record, transparent)
	}
	for _, ref := range record.Result.ReadEvidence {
		if !g.delegationTaskEvidenceAllowed(ctx, record, ref.Kind, ref.TaskID, transparent) {
			return false
		}
	}
	return true
}

func (g *Gateway) canReadRuleAnalysisConclusion(ctx context.Context, record delegation.Record, transparent bool) bool {
	report := reports.Report{ReportID: record.ReportID, SubjectID: record.ID, ConversationID: record.Parent.ConversationID}
	conclusion, err := g.store.ReadRuleAnalysisConclusion(ctx, report, record.Parent.GroupID, transparent, time.Now())
	if err != nil || conclusion == nil ||
		!g.reportEvidenceDeviceMatches(ctx, conclusion.HandID, conclusion.Tool, conclusion.WorkspaceDigest, conclusion.ContractDigest) {
		return false
	}
	// 等待设备回复期间规则授权可能已被撤回。
	current, err := g.store.ReadRuleAnalysisConclusion(ctx, report, record.Parent.GroupID, transparent, time.Now())
	return err == nil && current != nil && *current == *conclusion
}

func (g *Gateway) delegationTaskEvidenceAllowed(ctx context.Context, record delegation.Record, kind delegation.EvidenceKind, taskID string, transparent bool) bool {
	if !slices.Contains(record.Grant.TaskIDs, taskID) {
		return false
	}
	if origin := record.RuleOrigin; origin != nil && kind != delegation.EvidenceStatus && (kind != delegation.EvidenceResult || !origin.AllowResult) {
		return false
	}
	task, err := g.store.GetRemoteTaskContext(ctx, taskID)
	if err != nil || task.SessionID != record.Parent.ConversationID || task.HandID != record.Grant.HandID {
		return false
	}
	switch kind {
	case delegation.EvidenceStatus:
		return true
	case delegation.EvidenceResult, delegation.EvidenceLog:
		peer := g.hub.PeerByType(hub.PeerHand, record.Grant.HandID)
		if peer != nil && (peer.Info == nil || lifecycle.HashString(peer.Info.WorkDir) != record.Grant.WorkspaceDigest) {
			return false
		}
		return transparent && record.DetailMode == protocol.FaceDetailModeTransparent &&
			task.DetailMode == protocol.FaceDetailModeTransparent && task.WorkspaceDigest != "" && task.ContractDigest != "" &&
			task.WorkspaceDigest == record.Grant.WorkspaceDigest
	default:
		return false
	}
}

// PublishDelegationChanged 为订阅方发布已提交的版本变更提示。
func (g *Gateway) PublishDelegationChanged(record delegation.Record) {
	if record.WorkOrigin != nil {
		return
	}
	session, err := g.store.GetSession(record.Parent.ConversationID)
	if err != nil || session == nil || session.GroupID != record.Parent.GroupID || session.GroupID != g.conversations.GroupID() {
		return
	}
	g.publish(domainEvent{
		conversationID: record.Parent.ConversationID, typ: protocol.FaceEventDelegationChanged,
		source: "delegation", message: "Delegation changed",
		data:           protocol.FaceDelegationChangedEventData{DelegationID: record.ID, Version: record.Version},
		ruleDelegation: record.RuleOrigin != nil,
	})
}

func (g *Gateway) matchesDelegationLocked(state *connection, ruleOrigin bool) bool {
	if _, ok := state.features[protocol.FaceFeatureDelegations]; !ok || !canReadDelegations(state.identity) {
		return false
	}
	if _, ok := state.features[protocol.FaceFeatureRuleAnalysis]; ruleOrigin && !ok {
		return false
	}
	identity, err := g.store.FaceIdentityByLabel(state.peer.ID)
	return err == nil && identity != nil && identity.ID == state.peer.PrincipalID && canReadDelegations(*identity)
}
