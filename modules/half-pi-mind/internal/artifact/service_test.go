package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func newArtifactService(t *testing.T, opts Options) (*Service, *store.Store, string) {
	t.Helper()
	db, err := store.New(filepath.Join(t.TempDir(), "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, conv := range []string{"conv", "other"} {
		if err := db.CreateSession(group.ID, conv); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "artifacts")
	svc, err := New(t.Context(), db, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc, db, dir
}

func TestArtifactLocalPublicationAndGC(t *testing.T) {
	var events []protocol.ArtifactRef
	var svc *Service
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1, OnReady: func(ref protocol.ArtifactRef) {
		record, err := svc.Get(t.Context(), ref.ArtifactID)
		if err != nil || record.Status != protocol.ArtifactReady {
			t.Fatalf("on ready before store commit: %+v (%v)", record, err)
		}
		events = append(events, ref)
	}})
	workDir := t.TempDir()
	data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 1024)...)
	if err := os.WriteFile(filepath.Join(workDir, "chart.png"), data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	binding := Binding{ConversationID: "conv", PrincipalID: "face", RequestID: "req", Path: "chart.png", Title: "Chart"}
	receipt, err := svc.PublishLocal(ctx, binding, workDir)
	if err != nil {
		t.Fatal(err)
	}
	if !validStorageID(receipt.ArtifactID) || receipt.MediaType != "image/png" || receipt.Filename != "chart.png" ||
		receipt.SHA256 != newCommit(data).SHA256 || receipt.SizeBytes != int64(len(data)) {
		t.Fatalf("receipt = %+v", receipt)
	}
	file, record, err := svc.Open(ctx, receipt.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := io.ReadAll(file)
	file.Close()
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("stored artifact bytes = %d, %v", len(stored), err)
	}
	if len(events) != 1 || events[0] != record.Ref() || !events[0].Previewable ||
		record.SourcePathDigest != newCommit([]byte(binding.Path)).SHA256 || record.RequestID != "req" ||
		record.ExpiresAt.Sub(record.CreatedAt) != DefaultTTL || record.StorageRelpath != blobPath(receipt.ArtifactID) {
		t.Fatalf("record = %+v, events = %+v", record, events)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(blobPath(record.ID)))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(tempPath(record.ID)))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary file survived commit: %v", err)
	}
	page, err := svc.List(ctx, binding.ConversationID, binding.PrincipalID, "", 0)
	if err != nil || len(page.Artifacts) != 1 || page.Artifacts[0] != record.Ref() {
		t.Fatalf("page = %+v (%v)", page, err)
	}
	page, err = svc.List(ctx, binding.ConversationID, "other-face", "", 0)
	if err != nil || page.Artifacts == nil || len(page.Artifacts) != 0 {
		t.Fatalf("cross-principal page = %+v (%v)", page, err)
	}
	download, _, err := svc.Open(ctx, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer download.Close()
	for range 2 {
		if err := svc.Delete(ctx, record.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := svc.Open(ctx, record.ID); !errors.Is(err, ErrGone) {
		t.Fatalf("open after delete: %v", err)
	}
	if err := svc.Collect(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ArtifactUsedBytes(ctx, binding.ConversationID); err != nil || total != int64(len(data)) {
		t.Fatalf("active download released disk usage = %d, %v", total, err)
	}
	if err := download.Close(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Collect(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	verifyRemoved(t, db, dir, record.ID, protocol.ArtifactDeleted)
	if _, total, err := db.ArtifactUsedBytes(ctx, binding.ConversationID); err != nil || total != 0 {
		t.Fatalf("usage after deletion = %d, %v", total, err)
	}
	receipt, err = svc.PublishLocal(ctx, binding, workDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Collect(ctx, time.Now().Add(DefaultTTL)); err != nil {
		t.Fatal(err)
	}
	verifyRemoved(t, db, dir, receipt.ArtifactID, protocol.ArtifactExpired)
}

func TestArtifactPeriodicGC(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: 5 * time.Millisecond})
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "table.csv"), []byte("a,b\n"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := svc.PublishLocal(t.Context(), Binding{ConversationID: "conv", PrincipalID: "face", Path: "table.csv"}, workDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(t.Context(), receipt.ArtifactID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		record, err := db.GetArtifact(ctx, receipt.ArtifactID)
		if err != nil {
			t.Fatal(err)
		}
		if record.StorageRelpath == "" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("periodic GC did not reclaim deleted bytes")
		case <-ticker.C:
		}
	}
	verifyRemoved(t, db, dir, receipt.ArtifactID, protocol.ArtifactDeleted)
}

func TestArtifactStartupRecovery(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1})
	svc.Close()
	ctx := t.Context()
	now := time.Now()
	id := "art_" + strings.Repeat("a", 32)
	bucket := filepath.Join(dir, "aa")
	if err := os.Mkdir(bucket, 0700); err != nil {
		t.Fatal(err)
	}
	for _, relpath := range []string{tempPath(id), blobPath(id), ".tmp/untracked.part"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(relpath)), []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.CreateArtifactUpload(ctx, store.ArtifactRecord{
		ID: id, Direction: protocol.ArtifactHandToFace, ConversationID: "conv", PrincipalID: "face",
		Filename: "interrupted.csv", CreatedAt: now, ExpiresAt: now.Add(DefaultTTL),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReserveArtifactUpload(ctx, id, 13, blobPath(id)); err != nil {
		t.Fatal(err)
	}
	recovered, err := New(ctx, db, dir, Options{GCInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(recovered.Close)
	verifyRemoved(t, db, dir, id, store.ArtifactFailed)
	if entries, err := os.ReadDir(filepath.Join(dir, tempDir)); err != nil || len(entries) != 0 {
		t.Fatalf("startup left temporary data = %v, %v", entries, err)
	}
	if _, err := recovered.Get(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed upload publicly visible: %v", err)
	}
}

func TestArtifactMIMEWhitelist(t *testing.T) {
	for _, item := range []struct {
		name, sample, want string
	}{
		{"chart.PNG", "\x89PNG\r\n\x1a\n", "image/png"},
		{"photo.jpg", "\xff\xd8\xff", "image/jpeg"},
		{"animation.gif", "GIF89a", "image/gif"},
		{"photo.webp", "RIFF0000WEBPVP8 ", "image/webp"},
		{"drawing.svg", "<svg/>", "application/octet-stream"},
		{"disguised.png", "<html><script>alert(1)</script>", "application/octet-stream"},
		{"masked.jpg", "\x89PNG\r\n\x1a\n", "application/octet-stream"},
		{"masked.html", "\x89PNG\r\n\x1a\n", "application/octet-stream"},
		{"data.csv", "a,b\n1,2\n", "text/csv"},
		{"data.tsv", "a\tb\n1\t2\n", "text/tab-separated-values"},
		{"masked.csv", "<html><script>alert(1)</script>", "application/octet-stream"},
		{"report.pdf", "%PDF-1.7", "application/pdf"},
		{"doc.typ", "#set page(paper: \"a4\")\n= 标题\n", "text/plain"},
		{"main.rs", "fn main() { println!(\"hi\"); }\n", "text/plain"},
		{"Makefile", "all:\n\tgo test ./...\n", "text/plain"},
		{"config.json", "{\"ok\":true}\n", "text/plain"},
		{"page.html", "plain text with html extension\n", "application/octet-stream"},
		{"icon.svg", "plain text with svg extension\n", "application/octet-stream"},
		{"app.js", "console.log('hi');\n", "application/octet-stream"},
		{"mod.mjs", "export const x = 1;\n", "application/octet-stream"},
		{"binary.typ", "hello\x00world", "application/octet-stream"},
		{"ctrl.txt", "hello\x01world", "application/octet-stream"},
		{"invalid_utf8.typ", "hello \xff\xfe", "application/octet-stream"},
		{"truncated_utf8_512.typ", strings.Repeat("a", 510) + "中"[:2], "text/plain"},
	} {
		t.Run(item.name, func(t *testing.T) {
			if actual := detectMediaType(item.name, []byte(item.sample)); actual != item.want {
				t.Fatalf("MIME = %q, want %q", actual, item.want)
			}
		})
	}
}

func newCommit(data []byte) handgrpc.ArtifactUploadCommit {
	digest := sha256.Sum256(data)
	return handgrpc.ArtifactUploadCommit{TotalBytes: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}
}

func verifyRemoved(t *testing.T, db *store.Store, dir, id string, want protocol.ArtifactStatus) {
	t.Helper()
	row, err := db.GetArtifact(context.Background(), id)
	if err != nil || row.Status != want || row.StorageRelpath != "" {
		t.Fatalf("collected record = %+v, %v, want %q and blank path", row, err, want)
	}
	for _, name := range []string{tempPath(id), blobPath(id)} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("collected file %s remains: %v", name, err)
		}
	}
}
