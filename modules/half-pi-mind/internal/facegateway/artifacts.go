package facegateway

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
)

var (
	// ErrArtifactUnauthenticated 表示产物请求的 Face 凭据无效。
	ErrArtifactUnauthenticated = errors.New("Face credential is not authorized")
	// ErrArtifactForbidden 表示 Face 缺少产物操作需要的权限。
	ErrArtifactForbidden = errors.New("Face artifact scope is required")
)

func (g *Gateway) authenticateArtifactUpload(label, token, key string) (protocol.FaceIdentity, error) {
	identity, err := g.AuthenticateHTTP(label, token, key)
	if err != nil {
		return protocol.FaceIdentity{}, ErrArtifactUnauthenticated
	}
	if !hasScope(identity, protocol.FaceScopeChat) || !hasScope(identity, protocol.FaceScopeSessionsWrite) {
		return protocol.FaceIdentity{}, ErrArtifactForbidden
	}
	return identity, nil
}

// ArtifactUploadLimit 验证上传权限后返回当前服务的文件大小上限。
func (g *Gateway) ArtifactUploadLimit(label, token, key string) (int64, error) {
	if _, err := g.authenticateArtifactUpload(label, token, key); err != nil {
		return 0, err
	}
	if g.artifacts == nil {
		return 0, errors.New("artifact service is unavailable")
	}
	return g.artifacts.MaxFileBytes(), nil
}

// UploadArtifact 验证当前 Face 和会话归属后流式保存上传文件。
func (g *Gateway) UploadArtifact(ctx context.Context, label, token, key, conversationID, filename string, body io.Reader) (protocol.ArtifactRef, error) {
	identity, err := g.authenticateArtifactUpload(label, token, key)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	if g.artifacts == nil {
		return protocol.ArtifactRef{}, errors.New("artifact service is unavailable")
	}
	if conversationID == "" || filename == "" {
		return protocol.ArtifactRef{}, artifact.ErrInvalid
	}
	checkConversation := func() error {
		visible, err := g.conversationVisible(conversationID)
		if err != nil {
			return err
		}
		if !visible {
			return artifact.ErrNotFound
		}
		return nil
	}
	if err := checkConversation(); err != nil {
		return protocol.ArtifactRef{}, err
	}
	return g.artifacts.UploadFromFaceAuthorized(ctx, conversationID, identity.ID, filename, body, func(context.Context) error {
		current, err := g.authenticateArtifactUpload(label, token, key)
		if err != nil {
			return err
		}
		if current.ID != identity.ID {
			return ErrArtifactUnauthenticated
		}
		return checkConversation()
	})
}

func (g *Gateway) handleArtifactCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	meta := decodeMeta(env.Payload)
	if !g.requireFeature(state, meta, protocol.FaceFeatureArtifacts) ||
		!g.requireScope(state, identity, meta, protocol.FaceArtifactScope) || !g.requireConversation(state, meta) {
		return
	}
	if g.artifacts == nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "artifact service is unavailable", true)
		return
	}
	if env.Type == protocol.TypeFaceArtifactList {
		request, _ := protocol.DecodePayload[protocol.FaceArtifactList](&env)
		const operation = protocol.FaceOperationArtifactList
		if !g.sendAccepted(state, meta, operation, 0) {
			return
		}
		page, err := g.artifacts.List(state.ctx, request.ConversationID, identity.ID, request.Cursor, request.Limit)
		if err != nil {
			g.sendArtifactFailure(state, meta, err)
			return
		}
		g.sendResult(state, meta, operation, page)
		return
	}

	request, _ := protocol.DecodePayload[protocol.FaceArtifactGet](&env)
	operation := protocol.FaceOperationArtifactGet
	if env.Type == protocol.TypeFaceArtifactDelete {
		operation = protocol.FaceOperationArtifactDelete
	}
	if !g.sendAccepted(state, meta, operation, 0) {
		return
	}
	record, err := g.artifacts.Get(state.ctx, request.ArtifactID)
	if err == nil && (record.PrincipalID != identity.ID || record.ConversationID != request.ConversationID) {
		err = artifact.ErrNotFound
	}
	if err != nil {
		g.sendArtifactFailure(state, meta, err)
		return
	}
	if operation == protocol.FaceOperationArtifactGet {
		g.sendResult(state, meta, operation, protocol.FaceArtifactGetResult{Artifact: record.Ref(), Status: record.Status})
		return
	}
	if err := g.artifacts.Delete(state.ctx, record.ID); err != nil {
		g.sendArtifactFailure(state, meta, err)
		return
	}
	g.sendResult(state, meta, operation, protocol.FaceArtifactDeleteResult{ArtifactID: record.ID, Status: protocol.ArtifactDeleted})
}

func (g *Gateway) sendArtifactFailure(state *connection, meta protocol.FaceCommandMeta, err error) {
	code, message := protocol.FaceErrorInternal, "artifact operation failed"
	switch {
	case errors.Is(err, artifact.ErrInvalid):
		code, message = protocol.FaceErrorInvalidRequest, "invalid artifact request"
	case errors.Is(err, artifact.ErrNotFound), errors.Is(err, artifact.ErrGone):
		code, message = protocol.FaceErrorArtifactNotFound, "artifact was not found"
	}
	g.sendCommandFailure(state, meta, err, code, message)
}

// OpenArtifact 验证当前 Face 凭据、权限与产物归属后打开可下载文件。
func (g *Gateway) OpenArtifact(ctx context.Context, label, token, key, artifactID string) (io.ReadSeekCloser, protocol.ArtifactRef, error) {
	identity, err := g.AuthenticateHTTP(label, token, key)
	if err != nil {
		return nil, protocol.ArtifactRef{}, ErrArtifactUnauthenticated
	}
	if !hasScope(identity, protocol.FaceArtifactScope) {
		return nil, protocol.ArtifactRef{}, ErrArtifactForbidden
	}
	if g.artifacts == nil {
		return nil, protocol.ArtifactRef{}, artifact.ErrNotFound
	}
	record, err := g.artifacts.Get(ctx, artifactID)
	if err != nil {
		return nil, protocol.ArtifactRef{}, err
	}
	if record.PrincipalID != identity.ID {
		return nil, protocol.ArtifactRef{}, artifact.ErrNotFound
	}
	visible, err := g.conversationVisible(record.ConversationID)
	if err != nil {
		return nil, protocol.ArtifactRef{}, err
	}
	if !visible {
		return nil, protocol.ArtifactRef{}, artifact.ErrNotFound
	}
	file, current, err := g.artifacts.Open(ctx, artifactID)
	if err != nil {
		return nil, protocol.ArtifactRef{}, err
	}
	return file, current.Ref(), nil
}

// PublishArtifactReady 向持有当前权限并订阅会话的所属 Face 发布提交事件。
func (g *Gateway) PublishArtifactReady(ref protocol.ArtifactRef) {
	if g.artifacts == nil {
		return
	}
	record, err := g.artifacts.Get(context.Background(), ref.ArtifactID)
	if err != nil || record.Status != protocol.ArtifactReady {
		return
	}
	if visible, err := g.conversationVisible(record.ConversationID); err != nil || !visible {
		return
	}
	g.publish(domainEvent{
		conversationID: record.ConversationID, requestID: record.RequestID, artifactPrincipalID: record.PrincipalID,
		typ: protocol.FaceEventArtifactReady, source: "artifact", message: "Artifact ready", data: record.Ref(),
	})
}

// 调用者须持有 state.mu；事件和工具块都应按当前凭据判断产物可见性。
func (g *Gateway) currentArtifactViewerLocked(state *connection, principalID string) bool {
	if _, negotiated := state.features[protocol.FaceFeatureArtifacts]; !negotiated ||
		principalID == "" || state.peer.PrincipalID != principalID || !hasScope(state.identity, protocol.FaceArtifactScope) {
		return false
	}
	identity, err := g.store.FaceIdentityByLabel(state.peer.ID)
	return err == nil && identity != nil && identity.ID == principalID && hasScope(*identity, protocol.FaceArtifactScope)
}

func containsArtifactResult(result *protocol.ToolOutputView) bool {
	return result != nil && slices.ContainsFunc(result.Blocks, func(block protocol.ToolResultBlock) bool {
		return block.Kind == protocol.ToolResultBlockArtifact
	})
}

// 产物引用使用独立的权限检查，摘要模式只保留获准的引用。
func projectArtifactResult(result *protocol.ToolOutputView, details, blocks bool, visible func(protocol.ToolResultBlock) bool) *protocol.ToolOutputView {
	if result == nil || (!details && visible == nil) {
		return nil
	}
	hasArtifact := containsArtifactResult(result)
	if details && blocks && !hasArtifact {
		return result
	}
	projected := *result
	projected.Blocks = nil
	if !details {
		projected.Stdout, projected.Stderr = "", ""
	}
	for _, block := range result.Blocks {
		if block.Kind == protocol.ToolResultBlockArtifact {
			if visible != nil && visible(block) {
				projected.Blocks = append(projected.Blocks, block)
			}
		} else if details && blocks {
			projected.Blocks = append(projected.Blocks, block)
		}
	}
	if len(projected.Blocks) == 0 && (!details || (hasArtifact && projected.Stdout == "" && projected.Stderr == "")) {
		return nil
	}
	return &projected
}
