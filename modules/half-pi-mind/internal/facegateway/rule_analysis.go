package facegateway

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

func (g *Gateway) handleRuleAnalysisSet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceRuleAnalysisSet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureRuleAnalysis) {
		return
	}
	for _, scope := range []protocol.FaceScope{protocol.FaceScopeRulesManage, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeChat} {
		if !g.requireScope(state, identity, meta, scope) {
			return
		}
	}
	if !g.requireConversation(state, meta) {
		return
	}
	if request.Enabled && !g.ruleAnalysisEnabled {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "rule analysis is disabled on Mind", false)
		return
	}
	if request.AllowResult && g.connectionDetailMode(state) != protocol.FaceDetailModeTransparent {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "detailed rule evidence requires transparent mode", false)
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	input := rules.AnalysisRequest{
		PrincipalID: identity.ID, RequestID: request.RequestID, ConversationID: request.ConversationID,
		GroupID: g.conversations.GroupID(), RuleID: request.RuleID, ExpectedRevision: request.ExpectedRevision,
		Enabled: request.Enabled, AllowResult: request.AllowResult,
	}
	if request.Enabled {
		input.ExpiresAt = request.ExpiresAt.UTC().Truncate(time.Millisecond)
		rule, err := g.store.GetRule(ctx, request.RuleID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			g.sendRuleAnalysisError(state, meta, err, false)
			return
		}
		if err == nil && rule.PrincipalID == input.PrincipalID && rule.ConversationID == input.ConversationID && rule.GroupID == input.GroupID {
			input.HandID = rule.HandID
			peer := g.hub.PeerByType(hub.PeerHand, rule.HandID)
			if peer != nil && peer.Info != nil && strings.TrimSpace(peer.Info.WorkDir) != "" {
				input.WorkspaceDigest = lifecycle.HashString(peer.Info.WorkDir)
			}
		}
	}
	grant, err := g.store.SetRuleAnalysis(ctx, input)
	if err != nil {
		g.sendRuleAnalysisError(state, meta, err, input.HandID != "" && input.WorkspaceDigest == "")
		return
	}
	if g.sendAccepted(state, meta, protocol.FaceOperationRuleAnalysisSet, 0) {
		g.sendResult(state, meta, protocol.FaceOperationRuleAnalysisSet, protocol.FaceRuleAnalysisSetResult{
			RuleID: grant.RuleID, Revision: grant.Revision, Enabled: grant.Enabled,
			ExpiresAt: timePointer(grant.ExpiresAt), AllowResult: grant.AllowResult,
		})
	}
}

func (g *Gateway) sendRuleAnalysisError(state *connection, meta protocol.FaceCommandMeta, err error, handUnavailable bool) {
	switch {
	case errors.Is(err, rules.ErrAnalysisForbidden), errors.Is(err, sql.ErrNoRows):
		g.sendError(state, meta, protocol.FaceErrorForbidden, "rule authorization is unavailable", false)
	case errors.Is(err, rules.ErrAnalysisConflict):
		g.sendError(state, meta, protocol.FaceErrorRequestConflict, "rule revision or request ID conflicts", false)
	case errors.Is(err, rules.ErrAnalysisInvalid) && handUnavailable:
		g.sendError(state, meta, protocol.FaceErrorHandOffline, "rule Hand workspace is unavailable", true)
	case errors.Is(err, rules.ErrAnalysisInvalid):
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "invalid rule analysis authorization", false)
	case errors.Is(err, context.DeadlineExceeded):
		g.sendError(state, meta, protocol.FaceErrorTimeout, "rule analysis authorization timed out", true)
	default:
		g.sendError(state, meta, protocol.FaceErrorInternal, "rule analysis authorization failed", true)
	}
}
