package store

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestArtifactStoreLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"conv", "other"} {
		if err := s.CreateSession(group.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	add := func(id, conv string, size int64) {
		t.Helper()
		a := ArtifactRecord{
			ID: id, Direction: protocol.ArtifactHandToFace, ConversationID: conv, PrincipalID: "face",
			RequestID: "req", RunID: "run", HandID: "hand", Filename: "report.png", Title: "Report",
			SourcePathDigest: strings.Repeat("a", 64), CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		}
		if err := s.CreateArtifactUpload(ctx, a); err != nil {
			t.Fatal(err)
		}
		if err := s.ReserveArtifactUpload(ctx, id, size, id+".blob"); err != nil {
			t.Fatal(err)
		}
	}
	usage := func(wantConv, wantTotal int64) {
		t.Helper()
		conv, total, err := s.ArtifactUsedBytes(ctx, "conv")
		if err != nil || conv != wantConv || total != wantTotal {
			t.Fatalf("usage = (%d, %d, %v), want (%d, %d, nil)", conv, total, err, wantConv, wantTotal)
		}
	}
	if _, err := s.GetArtifact(ctx, "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("get missing: %v", err)
	}
	if err := s.CreateArtifactUpload(ctx, ArtifactRecord{
		ID: "missing-conversation", Direction: protocol.ArtifactHandToFace, ConversationID: "missing", Filename: "report.png",
	}); !errors.Is(err, ErrArtifactTransition) {
		t.Fatalf("create in missing conversation: %v", err)
	}
	add("art_ready", "conv", 32)
	add("art_aborted", "other", 9)
	usage(32, 41)
	uploading, err := s.ListIncompleteArtifacts(ctx)
	if err != nil || len(uploading) != 2 {
		t.Fatalf("incomplete = %v, %v", uploading, err)
	}
	record, err := s.GetArtifact(ctx, "art_ready")
	if err != nil || record.Status != ArtifactUploading || record.SHA256 != "" {
		t.Fatalf("uploading record = %+v, %v", record, err)
	}
	digest := strings.Repeat("b", 64)
	commit := func(size int64) error {
		return s.CommitArtifactUpload(ctx, "art_ready", "image/png", digest, size, now.Add(time.Nanosecond))
	}
	if err := commit(33); !errors.Is(err, ErrArtifactTransition) {
		t.Fatalf("commit wrong size: %v", err)
	}
	if err := s.CommitArtifactUpload(ctx, "art_ready", "image/png", strings.Repeat("g", 64), 32, now); err == nil {
		t.Fatal("committed a malformed digest")
	}
	if err := commit(32); err != nil {
		t.Fatal(err)
	}
	if err := commit(32); !errors.Is(err, ErrArtifactTransition) {
		t.Fatalf("commit a second time: %v", err)
	}
	record, err = s.GetArtifact(ctx, "art_ready")
	ref := record.Ref()
	if err != nil || record.Status != protocol.ArtifactReady || !record.ReadyAt.Equal(now.Add(time.Nanosecond)) ||
		ref.SHA256 != digest || ref.RunID != "run" || ref.HandID != "hand" || ref.Filename != "report.png" || !ref.Previewable {
		t.Fatalf("ready record = %+v, %v", record, err)
	}
	if err := s.MarkArtifactFailed(ctx, "art_ready"); !errors.Is(err, ErrArtifactTransition) {
		t.Fatalf("fail ready artifact: %v", err)
	}
	if err := s.MarkArtifactFailed(ctx, "art_aborted"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkArtifactExpired(ctx, "art_ready", now); !errors.Is(err, ErrArtifactTransition) {
		t.Fatalf("expire unexpired artifact: %v", err)
	}
	if err := s.MarkArtifactDeleted(ctx, "art_ready", now); err != nil {
		t.Fatal(err)
	}
	usage(32, 41)
	reclaim, err := s.ListArtifactsForGC(ctx, now)
	if err != nil || len(reclaim) != 2 {
		t.Fatalf("GC candidates = %v, %v", reclaim, err)
	}
	for _, item := range reclaim {
		if err := s.ReleaseArtifactStorage(ctx, item.ID); err != nil {
			t.Fatal(err)
		}
	}
	usage(0, 0)
	record, err = s.GetArtifact(ctx, "art_ready")
	if err != nil || record.Status != protocol.ArtifactDeleted || record.StorageRelpath != "" ||
		!record.DeletedAt.Equal(now) || record.Ref() != ref {
		t.Fatalf("deleted record = %+v, %v", record, err)
	}
	reclaim, err = s.ListArtifactsForGC(ctx, now)
	if err != nil || len(reclaim) != 0 {
		t.Fatalf("GC after release = %v, %v", reclaim, err)
	}
}

func TestListArtifactsStableCursorAndExpiry(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(group.ID, "conv"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, item := range []struct {
		id, principal string
		offset        time.Duration
	}{
		{"art_a", "face", 0}, {"art_b", "face", 0}, {"art_c", "face", time.Nanosecond}, {"art_d", "other-face", time.Second},
	} {
		created := now.Add(item.offset)
		if err := s.CreateArtifactUpload(ctx, ArtifactRecord{
			ID: item.id, Direction: protocol.ArtifactHandToFace, ConversationID: "conv", PrincipalID: item.principal,
			Filename: "x", CreatedAt: created, ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.ReserveArtifactUpload(ctx, item.id, 0, item.id+".blob"); err != nil {
			t.Fatal(err)
		}
		if err := s.CommitArtifactUpload(ctx, item.id, "application/octet-stream", strings.Repeat("c", 64), 0, created); err != nil {
			t.Fatal(err)
		}
	}
	rows, cursor, err := s.ListArtifacts(ctx, "conv", "face", "", 2, now)
	if err != nil || len(rows) != 2 || rows[0].ID != "art_c" || rows[1].ID != "art_b" || cursor != "art_b" {
		t.Fatalf("page = %v, %q, %v", rows, cursor, err)
	}
	if err := s.MarkArtifactDeleted(ctx, cursor, now); err != nil {
		t.Fatal(err)
	}
	rows, next, err := s.ListArtifacts(ctx, "conv", "face", cursor, 2, now)
	if err != nil || len(rows) != 1 || rows[0].ID != "art_a" || next != "" {
		t.Fatalf("second page = %v, %q, %v", rows, next, err)
	}
	if _, _, err := s.ListArtifacts(ctx, "conv", "other-face", cursor, 2, now); !errors.Is(err, ErrArtifactCursor) {
		t.Fatalf("cross-principal cursor = %v", err)
	}
	if _, _, err := s.ListArtifacts(ctx, "other", "face", cursor, 2, now); !errors.Is(err, ErrArtifactCursor) {
		t.Fatalf("cross-conversation cursor = %v", err)
	}
	expiry := now.Add(time.Hour)
	rows, _, err = s.ListArtifacts(ctx, "conv", "face", "", 2, expiry)
	if err != nil || len(rows) != 0 {
		t.Fatalf("page at expiry = %v, %v", rows, err)
	}
	if err := s.MarkArtifactExpired(ctx, "art_a", expiry); err != nil {
		t.Fatal(err)
	}
	expired, err := s.GetArtifact(ctx, "art_a")
	if err != nil || expired.Status != protocol.ArtifactExpired {
		t.Fatalf("expired artifact = %+v, %v", expired, err)
	}
}
