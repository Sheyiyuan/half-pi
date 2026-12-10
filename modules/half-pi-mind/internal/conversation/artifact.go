package conversation

import (
	"context"
	"errors"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// ResolveArtifacts 获取当前 Face 主体在该会话中可附加的就绪产物元数据。
func (m *Manager) ResolveArtifacts(ctx context.Context, conversationID, principalID string, ids []string) ([]protocol.ArtifactRef, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if err := protocol.ValidateFaceChatArtifactIDs(ids); err != nil {
		return nil, err
	}
	if m.config.Artifacts == nil {
		return nil, errors.New("artifact service is unavailable")
	}
	refs := make([]protocol.ArtifactRef, 0, len(ids))
	for _, id := range ids {
		record, err := m.config.Artifacts.GetForConversation(ctx, conversationID, principalID, id)
		if err != nil {
			return nil, err
		}
		refs = append(refs, record.Ref())
	}
	return refs, nil
}
