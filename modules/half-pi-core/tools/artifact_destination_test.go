package tools

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func testArtifactPublication(id, content string) executor.ArtifactPublication {
	return executor.ArtifactPublication{
		ArtifactID: id, Filename: "attachment.csv", MediaType: "text/csv", SizeBytes: int64(len(content)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content))),
	}
}

func TestWriteArtifactDestinationCreatesCompleteFile(t *testing.T) {
	workDir := t.TempDir()
	parent := filepath.Join(workDir, "sub")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	for filename, content := range map[string]string{"attachment.csv": "row\n", "empty.csv": ""} {
		path := filepath.Join(parent, filename)
		want := testArtifactPublication("art_test", content)
		got, err := WriteArtifactDestination(t.Context(), workDir, path, want.ArtifactID, 10, func(dst io.Writer) (executor.ArtifactPublication, error) {
			if _, err := io.WriteString(dst, content); err != nil {
				return executor.ArtifactPublication{}, err
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("destination visible during transfer: %v", err)
			}
			return want, nil
		})
		if err != nil || got != want {
			t.Fatalf("download receipt = %+v, err = %v", got, err)
		}
		stored, err := os.ReadFile(path)
		if err != nil || string(stored) != content {
			t.Fatalf("stored data = %q, err = %v", stored, err)
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 2 {
		t.Fatalf("download left unexpected files: %v, err = %v", entries, err)
	}
}

func TestWriteArtifactDestinationRejectsUnsafePaths(t *testing.T) {
	workDir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "existing.csv"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"sub", ".ssh"} {
		if err := os.Mkdir(filepath.Join(workDir, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	try := func(t *testing.T, path string) {
		t.Helper()
		if _, err := WriteArtifactDestination(t.Context(), workDir, path, "art_test", 10, func(io.Writer) (executor.ArtifactPublication, error) {
			t.Fatalf("started downloading to invalid path %q", path)
			return executor.ArtifactPublication{}, nil
		}); err == nil {
			t.Errorf("invalid path %q accepted", path)
		}
	}
	for _, path := range []string{"", "sub", "sub/../new.csv", "sub/", ".ssh/config", "missing/new.csv", "existing.csv", workDir, filepath.Join(outside, "escape.csv")} {
		try(t, path)
	}
	t.Run("symlinks", func(t *testing.T) {
		for link, target := range map[string]string{
			"outside": outside, "inside": filepath.Join(workDir, "sub"), "protected": filepath.Join(workDir, ".ssh"),
			"dangling.csv": filepath.Join(outside, "missing.csv"),
		} {
			if err := os.Symlink(target, filepath.Join(workDir, link)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		}
		for _, path := range []string{"outside/escape.csv", "protected/new.csv", "dangling.csv"} {
			try(t, path)
		}
		want := testArtifactPublication("art_test", "inside")
		if _, err := WriteArtifactDestination(t.Context(), workDir, "inside/new.csv", want.ArtifactID, 10, func(dst io.Writer) (executor.ArtifactPublication, error) {
			_, err := io.WriteString(dst, "inside")
			return want, err
		}); err != nil {
			t.Fatal(err)
		}
		if stored, err := os.ReadFile(filepath.Join(workDir, "sub", "new.csv")); err != nil || string(stored) != "inside" {
			t.Fatalf("resolved destination contains %q, err = %v", stored, err)
		}
	})
}

func TestWriteArtifactDestinationDiscardsFailedTransfers(t *testing.T) {
	for _, name := range []string{"digest", "size", "id", "limit", "source", "cancel", "destination created concurrently", "directory replaced"} {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			parent := filepath.Join(workDir, "sub")
			if err := os.Mkdir(parent, 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const content = "row\n"
			want := testArtifactPublication("art_test", content)
			path := filepath.Join(parent, "target.csv")
			moved := filepath.Join(t.TempDir(), "moved")
			var concurrent string
			_, err := WriteArtifactDestination(ctx, workDir, path, want.ArtifactID, int64(len(content)), func(dst io.Writer) (executor.ArtifactPublication, error) {
				if _, err := io.WriteString(dst, content); err != nil {
					return executor.ArtifactPublication{}, err
				}
				switch name {
				case "digest":
					want.SHA256 = testArtifactPublication(want.ArtifactID, "bad\n").SHA256
				case "size":
					want.SizeBytes--
				case "id":
					want.ArtifactID = "art_wrong"
				case "limit":
					if _, err := io.WriteString(dst, "extra"); err == nil {
						t.Fatal("limit check accepted additional bytes")
					}
				case "source":
					return executor.ArtifactPublication{}, io.ErrUnexpectedEOF
				case "cancel":
					cancel()
				case "destination created concurrently":
					concurrent = "concurrently created"
					if err := os.WriteFile(path, []byte(concurrent), 0600); err != nil {
						t.Fatal(err)
					}
				case "directory replaced":
					if err := os.Rename(parent, moved); err != nil {
						t.Skipf("renaming open directory unsupported: %v", err)
					}
					if err := os.Mkdir(parent, 0700); err != nil {
						t.Fatal(err)
					}
				}
				return want, nil
			})
			if err == nil {
				t.Fatal("invalid download committed")
			}
			contents, err := os.ReadFile(path)
			if concurrent == "" && !errors.Is(err, os.ErrNotExist) || concurrent != "" && (err != nil || string(contents) != concurrent) {
				t.Fatalf("destination contents = %q, err = %v", contents, err)
			}
			entries, err := filepath.Glob(filepath.Join(workDir, "*", ".half-pi-fetch-*"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("staged files after failed download: %v, err = %v", entries, err)
			}
			if name == "directory replaced" {
				entries, err := os.ReadDir(moved)
				if err != nil || len(entries) != 0 {
					t.Fatalf("download left files in moved directory: %v, err = %v", entries, err)
				}
			}
		})
	}
}
