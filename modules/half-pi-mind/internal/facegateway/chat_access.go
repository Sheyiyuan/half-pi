package facegateway

import (
	"context"
	"slices"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func (g *Gateway) chatAccess(state *connection, origin protocol.FaceIdentity, conversationID string, detailMode protocol.FaceDetailMode) requestctx.AccessLookup {
	groupID := g.conversations.GroupID()
	originalScopes := slices.Clone(origin.Scopes)
	ruleAnalysis := g.connectionHasFeature(state, protocol.FaceFeatureRuleAnalysis)
	return func(ctx context.Context) (requestctx.Access, error) {
		if err := ctx.Err(); err != nil {
			return requestctx.Access{}, err
		}
		if state.peer == nil || state.peer.PrincipalID != origin.ID || state.peer.ID != origin.Label {
			return requestctx.Access{}, nil
		}
		identity, err := g.store.FaceIdentityByLabel(origin.Label)
		if err != nil || identity == nil || identity.ID != origin.ID || !hasScope(*identity, protocol.FaceScopeChat) {
			return requestctx.Access{}, err
		}
		session, err := g.store.GetSession(conversationID)
		if err != nil || session == nil || session.GroupID != groupID {
			return requestctx.Access{}, err
		}
		access := requestctx.Access{ConversationID: conversationID, GroupID: groupID, PrincipalID: identity.ID,
			ToolDetailMode: protocol.FaceDetailModeSummary, RuleAnalysis: ruleAnalysis}
		if ruleAnalysis {
			access.CheckRuleAnalysisDevice = g.reportEvidenceDeviceMatches
		}
		for _, scope := range originalScopes {
			if hasScope(*identity, scope) {
				access.FaceScopes = append(access.FaceScopes, scope)
			}
		}
		if detailMode == protocol.FaceDetailModeTransparent && identity.Profile != protocol.FaceProfileObserver &&
			g.connectionDetailMode(state) == protocol.FaceDetailModeTransparent {
			access.ToolDetailMode = protocol.FaceDetailModeTransparent
		}
		return access, nil
	}
}

func (g *Gateway) reportEvidenceDeviceMatches(ctx context.Context, handID, tool, workspace, contract string) bool {
	if ctx.Err() != nil || workspace == "" {
		return false
	}
	peer := g.hub.PeerByType(hub.PeerHand, handID)
	if peer == nil || peer.Info == nil || lifecycle.HashString(peer.Info.WorkDir) != workspace {
		return false
	}
	if contract == "" {
		return true
	}
	binding, advertised, err := g.authority.BindDeviceTool(ctx, peer, tool)
	if err != nil || advertised == nil || g.hub.PeerByType(hub.PeerHand, handID) != peer {
		return false
	}
	boundWorkspace, boundContract := binding.Digests()
	return boundWorkspace == workspace && boundContract == contract
}
