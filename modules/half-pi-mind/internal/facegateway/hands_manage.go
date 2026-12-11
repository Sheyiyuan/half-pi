package facegateway

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
)

func (g *Gateway) handleHandManageCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	meta := decodeMeta(env.Payload)
	if !g.requireFeature(state, meta, protocol.FaceFeatureHandsManage) {
		return
	}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeHandsManage) {
		return
	}
	svc := g.managementService()
	if svc == nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "Hand management is unavailable", false)
		return
	}

	switch env.Type {
	case protocol.TypeFaceHandCredentialList:
		creds, err := svc.ListHands()
		if err != nil {
			code, msg := handManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		summaries := make([]protocol.FaceHandCredentialSummary, 0, len(creds))
		for _, cred := range creds {
			summaries = append(summaries, protocol.FaceHandCredentialSummary{
				ID:        cred.ID,
				Label:     cred.Label,
				CreatedAt: cred.CreatedAt.UTC().Format(time.RFC3339),
				Connected: g.hub.PeerByType(hub.PeerHand, cred.Label) != nil,
			})
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationHandCredentialList, 0) {
			g.sendResult(state, meta, protocol.FaceOperationHandCredentialList, protocol.FaceHandCredentialListResult{
				Credentials: summaries,
				HandURL:     svc.HandURL(),
			})
		}

	case protocol.TypeFaceHandAdd:
		request, _ := protocol.DecodePayload[protocol.FaceHandAdd](&env)
		label := strings.TrimSpace(request.Label)
		if label == "" {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "Hand label is required", false)
			return
		}
		reqMeta := management.RequestMeta{
			RequestID: request.RequestID,
			Source:    management.SourceFace,
			Actor:     identity.Label,
		}
		created, err := svc.AddHand(reqMeta, label)
		if err != nil {
			code, msg := handManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationHandAdd, 0) {
			g.sendResult(state, meta, protocol.FaceOperationHandAdd, protocol.FaceHandAddResult{
				ID:             created.ID,
				Label:          created.Label,
				Token:          created.Token,
				ApplicationKey: created.ApplicationKey,
				CreatedAt:      created.CreatedAt.UTC().Format(time.RFC3339),
				HandURL:        svc.HandURL(),
			})
		}

	case protocol.TypeFaceHandRemove:
		request, _ := protocol.DecodePayload[protocol.FaceHandRemove](&env)
		var selector, value string
		if request.ID > 0 {
			selector = "id"
			value = strconv.FormatInt(request.ID, 10)
		} else if label := strings.TrimSpace(request.Label); label != "" {
			selector = "label"
			value = label
		} else {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "Hand id or label is required", false)
			return
		}
		reqMeta := management.RequestMeta{
			RequestID: request.RequestID,
			Source:    management.SourceFace,
			Actor:     identity.Label,
		}
		removed, err := svc.RemoveHand(reqMeta, selector, value)
		if err != nil {
			code, msg := handManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationHandRemove, 0) {
			g.sendResult(state, meta, protocol.FaceOperationHandRemove, protocol.FaceHandRemoveResult{
				ID:           removed.ID,
				Label:        removed.Label,
				Disconnected: removed.Disconnected,
			})
		}
	}
}

func handManageError(err error) (protocol.FaceErrorCode, string) {
	var mgmtErr *management.Error
	if errors.As(err, &mgmtErr) {
		switch mgmtErr.Code {
		case "invalid_argument":
			return protocol.FaceErrorInvalidRequest, mgmtErr.Error()
		case "conflict":
			return protocol.FaceErrorConflict, mgmtErr.Error()
		case "not_found":
			return protocol.FaceErrorHandNotFound, mgmtErr.Error()
		}
	}
	return protocol.FaceErrorInternal, "Hand management operation failed"
}
