package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

// UploadFromFace 保存 Face 上传的字节，并将产物归属指定会话和主体。
func (s *Service) UploadFromFace(ctx context.Context, conversationID, principalID, filename string, body io.Reader) (protocol.ArtifactRef, error) {
	return s.UploadFromFaceAuthorized(ctx, conversationID, principalID, filename, body, nil)
}

// UploadFromFaceAuthorized 在发布产物前再次运行调用方提供的授权检查。
func (s *Service) UploadFromFaceAuthorized(ctx context.Context, conversationID, principalID, filename string, body io.Reader, authorize func(context.Context) error) (protocol.ArtifactRef, error) {
	if conversationID == "" || principalID == "" || strings.TrimSpace(filename) == "" || body == nil {
		return protocol.ArtifactRef{}, ErrInvalid
	}
	filename = strings.Map(func(char rune) rune {
		if unicode.IsControl(char) {
			return -1
		}
		return char
	}, filename)
	a := store.ArtifactRecord{
		Direction: protocol.ArtifactFaceToHand, ConversationID: conversationID, PrincipalID: principalID,
		Filename: tools.ArtifactFilename(filename, ""),
	}
	u, err := s.beginFaceUpload(ctx, a, authorize)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	defer u.Close()
	if _, err := io.CopyBuffer(u, body, make([]byte, 256<<10)); err != nil {
		if errors.Is(err, store.ErrArtifactTransition) {
			return protocol.ArtifactRef{}, ErrNotFound
		}
		return protocol.ArtifactRef{}, fmt.Errorf("copy Face artifact upload: %w", err)
	}
	a, err = u.finish(ctx, nil)
	if errors.Is(err, store.ErrArtifactTransition) {
		return protocol.ArtifactRef{}, ErrNotFound
	}
	if err != nil {
		return protocol.ArtifactRef{}, fmt.Errorf("commit Face artifact upload: %w", err)
	}
	return a.Ref(), nil
}

func (s *Service) beginFaceUpload(ctx context.Context, a store.ArtifactRecord, authorize func(context.Context) error) (*upload, error) {
	s.mu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	a, err := s.createUpload(ctx, a)
	if err != nil {
		s.mu.Unlock()
		if errors.Is(err, store.ErrArtifactTransition) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	// HTTP multipart 不一定携带文件大小，流式写入前逐块预留磁盘配额。
	u, reserved, err := s.beginLocked(ctx, a.ID, a, 0, s.MaxFileBytes(), authorize)
	s.mu.Unlock()
	if err != nil {
		s.reportCleanupError(s.failUpload(reserved))
		return nil, err
	}
	return u, nil
}
