package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
)

func TestDownloadArtifactToFileSuccessAndAuth(t *testing.T) {
	payload := []byte("hello artifact binary content\nline2")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])
	token := strings.Repeat("a", 32)

	var gotAuth string
	var gotQuery string
	var gotPath string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotQuery = r.URL.RawQuery
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="report.txt"`)
		w.Header().Set("X-Artifact-SHA256", wantSHA)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "saved.txt")
	res, err := DownloadArtifactToFile(
		context.Background(),
		server.Client(),
		server.URL,
		facehttp.Credentials{Token: token},
		"art_01test123",
		target,
		wantSHA,
	)
	if err != nil {
		t.Fatalf("DownloadArtifactToFile failed: %v", err)
	}
	if gotAuth != "Bearer "+token {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if gotQuery != "" {
		t.Fatalf("unexpected URL query: %q", gotQuery)
	}
	if gotPath != "/api/v1/artifacts/art_01test123" {
		t.Fatalf("unexpected request path: %q", gotPath)
	}
	if res.Filename != "report.txt" || res.SHA256 != wantSHA || res.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Path != target {
		t.Fatalf("unexpected path %q, want %q", res.Path, target)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if string(data) != string(payload) {
		t.Fatalf("saved content mismatch: %q", string(data))
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat saved file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("unexpected file mode: %v", info.Mode().Perm())
	}
}

func TestDownloadArtifactToFileSHA256MismatchCleansTemp(t *testing.T) {
	payload := []byte("corrupted payload")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="bad.bin"`)
		w.Header().Set("X-Artifact-SHA256", strings.Repeat("0", 64))
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "bad.bin")
	_, err := DownloadArtifactToFile(
		context.Background(),
		server.Client(),
		server.URL,
		facehttp.Credentials{Token: strings.Repeat("b", 32)},
		"art_01mismatch",
		target,
		"",
	)
	if !errors.Is(err, ErrArtifactDigestMismatch) {
		t.Fatalf("expected ErrArtifactDigestMismatch, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp files to be cleaned up, found %d entries", len(entries))
	}
}

func TestDownloadArtifactToFileStatusErrors(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusUnauthorized, ErrArtifactUnauthorized},
		{http.StatusForbidden, ErrArtifactForbidden},
		{http.StatusNotFound, ErrArtifactNotFound},
		{http.StatusGone, ErrArtifactGone},
	}
	for _, tc := range cases {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		_, err := DownloadArtifactToFile(
			context.Background(),
			server.Client(),
			server.URL,
			facehttp.Credentials{Token: strings.Repeat("c", 32)},
			"art_01status",
			filepath.Join(t.TempDir(), "out.bin"),
			"",
		)
		server.Close()
		if !errors.Is(err, tc.want) {
			t.Fatalf("status %d: expected %v, got %v", tc.status, tc.want, err)
		}
	}
}

func TestDownloadArtifactToFileDirectoryAndSanitizeFilename(t *testing.T) {
	payload := []byte("dir target")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "art_01sanitized") {
			w.Header().Set("Content-Disposition", `attachment; filename="../../sub\evil	name.csv"`)
		}
		w.Header().Set("X-Artifact-SHA256", wantSHA)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	res, err := DownloadArtifactToFile(
		context.Background(),
		server.Client(),
		server.URL,
		facehttp.Credentials{Token: strings.Repeat("d", 32)},
		"art_01sanitized",
		dir,
		"",
	)
	if err != nil {
		t.Fatalf("download to directory failed: %v", err)
	}
	if res.Filename != "evilname.csv" {
		t.Fatalf("expected sanitized filename evilname.csv, got %q", res.Filename)
	}
	if res.Path != filepath.Join(dir, "evilname.csv") {
		t.Fatalf("unexpected target path %q", res.Path)
	}

	resFallback, err := DownloadArtifactToFile(
		context.Background(),
		server.Client(),
		server.URL,
		facehttp.Credentials{Token: strings.Repeat("d", 32)},
		"art_01fallback",
		dir,
		"",
	)
	if err != nil {
		t.Fatalf("download fallback failed: %v", err)
	}
	if resFallback.Filename != "art_01fallback.bin" {
		t.Fatalf("expected fallback filename art_01fallback.bin, got %q", resFallback.Filename)
	}
	if got := sanitizeArtifactFilename("../../dir\\bad\x00\x1fname.txt"); got != "badname.txt" {
		t.Fatalf("unexpected sanitizeArtifactFilename result: %q", got)
	}
}

func TestDownloadArtifactToFileNoClobberExisting(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("new content"))
	}))
	defer server.Close()

	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}
	_, err := DownloadArtifactToFile(
		context.Background(),
		server.Client(),
		server.URL,
		facehttp.Credentials{Token: strings.Repeat("e", 32)},
		"art_01exists",
		existing,
		"",
	)
	if !errors.Is(err, ErrArtifactExists) {
		t.Fatalf("expected ErrArtifactExists, got %v", err)
	}
	data, err := os.ReadFile(existing)
	if err != nil || string(data) != "original" {
		t.Fatalf("existing file was modified: %q, err=%v", string(data), err)
	}
}
