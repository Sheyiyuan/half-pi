package facegateway

import (
	"context"
	"errors"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func (g *Gateway) handleWorkCreate(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceWorkCreate](&env)
	meta := request.FaceCommandMeta
	if !g.requireWorkAccess(state, identity, meta) || !g.requireScope(state, identity, meta, protocol.FaceScopeChat) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	if !g.workPilotAllows(ctx, state, identity, meta.ConversationID) {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "work requires an enabled pilot and transparent access", false)
		return
	}
	record, err := g.store.AdmitWork(ctx, work.Admission{
		ConversationID: meta.ConversationID, GroupID: g.conversations.GroupID(), PrincipalID: identity.ID,
		RequestID: meta.RequestID, FailedTaskID: request.FailedTaskID, BaselineTaskID: request.BaselineTaskID,
	})
	if err != nil {
		g.sendWorkError(state, meta, err)
		return
	}
	g.sendWork(state, identity, meta, protocol.FaceOperationWorkCreate, record)
}

func (g *Gateway) handleWorkGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceWorkGet](&env)
	meta := request.FaceCommandMeta
	if !g.requireWorkAccess(state, identity, meta) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	record, err := g.store.GetWork(ctx, meta.ConversationID, request.WorkID)
	if err != nil {
		g.sendWorkError(state, meta, err)
		return
	}
	if record.GroupID != g.conversations.GroupID() {
		g.sendWorkError(state, meta, work.ErrNotFound)
		return
	}
	g.sendWork(state, identity, meta, protocol.FaceOperationWorkGet, record)
}

func (g *Gateway) handleWorkControl(state *connection, identity protocol.FaceIdentity, env protocol.Envelope, action work.ControlAction, op protocol.FaceOperation) {
	request, _ := protocol.DecodePayload[protocol.FaceWorkControl](&env)
	meta := request.FaceCommandMeta
	feature := protocol.FaceFeatureWorkControl
	if action == work.ControlCancel {
		feature = protocol.FaceFeatureWorkCancel
	}
	if !g.requireWorkAccess(state, identity, meta) || !g.requireFeature(state, meta, feature) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeChat) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	if action != work.ControlCancel && !g.workPilotAllows(ctx, state, identity, meta.ConversationID) {
		g.sendWorkError(state, meta, work.ErrForbidden)
		return
	}
	record, err := g.store.ControlWork(ctx, work.ControlRequest{
		ConversationID: meta.ConversationID, GroupID: g.conversations.GroupID(), PrincipalID: identity.ID, RequestID: meta.RequestID,
		WorkID: request.WorkID, ExpectedVersion: request.ExpectedVersion, Action: action,
	})
	if err != nil {
		g.sendWorkError(state, meta, err)
		return
	}
	g.sendWork(state, identity, meta, op, record)
}

func (g *Gateway) handleWorkList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceWorkList](&env)
	meta := request.FaceCommandMeta
	if !g.requireWorkAccess(state, identity, meta) || !g.requireFeature(state, meta, protocol.FaceFeatureWorkControl) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	records, next, err := g.store.ListWorks(ctx, meta.ConversationID, request.Before, request.Limit)
	if err != nil {
		g.sendWorkError(state, meta, err)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationWorkList, 0) {
		return
	}
	page := protocol.FaceWorkListResult{Works: make([]protocol.FaceWork, 0, len(records)), NextBefore: next}
	var extraScopes []protocol.FaceScope
	var transparent bool
	for _, record := range records {
		if record.GroupID != g.conversations.GroupID() {
			g.sendWorkError(state, meta, work.ErrForbidden)
			return
		}
		view := g.projectWork(ctx, state, identity, record, false)
		transparent = transparent || view.ControlAllowed
		if view.ControlAllowed || view.CancelAllowed {
			extraScopes = []protocol.FaceScope{protocol.FaceScopeChat}
		}
		page.Works = append(page.Works, view)
	}
	if g.recheckReportAccess(state, meta, identity, []reports.SubjectKind{reports.SubjectWork}, transparent, extraScopes...) {
		g.sendResult(state, meta, protocol.FaceOperationWorkList, page)
	}
}

func (g *Gateway) requireWorkAccess(state *connection, identity protocol.FaceIdentity, meta protocol.FaceCommandMeta) bool {
	return g.requireFeature(state, meta, protocol.FaceFeatureWork) &&
		g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) &&
		g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) && g.requireConversation(state, meta)
}

func (g *Gateway) workPilotAllows(ctx context.Context, state *connection, identity protocol.FaceIdentity, conversationID string) bool {
	return g.workEnabled && g.delegationAllowed != nil && g.delegationAllowed(ctx, conversationID, identity.ID) &&
		identity.Profile != protocol.FaceProfileObserver && g.connectionDetailMode(state) == protocol.FaceDetailModeTransparent
}

func (g *Gateway) sendWork(state *connection, identity protocol.FaceIdentity, meta protocol.FaceCommandMeta, op protocol.FaceOperation, record work.Record) {
	if !g.sendAccepted(state, meta, op, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	transparent := identity.ID == record.PrincipalID && hasScope(identity, protocol.FaceScopeChat) &&
		identity.Profile != protocol.FaceProfileObserver && g.connectionDetailMode(state) == protocol.FaceDetailModeTransparent
	view := g.projectWork(ctx, state, identity, record, transparent)
	var extraScopes []protocol.FaceScope
	if transparent || view.CancelAllowed || op == protocol.FaceOperationWorkCancel {
		extraScopes = []protocol.FaceScope{protocol.FaceScopeChat}
	}
	if g.recheckReportAccess(state, meta, identity, []reports.SubjectKind{reports.SubjectWork}, transparent, extraScopes...) {
		g.sendResult(state, meta, op, view)
	}
}

func (g *Gateway) projectWork(ctx context.Context, state *connection, identity protocol.FaceIdentity, record work.Record, details bool) protocol.FaceWork {
	view := protocol.FaceWork{WorkID: record.ID, Version: record.Version, Status: string(record.Status), ReportID: record.ReportID,
		Steps: make([]protocol.FaceWorkStep, 0, len(record.Steps))}
	workCancel := g.connectionHasFeature(state, protocol.FaceFeatureWorkCancel)
	if !workCancel && record.Status == work.StatusCancelled {
		view.Status = string(work.StatusInterrupted)
	}
	if g.connectionHasFeature(state, protocol.FaceFeatureWorkControl) {
		canControl := !record.Status.Terminal() && record.ControlState != work.ControlCancelling &&
			identity.ID == record.PrincipalID && hasScope(identity, protocol.FaceScopeChat)
		view.ControlState = string(record.ControlState)
		if !workCancel && record.ControlState == work.ControlCancelling {
			view.ControlState = string(work.ControlStopping)
		}
		view.ControlAllowed = canControl && g.workPilotAllows(ctx, state, identity, record.ConversationID)
		view.CancelAllowed = canControl && workCancel
	}
	for _, step := range record.Steps {
		projection := protocol.FaceWorkStep{Ordinal: step.Ordinal, HandID: step.HandID, TaskID: step.TaskID, Status: string(step.Status)}
		if step.Attempt != nil {
			projection.AttemptID = step.Attempt.ID
			if step.Attempt.Queued {
				projection.Status = "queued"
			}
			if details && step.Attempt.ReportID != "" {
				g.readWorkStepConclusion(ctx, identity.ID, record, step, &projection)
			}
		}
		view.Steps = append(view.Steps, projection)
	}
	return view
}

func (g *Gateway) readWorkStepConclusion(ctx context.Context, principalID string, record work.Record, step work.Step, view *protocol.FaceWorkStep) {
	if !g.reportEvidenceDeviceMatches(ctx, step.HandID, step.Tool, step.WorkspaceDigest, step.ContractDigest) {
		return
	}
	child, err := g.store.GetWorkDelegation(ctx, principalID, record, step)
	if err != nil || child.Result == nil || !g.canReadDelegationConclusion(ctx, child, true) {
		return
	}
	view.Conclusion = child.Result.Summary
	for _, ref := range child.Result.Evidence {
		if g.delegationTaskEvidenceAllowed(ctx, child, ref.Kind, ref.TaskID, true) {
			view.Evidence = append(view.Evidence, protocol.FaceReportEvidenceRef{Kind: protocol.FaceReportEvidenceKind("task_" + string(ref.Kind)), ID: ref.TaskID})
		}
	}
}

func (g *Gateway) sendWorkError(state *connection, meta protocol.FaceCommandMeta, err error) {
	switch {
	case errors.Is(err, work.ErrNotFound), errors.Is(err, work.ErrForbidden):
		g.sendError(state, meta, protocol.FaceErrorForbidden, "work or task scope is unavailable", false)
	case errors.Is(err, work.ErrInvalid):
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "invalid work request or list cursor", false)
	case errors.Is(err, work.ErrConflict):
		g.sendError(state, meta, protocol.FaceErrorRequestConflict, "work request has different inputs", false)
	case errors.Is(err, work.ErrStateChanged):
		g.sendError(state, meta, protocol.FaceErrorRequestConflict, "work changed; refresh its state before acting", false)
	case errors.Is(err, work.ErrCapacity):
		g.sendError(state, meta, protocol.FaceErrorBusy, "work capacity is full", true)
	default:
		g.sendCommandFailure(state, meta, err, protocol.FaceErrorInternal, "work is unavailable")
	}
}
