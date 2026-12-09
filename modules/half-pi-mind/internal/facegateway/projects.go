package facegateway

import (
	"database/sql"
	"errors"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func (g *Gateway) handleProjectCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	meta := decodeMeta(env.Payload)
	if !g.requireFeature(state, meta, protocol.FaceFeatureProjects) {
		return
	}
	scope := protocol.FaceScopeSessionsWrite
	if env.Type == protocol.TypeFaceProjectList {
		scope = protocol.FaceScopeSessionsRead
	}
	if !g.requireScope(state, identity, meta, scope) {
		return
	}
	audit := store.ManagementAudit{
		RequestID: meta.RequestID, Source: "face", Actor: identity.ID, Operation: env.Type,
		TargetType: "project", Status: "succeeded", CreatedAt: time.Now().UTC(),
	}
	var operation protocol.FaceOperation
	var result any
	var err error
	switch env.Type {
	case protocol.TypeFaceProjectList:
		operation = protocol.FaceOperationProjectList
		var projects []protocol.FaceProject
		projects, err = g.store.ListProjects(state.ctx)
		result = protocol.FaceProjectListResult{Projects: projects}
	case protocol.TypeFaceProjectUpsert:
		operation = protocol.FaceOperationProjectUpsert
		cmd, _ := protocol.DecodePayload[protocol.FaceProjectUpsert](&env)
		result, err = g.store.UpsertProject(state.ctx, cmd, audit)
	case protocol.TypeFaceProjectDelete:
		operation = protocol.FaceOperationProjectDelete
		cmd, _ := protocol.DecodePayload[protocol.FaceProjectDelete](&env)
		result, err = struct{}{}, g.store.DeleteProject(state.ctx, cmd.ID, audit)
		if err == nil {
			g.version.Add(1)
		}
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "project not found", false)
	case errors.Is(err, store.ErrProjectValidation):
		g.sendError(state, meta, protocol.FaceErrorInvalidRequest, err.Error(), false)
	case err != nil:
		g.sendError(state, meta, protocol.FaceErrorInternal, "project operation failed", false)
	default:
		if g.sendAccepted(state, meta, operation, 0) {
			g.sendResult(state, meta, operation, result)
		}
	}
}
