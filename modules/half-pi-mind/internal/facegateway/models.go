package facegateway

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func (g *Gateway) handleModelCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	meta := decodeMeta(env.Payload)
	if !g.requireFeature(state, meta, protocol.FaceFeatureModels) {
		return
	}
	switch env.Type {
	case protocol.TypeFaceModelList:
		if !hasScope(identity, protocol.FaceScopeChat) && !g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) {
			return
		}
	case protocol.TypeFaceConversationSettingsSet:
		if !g.requireScope(state, identity, meta, protocol.FaceScopeChat) ||
			!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsWrite) || !g.requireConversation(state, meta) {
			return
		}
	default:
		if !g.requireScope(state, identity, meta, protocol.FaceScopeModelsManage) {
			return
		}
	}

	ctx := state.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	audit := store.ManagementAudit{
		RequestID: meta.RequestID, Source: "face", Actor: identity.ID, Operation: env.Type,
		Status: "succeeded", CreatedAt: time.Now().UTC(),
	}

	var operation protocol.FaceOperation
	var result any
	var err error
	switch env.Type {
	case protocol.TypeFaceModelList:
		operation = protocol.FaceOperationModelList
		var catalog protocol.FaceModelListResult
		catalog, err = g.store.FaceModelCatalog(ctx)
		presets := modelregistry.LoadOfficialCatalog()
		catalog.Presets = &presets
		catalog.CanManage = hasScope(identity, protocol.FaceScopeModelsManage)
		result = catalog
	case protocol.TypeFaceProviderUpsert:
		operation = protocol.FaceOperationProviderUpsert
		cmd, _ := protocol.DecodePayload[protocol.FaceProviderUpsert](&env)
		audit.TargetType, audit.TargetID = "llm_provider", cmd.Name
		result, err = g.store.UpsertLLMProvider(ctx, cmd, audit)
	case protocol.TypeFaceProviderDelete:
		operation = protocol.FaceOperationProviderDelete
		cmd, _ := protocol.DecodePayload[protocol.FaceProviderDelete](&env)
		audit.TargetType, audit.TargetID = "llm_provider", cmd.Name
		result, err = struct{}{}, g.store.DeleteLLMProvider(ctx, cmd.Name, audit)
	case protocol.TypeFaceProviderTest:
		operation = protocol.FaceOperationProviderTest
		cmd, _ := protocol.DecodePayload[protocol.FaceProviderTest](&env)
		if !g.sendAccepted(state, meta, operation, 0) {
			return
		}
		result, err = modelregistry.New(g.store).Test(ctx, cmd.Name, cmd.ModelID)
		if err != nil {
			code, message := modelCommandError(err)
			g.sendFailedResult(state, meta, protocol.FaceResultFailed, code, message)
		} else {
			g.sendResult(state, meta, operation, result)
		}
		return
	case protocol.TypeFaceModelUpsert:
		operation = protocol.FaceOperationModelUpsert
		cmd, _ := protocol.DecodePayload[protocol.FaceModelUpsert](&env)
		audit.TargetType, audit.TargetID = "llm_model", cmd.ID
		result, err = g.store.UpsertLLMModel(ctx, cmd, audit)
	case protocol.TypeFaceModelDelete:
		operation = protocol.FaceOperationModelDelete
		cmd, _ := protocol.DecodePayload[protocol.FaceModelDelete](&env)
		audit.TargetType, audit.TargetID = "llm_model", cmd.ID
		result, err = struct{}{}, g.store.DeleteLLMModel(ctx, cmd.ID, audit)
	case protocol.TypeFaceModelDefaultSet:
		operation = protocol.FaceOperationModelDefaultSet
		cmd, _ := protocol.DecodePayload[protocol.FaceModelDefaultSet](&env)
		audit.TargetType, audit.TargetID = "llm_model", cmd.ModelID
		result, err = g.store.SetDefaultLLMModel(ctx, cmd.ModelID, audit)
	case protocol.TypeFaceConversationSettingsSet:
		operation = protocol.FaceOperationConversationSettingsSet
		cmd, _ := protocol.DecodePayload[protocol.FaceConversationSettingsSet](&env)
		projects := g.connectionHasFeature(state, protocol.FaceFeatureProjects)
		if cmd.ProjectID != nil && !g.requireFeature(state, meta, protocol.FaceFeatureProjects) {
			return
		}
		audit.TargetType, audit.TargetID = "conversation", cmd.ConversationID
		var settings protocol.FaceConversationSettingsResult
		settings, err = g.conversations.SetModelSettings(ctx, cmd, audit)
		if !projects {
			settings.ProjectID = ""
		}
		result = settings
	}
	if err != nil {
		code, message := modelCommandError(err)
		g.sendError(state, meta, code, message, code == protocol.FaceErrorBusy)
		return
	}
	if g.sendAccepted(state, meta, operation, 0) {
		g.sendResult(state, meta, operation, result)
	}
}

func modelCommandError(err error) (protocol.FaceErrorCode, string) {
	switch {
	case errors.Is(err, conversation.ErrBusy):
		return protocol.FaceErrorBusy, "conversation is busy"
	case errors.Is(err, conversation.ErrNotFound):
		return protocol.FaceErrorConversationNotFound, "conversation not found"
	case errors.Is(err, store.ErrModelConflict):
		return protocol.FaceErrorConflict, err.Error()
	case errors.Is(err, store.ErrModelSettings):
		return protocol.FaceErrorInvalidRequest, err.Error()
	case errors.Is(err, sql.ErrNoRows):
		return protocol.FaceErrorInvalidRequest, "provider or model not found"
	default:
		return protocol.FaceErrorInternal, "model operation failed"
	}
}
