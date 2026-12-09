package facegateway

import (
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func (g *Gateway) handleSettingsCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	meta := decodeMeta(env.Payload)
	if !g.requireFeature(state, meta, protocol.FaceFeatureSettings) {
		return
	}
	var operation protocol.FaceOperation
	var mode string
	var err error
	switch env.Type {
	case protocol.TypeFaceSettingsGet:
		if !hasScope(identity, protocol.FaceScopeChat) && !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) {
			return
		}
		operation = protocol.FaceOperationSettingsGet
		mode, err = g.store.GetWorkspaceDefaultMode(state.ctx)
	case protocol.TypeFaceSettingsSet:
		if !g.requireScope(state, identity, meta, protocol.FaceScopeModelsManage) {
			return
		}
		operation = protocol.FaceOperationSettingsSet
		cmd, _ := protocol.DecodePayload[protocol.FaceSettingsSet](&env)
		mode, err = g.store.SetWorkspaceDefaultMode(state.ctx, cmd.DefaultMode, store.ManagementAudit{
			RequestID: meta.RequestID, Source: "face", Actor: identity.ID, Operation: env.Type,
			TargetType: "workspace_setting", TargetID: "default_mode", Status: "succeeded", CreatedAt: time.Now().UTC(),
		})
	}
	if err != nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "workspace settings operation failed", false)
		return
	}
	if g.sendAccepted(state, meta, operation, 0) {
		g.sendResult(state, meta, operation, protocol.FaceSettingsResult{
			DefaultMode: mode, CanManage: hasScope(identity, protocol.FaceScopeModelsManage),
		})
	}
}
