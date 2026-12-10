package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type upload struct {
	service      *Service
	key          string
	record       store.ArtifactRecord
	maxBytes     int64
	beforeCommit func(context.Context) error
	ctx          context.Context
	cancel       context.CancelFunc
	stopClose    func() bool
	stopCancel   func() bool
	done         chan struct{}

	mu        sync.Mutex
	file      *os.File
	digest    hash.Hash
	sample    [512]byte
	written   int64
	committed bool
	closed    bool
}

func (s *Service) beginLocked(ctx context.Context, key string, a store.ArtifactRecord, size, maxBytes int64, beforeCommit func(context.Context) error) (*upload, store.ArtifactRecord, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, a, err
	}
	if err := ctx.Err(); err != nil {
		return nil, a, err
	}
	handUploads := 0
	for _, active := range s.active {
		if a.Direction == protocol.ArtifactHandToFace && active.record.HandID == a.HandID {
			handUploads++
		}
	}
	if handUploads >= maxHandUploads {
		return nil, a, status.Error(codes.ResourceExhausted, "too many simultaneous artifact uploads")
	}
	if err := s.checkQuota(ctx, a.ConversationID, size); err != nil {
		if errors.Is(err, ErrQuotaExceeded) && a.Direction == protocol.ArtifactHandToFace {
			err = status.Error(codes.ResourceExhausted, err.Error())
		}
		return nil, a, err
	}
	relpath := blobPath(a.ID)
	if err := s.store.ReserveArtifactUpload(ctx, a.ID, size, relpath); err != nil {
		return nil, a, err
	}
	a.StorageRelpath = relpath
	a.SizeBytes = size
	file, err := s.root.OpenFile(tempPath(a.ID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, a, err
	}
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return nil, a, err
	}
	lifetime, cancel := context.WithTimeout(ctx, TransferTicketTTL)
	u := &upload{
		service: s, key: key, record: a, beforeCommit: beforeCommit, maxBytes: maxBytes,
		ctx: lifetime, cancel: cancel, file: file, digest: sha256.New(), done: make(chan struct{}),
	}
	s.active[key] = u
	s.workers.Add(1)
	u.mu.Lock()
	u.stopCancel = context.AfterFunc(s.ctx, cancel)
	u.stopClose = context.AfterFunc(lifetime, func() { _ = u.Close() })
	u.mu.Unlock()
	return u, a, nil
}

func validateUploadRun(validate func() bool) func(context.Context) error {
	if validate == nil {
		return nil
	}
	return func(context.Context) error {
		if !validate() {
			return status.Error(codes.PermissionDenied, "artifact upload run is no longer active")
		}
		return nil
	}
}

// 调用者须持有 s.mu，直到将新增配额写入数据库。
func (s *Service) checkQuota(ctx context.Context, conversationID string, additional int64) error {
	conversation, total, err := s.store.ArtifactUsedBytes(ctx, conversationID)
	if err != nil {
		return err
	}
	if additional > s.opts.MaxConversationBytes-conversation || additional > s.opts.MaxTotalBytes-total {
		return ErrQuotaExceeded
	}
	return nil
}

func (u *upload) growReservation(additional int64) error {
	if additional > u.maxBytes-u.record.SizeBytes {
		return ErrQuotaExceeded
	}
	s := u.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkQuota(u.ctx, u.record.ConversationID, additional); err != nil {
		return err
	}
	size := u.record.SizeBytes + additional
	if err := s.store.GrowFaceArtifactUpload(u.ctx, u.record.ID, u.record.SizeBytes, size); err != nil {
		return err
	}
	u.record.SizeBytes = size
	return nil
}

func (u *upload) MaxBytes() int64 {
	return u.maxBytes
}

func (u *upload) Write(data []byte) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	if u.closed || u.committed {
		return 0, os.ErrClosed
	}
	if int64(len(data)) > u.record.SizeBytes-u.written {
		if u.record.Direction != protocol.ArtifactFaceToHand {
			return 0, status.Error(codes.ResourceExhausted, "artifact exceeds declared size")
		}
		if err := u.growReservation(int64(len(data)) - (u.record.SizeBytes - u.written)); err != nil {
			return 0, err
		}
	}
	n, err := u.file.Write(data)
	if u.written < int64(len(u.sample)) {
		copy(u.sample[u.written:], data[:n])
	}
	_, _ = u.digest.Write(data[:n])
	u.written += int64(n)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (u *upload) Commit(ctx context.Context, commit handgrpc.ArtifactUploadCommit) (handgrpc.ArtifactUploadResult, error) {
	a, err := u.finish(ctx, &commit)
	if err != nil {
		return handgrpc.ArtifactUploadResult{}, err
	}
	return handgrpc.ArtifactUploadResult{ArtifactID: a.ID, SizeBytes: a.SizeBytes, SHA256: a.SHA256, MediaType: a.MediaType}, nil
}

func (u *upload) finish(ctx context.Context, commit *handgrpc.ArtifactUploadCommit) (store.ArtifactRecord, error) {
	u.mu.Lock()
	a, err := u.commit(ctx, commit)
	u.mu.Unlock()
	if err == nil && u.service.opts.OnReady != nil {
		u.service.opts.OnReady(a.Ref())
	}
	return a, err
}

func (u *upload) commit(ctx context.Context, commit *handgrpc.ArtifactUploadCommit) (store.ArtifactRecord, error) {
	a := u.record
	if err := u.ctx.Err(); err != nil {
		return a, err
	}
	if u.closed || u.committed {
		return a, os.ErrClosed
	}
	digest := hex.EncodeToString(u.digest.Sum(nil))
	if u.written != a.SizeBytes || commit != nil && (commit.TotalBytes != u.written || commit.SHA256 != digest) {
		return a, status.Error(codes.InvalidArgument, "artifact upload size or digest does not match")
	}
	if err := u.file.Sync(); err != nil {
		return a, err
	}
	if err := u.file.Close(); err != nil {
		return a, err
	}
	bucket := path.Dir(a.StorageRelpath)
	s := u.service
	if err := s.privateDir(bucket); err != nil {
		return a, err
	}
	if err := s.root.Rename(tempPath(a.ID), a.StorageRelpath); err != nil {
		return a, err
	}
	for _, dir := range []string{bucket, tempDir, "."} {
		if err := syncDirectory(s.root, dir); err != nil {
			return a, err
		}
	}
	if err := ctx.Err(); err != nil {
		return a, err
	}
	if err := u.ctx.Err(); err != nil {
		return a, err
	}
	if u.beforeCommit != nil {
		if err := u.beforeCommit(u.ctx); err != nil {
			return a, err
		}
	}
	if err := u.ctx.Err(); err != nil {
		return a, err
	}
	a.Status = protocol.ArtifactReady
	a.MediaType = detectMediaType(a.Filename, u.sample[:min(u.written, int64(len(u.sample)))])
	a.SHA256 = digest
	a.ReadyAt = time.Now().UTC()
	// 一旦进入提交点，确定数据库写入结果后再决定是否删除文件。
	commitCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if err := s.store.CommitArtifactUpload(commitCtx, a.ID, a.MediaType, a.SHA256, a.SizeBytes, a.ReadyAt); err != nil {
		return a, err
	}
	u.committed = true
	return a, nil
}

func (u *upload) Close() error {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		<-u.done
		return nil
	}
	u.closed = true
	u.stopClose()
	u.stopCancel()
	u.cancel()
	err := u.file.Close()
	if errors.Is(err, os.ErrClosed) {
		err = nil
	}
	committed := u.committed
	u.mu.Unlock()

	s := u.service
	if !committed {
		err = errors.Join(err, s.failUpload(u.record))
	}
	s.mu.Lock()
	delete(s.active, u.key)
	s.mu.Unlock()
	close(u.done)
	s.workers.Done()
	s.reportCleanupError(err)
	return err
}
