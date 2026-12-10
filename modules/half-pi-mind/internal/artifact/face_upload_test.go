package artifact

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestUploadFromFaceCommitsOwnedMetadata(t *testing.T) {
	ctx := t.Context()
	var ready []protocol.ArtifactRef
	var svc *Service
	svc, _, dir := newArtifactService(t, Options{GCInterval: -1, OnReady: func(ref protocol.ArtifactRef) {
		a, err := svc.GetForConversation(ctx, "conv", "face", ref.ArtifactID)
		if err != nil || a.Ref() != ref {
			t.Fatalf("ready event before commit: %+v, %v", a, err)
		}
		ready = append(ready, ref)
	}})
	data := []byte("\x89PNG\r\n\x1a\n...")
	ref, err := svc.UploadFromFace(ctx, "conv", "face", "../folder\\chart\x01.png", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if !validStorageID(ref.ArtifactID) || ref.Direction != protocol.ArtifactFaceToHand || ref.ConversationID != "conv" ||
		ref.Filename != "chart.png" || ref.MediaType != "image/png" || !ref.Previewable ||
		ref.SizeBytes != int64(len(data)) || ref.SHA256 != newCommit(data).SHA256 ||
		len(ready) != 1 || ready[0] != ref {
		t.Fatalf("upload reference = %+v, ready events = %+v", ref, ready)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(blobPath(ref.ArtifactID)))); err != nil {
		t.Fatal(err)
	}
	assertNoArtifactTemps(t, dir)
	for _, owner := range [][2]string{{"other", "face"}, {"conv", "other-face"}} {
		if _, _, err := svc.OpenForConversation(ctx, owner[0], owner[1], ref.ArtifactID); !errors.Is(err, ErrNotFound) {
			t.Errorf("open for %q = %v", owner, err)
		}
	}
	file, record, err := svc.OpenForConversation(ctx, "conv", "face", ref.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(got, data) || record.Ref() != ref || record.PrincipalID != "face" || record.SourcePathDigest != "" {
		t.Fatalf("stored upload %q: %+v, %v", got, record, err)
	}
}

func TestUploadFromFaceQuotaAndRollback(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1, MaxFileBytes: 8, MaxConversationBytes: 10, MaxTotalBytes: 12})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, test := range []struct {
		conversation, data string
		want               error
	}{
		{"missing", "x", ErrNotFound},
		{"conv", "123456789", ErrQuotaExceeded},
		{"conv", "12345678", nil},
		{"conv", "123", ErrQuotaExceeded},
		{"other", "12345", ErrQuotaExceeded},
		{"other", "1234", nil},
	} {
		_, err := svc.UploadFromFace(ctx, test.conversation, "face", "data.txt", strings.NewReader(test.data))
		if !errors.Is(err, test.want) {
			t.Errorf("upload to %s of %d bytes: %v, want %v", test.conversation, len(test.data), err, test.want)
		}
	}
	assertNoArtifactTemps(t, dir)
	if conversation, total, err := db.ArtifactUsedBytes(ctx, "conv"); err != nil || conversation != 8 || total != 12 {
		t.Fatalf("quota after rollback: %d, %d, %v", conversation, total, err)
	}
}

func TestUploadFromFaceReservesDuringStream(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1, MaxFileBytes: 6, MaxConversationBytes: 6, MaxTotalBytes: 6})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	stalled := blockedUpload{ready: make(chan struct{}), proceed: make(chan struct{})}
	defer func() { close(stalled.proceed) }()
	result := make(chan error, 1)
	go func() {
		_, err := svc.UploadFromFace(ctx, "conv", "face", "report.csv", io.MultiReader(strings.NewReader("12345"), stalled))
		result <- err
	}()
	select {
	case <-stalled.ready:
	case err := <-result:
		t.Fatalf("upload ended early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, total, err := db.ArtifactUsedBytes(ctx, "conv"); err != nil || total != 5 {
		t.Fatalf("quota while uploading = %d, %v", total, err)
	}
	binding := remoteBinding()
	binding.ConversationID = "other"
	_, identity, header := issue(t, svc, binding, 2)
	if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("Hand upload ignored outstanding Face reservation: %v", err)
	}
	cancel()
	stalled.proceed <- struct{}{}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled upload: %v", err)
	}
	assertNoArtifactTemps(t, dir)
	if _, total, err := db.ArtifactUsedBytes(t.Context(), "conv"); err != nil || total != 0 {
		t.Fatalf("quota after cancellation = %d, %v", total, err)
	}
}

type blockedUpload struct {
	ready   chan struct{}
	proceed chan struct{}
}

func (r blockedUpload) Read([]byte) (int, error) {
	close(r.ready)
	<-r.proceed
	return 0, io.EOF
}

func TestUploadFromFacePreservesReadAndAuthorizationErrors(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1, OnReady: func(ref protocol.ArtifactRef) {
		t.Errorf("unexpected ready event: %+v", ref)
	}})
	ctx := t.Context()
	limited := http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(strings.NewReader("abcdef")), 3)
	_, err := svc.UploadFromFace(ctx, "conv", "face", "limited.txt", limited)
	var limit *http.MaxBytesError
	if !errors.As(err, &limit) {
		t.Fatalf("upload read error = %v", err)
	}
	denied := errors.New("face revoked")
	_, err = svc.UploadFromFaceAuthorized(ctx, "conv", "face", "test.txt", strings.NewReader("data"), func(context.Context) error {
		return denied
	})
	if !errors.Is(err, denied) {
		t.Fatalf("upload authorization error = %v", err)
	}
	assertNoArtifactTemps(t, dir)
	if _, total, err := db.ArtifactUsedBytes(ctx, "conv"); err != nil || total != 0 {
		t.Fatalf("quota after failed uploads = %d, %v", total, err)
	}
}

func assertNoArtifactTemps(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(filepath.Join(dir, tempDir)); err != nil || len(entries) > 0 {
		t.Fatalf("temporary files = %v, %v", entries, err)
	}
}
