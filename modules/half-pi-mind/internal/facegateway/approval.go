package facegateway

import (
	"errors"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
)

func (g *Gateway) handleApprovalResolve(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceApprovalResolve](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeApprove) {
		return
	}
	actor := approval.Actor{ID: identity.ID, Label: identity.Label, Source: "face"}
	resolution, err := g.approvals.Resolve(request.ApprovalID, actor, request.Decision, request.Reason,
		approval.ResolveHooks{
			Validate: func(pending protocol.ApprovalRequest) bool {
				session, lookupErr := g.store.GetSession(pending.ConversationID)
				if lookupErr != nil || session == nil || session.GroupID != g.conversations.GroupID() {
					return false
				}
				if pending.Delegation == nil {
					return true
				}
				if !g.connectionHasFeature(state, protocol.FaceFeatureDelegationApprovals) {
					return false
				}
				return identity.ID == state.peer.PrincipalID && g.canCurrentFaceResolveDelegationApproval(identity)
			},
			Accepted: func(pending protocol.ApprovalRequest) bool {
				meta.ConversationID = pending.ConversationID
				return g.sendAccepted(state, meta, protocol.FaceOperationApprovalResolve, g.version.Load())
			},
		})
	if err != nil {
		switch {
		case errors.Is(err, approval.ErrNotAccepted):
			return
		case errors.Is(err, approval.ErrNotFound), errors.Is(err, approval.ErrNotOwned):
			g.sendError(state, meta, protocol.FaceErrorApprovalNotFound, "approval was not found", false)
		case errors.Is(err, approval.ErrExpired):
			g.sendError(state, meta, protocol.FaceErrorApprovalExpired, "approval has expired", false)
		case errors.Is(err, approval.ErrConflict):
			g.sendError(state, meta, protocol.FaceErrorRequestConflict, "approval was already resolved", false)
		case errors.Is(err, approval.ErrOnceOnly):
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "delegation approval requires a one-time decision", false)
		default:
			g.sendError(state, meta, protocol.FaceErrorInternal, "approval resolution failed", true)
		}
		return
	}
	if resolution.Decision == "" {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "approval resolution failed")
		return
	}
	g.sendSuccessResult(state, meta, "Approval resolved")
}

func canResolveDelegationApproval(identity protocol.FaceIdentity) bool {
	return canReadDelegations(identity) && hasScope(identity, protocol.FaceScopeApprove)
}

func (g *Gateway) canCurrentFaceResolveDelegationApproval(identity protocol.FaceIdentity) bool {
	if !canResolveDelegationApproval(identity) {
		return false
	}
	current, err := g.store.FaceIdentityByLabel(identity.Label)
	return err == nil && current != nil && current.ID == identity.ID && canResolveDelegationApproval(*current)
}
