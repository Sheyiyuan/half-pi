package facegateway

import (
	"database/sql"
	"errors"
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
	var settings store.WorkspaceSettings
	var err error
	switch env.Type {
	case protocol.TypeFaceSettingsGet:
		if !hasScope(identity, protocol.FaceScopeChat) && !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) {
			return
		}
		operation = protocol.FaceOperationSettingsGet
		settings, err = g.store.GetWorkspaceSettings(state.ctx)
	case protocol.TypeFaceSettingsSet:
		if !g.requireScope(state, identity, meta, protocol.FaceScopeModelsManage) {
			return
		}
		operation = protocol.FaceOperationSettingsSet
		cmd, _ := protocol.DecodePayload[protocol.FaceSettingsSet](&env)
		settings, err = g.store.UpdateWorkspaceSettings(state.ctx, cmd, store.ManagementAudit{
			RequestID: meta.RequestID, Source: "face", Actor: identity.ID, Operation: env.Type,
			Status: "succeeded", CreatedAt: time.Now().UTC(),
		})
	}
	if err != nil {
		if errors.Is(err, store.ErrModelSettings) || errors.Is(err, sql.ErrNoRows) {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, err.Error(), false)
			return
		}
		g.sendError(state, meta, protocol.FaceErrorInternal, "workspace settings operation failed", false)
		return
	}
	if g.sendAccepted(state, meta, operation, 0) {
		g.sendResult(state, meta, operation, protocol.FaceSettingsResult{
			DefaultMode:   settings.DefaultMode,
			ReviewModelID: settings.ReviewModelID,
			CanManage:     hasScope(identity, protocol.FaceScopeModelsManage),
		})
	}
}
