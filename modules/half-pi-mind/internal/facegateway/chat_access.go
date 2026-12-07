package facegateway

import (
	"context"
	"slices"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func (g *Gateway) chatAccess(state *connection, origin protocol.FaceIdentity, conversationID string, detailMode protocol.FaceDetailMode) requestctx.AccessLookup {
	groupID := g.conversations.GroupID()
	originalScopes := slices.Clone(origin.Scopes)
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
			ToolDetailMode: protocol.FaceDetailModeSummary}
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
