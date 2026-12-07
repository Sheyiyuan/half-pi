package facegateway

import (
	"context"
	"errors"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func (g *Gateway) handleToolOutputRead(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceToolOutputRead](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireToolOutputAccess(state, identity, meta) ||
		!g.sendAccepted(state, meta, protocol.FaceOperationToolOutputRead, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	page, err := g.store.ReadToolOutput(ctx, g.toolOutputAccess(identity, request.ConversationID),
		request.OutputID, request.Offset, request.Limit)
	switch {
	case errors.Is(err, store.ErrToolOutputNotFound):
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorToolOutputNotFound, "tool output not found")
	case errors.Is(err, store.ErrToolOutputPosition):
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInvalidRequest, "invalid tool output page position")
	case err != nil:
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "tool output unavailable")
	default:
		if g.toolOutputAccessStillCurrent(state, identity, page.TaskEvidence) {
			g.sendResult(state, meta, protocol.FaceOperationToolOutputRead, page.ToolOutputPage)
		} else {
			g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorForbidden, "tool output access changed")
		}
	}
}

func (g *Gateway) handleToolOutputList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceToolOutputList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireToolOutputAccess(state, identity, meta) ||
		!g.sendAccepted(state, meta, protocol.FaceOperationToolOutputList, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	access := g.toolOutputAccess(identity, request.ConversationID)
	page, err := g.store.ListToolOutputs(ctx, access, request.BeforeSeq, request.Limit)
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "tool output list unavailable")
		return
	}
	if !g.toolOutputAccessStillCurrent(state, identity, access.TaskEvidence) {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorForbidden, "tool output access changed")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationToolOutputList, page)
}

func (g *Gateway) requireToolOutputAccess(state *connection, identity protocol.FaceIdentity, meta protocol.FaceCommandMeta) bool {
	if !g.requireFeature(state, meta, protocol.FaceFeatureToolOutput) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeRunsOutput) ||
		!g.requireConversation(state, meta) {
		return false
	}
	if identity.Profile != protocol.FaceProfileOperator || g.connectionDetailMode(state) != protocol.FaceDetailModeTransparent {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "transparent detail mode is required", false)
		return false
	}
	return true
}

func (g *Gateway) toolOutputAccess(identity protocol.FaceIdentity, conversationID string) store.ToolOutputAccess {
	return store.ToolOutputAccess{
		GroupID: g.conversations.GroupID(), ConversationID: conversationID,
		TaskEvidence: hasScope(identity, protocol.FaceScopeTasksRead),
	}
}

func (g *Gateway) toolOutputAccessStillCurrent(state *connection, accepted protocol.FaceIdentity, taskEvidence bool) bool {
	identity, err := g.store.FaceIdentityByLabel(accepted.Label)
	return err == nil && identity != nil && identity.ID == accepted.ID && identity.Profile == protocol.FaceProfileOperator &&
		hasScope(*identity, protocol.FaceScopeSessionsRead) && hasScope(*identity, protocol.FaceScopeRunsOutput) &&
		(!taskEvidence || hasScope(*identity, protocol.FaceScopeTasksRead)) &&
		g.connectionDetailMode(state) == protocol.FaceDetailModeTransparent
}
