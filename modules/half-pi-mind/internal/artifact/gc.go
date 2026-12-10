package artifact

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func (s *Service) recover(ctx context.Context) error {
	if err := s.privateDir(tempDir); err != nil {
		return err
	}
	entries, err := fs.ReadDir(s.root.FS(), tempDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := s.root.RemoveAll(path.Join(tempDir, entry.Name())); err != nil {
			return err
		}
	}
	if err := syncDirectory(s.root, tempDir); err != nil {
		return err
	}
	incomplete, err := s.store.ListIncompleteArtifacts(ctx)
	if err != nil {
		return err
	}
	for _, a := range incomplete {
		if err := s.failUpload(a); err != nil {
			return err
		}
	}
	return s.Collect(ctx, time.Now())
}

func (s *Service) runGC() {
	ticker := time.NewTicker(s.opts.GCInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.reportCleanupError(s.Collect(s.ctx, now))
		}
	}
}

// Collect 回收过期票据和需要删除的磁盘文件。文件删除失败时保留配额占用以便重试。
func (s *Service) Collect(ctx context.Context, now time.Time) error {
	var problems error
	for _, a := range s.takeExpiredTickets(now) {
		problems = errors.Join(problems, s.failUpload(a))
	}
	records, err := s.store.ListArtifactsForGC(ctx, now)
	if err != nil {
		return errors.Join(problems, err)
	}
	for _, a := range records {
		if a.Status == protocol.ArtifactReady {
			if err := s.store.MarkArtifactExpired(ctx, a.ID, now); err != nil {
				if !errors.Is(err, store.ErrArtifactTransition) {
					problems = errors.Join(problems, err)
				}
				continue
			}
		}
		s.readersMu.Lock()
		active := s.readers[a.ID] != 0
		s.readersMu.Unlock()
		if !active {
			problems = errors.Join(problems, s.removeStorage(ctx, a))
		}
	}
	return problems
}

func (s *Service) takeExpiredTickets(now time.Time) []store.ArtifactRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var records []store.ArtifactRecord
	for token, g := range s.tickets {
		if s.ctx.Err() != nil || !g.ticket.ExpiresAt.After(now) {
			records = append(records, g.record)
			delete(s.tickets, token)
		}
	}
	for token, g := range s.downloadTickets {
		if s.ctx.Err() != nil || !g.ticket.ExpiresAt.After(now) {
			delete(s.downloadTickets, token)
		}
	}
	return records
}

func (s *Service) failUpload(a store.ArtifactRecord) error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if err := s.store.MarkArtifactFailed(ctx, a.ID); err != nil {
		return err
	}
	return s.removeStorage(ctx, a)
}

func (s *Service) removeStorage(ctx context.Context, a store.ArtifactRecord) error {
	if a.StorageRelpath == "" {
		return nil
	}
	if !validStorageID(a.ID) || a.StorageRelpath != blobPath(a.ID) {
		return errors.New("invalid artifact storage path during cleanup")
	}
	for _, name := range []string{tempPath(a.ID), a.StorageRelpath} {
		err := s.root.Remove(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove artifact data: %w", err)
		}
		// 重试时也同步目录，确保上次已删除但同步失败的路径不会在崩溃后复现。
		if err := syncDirectory(s.root, path.Dir(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("sync artifact directory after cleanup: %w", err)
		}
	}
	return s.store.ReleaseArtifactStorage(ctx, a.ID)
}

func (s *Service) reportCleanupError(err error) {
	if err != nil && !errors.Is(err, context.Canceled) && s.opts.OnGCError != nil {
		s.opts.OnGCError(err)
	}
}
