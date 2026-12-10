package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

// PublishLocal 流式发布 Mind 工作区文件，复用远程上传的配额、摘要和提交校验。
func (s *Service) PublishLocal(ctx context.Context, binding Binding, workDir string) (executor.ArtifactPublication, error) {
	var publication executor.ArtifactPublication
	if binding.HandID != "" || binding.SessionID != "" {
		return publication, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return publication, err
	}
	file, info, err := tools.OpenArtifactSource(workDir, binding.Path)
	if err != nil {
		return publication, err
	}
	defer file.Close()
	if info.Size() < 0 || info.Size() > s.MaxFileBytes() {
		return publication, errors.New("artifact exceeds upload limit")
	}
	u, err := s.beginLocal(ctx, binding, info.Size())
	if err != nil {
		return publication, err
	}
	defer u.Close()
	stop := context.AfterFunc(u.ctx, func() { _ = file.Close() })
	defer stop()
	digest := sha256.New()
	total, err := io.Copy(io.MultiWriter(u, digest), io.LimitReader(file, info.Size()+1))
	if err != nil || total != info.Size() {
		if canceled := u.ctx.Err(); canceled != nil {
			return publication, canceled
		}
		return publication, errors.New("could not read approved artifact at its declared size")
	}
	result, err := u.Commit(ctx, handgrpc.ArtifactUploadCommit{TotalBytes: total, SHA256: hex.EncodeToString(digest.Sum(nil))})
	if err != nil {
		s.reportCleanupError(err)
		return publication, safeLocalError(err)
	}
	return executor.ArtifactPublication{
		ArtifactID: result.ArtifactID, Filename: u.record.Filename, MediaType: result.MediaType,
		SizeBytes: result.SizeBytes, SHA256: result.SHA256,
	}, nil
}

func (s *Service) beginLocal(ctx context.Context, binding Binding, size int64) (*upload, error) {
	s.mu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	a, err := s.createRecord(ctx, binding)
	if err != nil {
		s.mu.Unlock()
		s.reportCleanupError(err)
		return nil, safeLocalError(err)
	}
	u, reserved, err := s.beginLocked(ctx, a.ID, a, size, s.MaxFileBytes(), validateUploadRun(binding.Validate))
	s.mu.Unlock()
	if err != nil {
		s.reportCleanupError(errors.Join(err, s.failUpload(reserved)))
		return nil, safeLocalError(err)
	}
	return u, nil
}

func safeLocalError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrInvalid) {
		return err
	}
	if code := status.Code(err); code == codes.ResourceExhausted || code == codes.PermissionDenied {
		return errors.New(status.Convert(err).Message())
	}
	return errors.New("could not store artifact")
}
