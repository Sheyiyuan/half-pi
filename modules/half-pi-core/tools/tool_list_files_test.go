package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func runListFiles(t *testing.T, args map[string]any) *executor.ToolResult {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result := listFilesExecute(context.Background(), raw)
	if result == nil {
		t.Fatal("list_files returned nil result")
	}
	return result
}

func decodeFileList(t *testing.T, result *executor.ToolResult) []fileListCandidate {
	t.Helper()
	if !result.Success || len(result.Blocks) != 1 || result.Blocks[0].Kind != executor.ResultBlockFileList {
		t.Fatalf("structured result = %+v", result)
	}
	var candidates []fileListCandidate
	if err := json.Unmarshal([]byte(result.Blocks[0].Content), &candidates); err != nil {
		t.Fatalf("decode file list: %v", err)
	}
	return candidates
}

func assertProtocolSafeFileList(t *testing.T, candidates []fileListCandidate) {
	t.Helper()
	seen := make(map[string]struct{}, len(candidates))
	for index, candidate := range candidates {
		if candidate.Name == "" || strings.ContainsAny(candidate.Name, "/\\\x00") || candidate.Size < 0 {
			t.Fatalf("invalid candidate %+v", candidate)
		}
		if strings.HasPrefix(candidate.Path, "/") || candidate.Path == ".." ||
			strings.HasPrefix(candidate.Path, "../") || strings.Contains(candidate.Path, "\\") {
			t.Fatalf("candidate path is not workspace relative: %+v", candidate)
		}
		if _, exists := seen[candidate.Path]; exists {
			t.Fatalf("duplicate candidate path %q", candidate.Path)
		}
		seen[candidate.Path] = struct{}{}
		if index > 0 {
			previous := candidates[index-1]
			if previous.IsDir != candidate.IsDir && !previous.IsDir {
				t.Fatalf("directories must sort first: %+v", candidates)
			}
			if previous.IsDir == candidate.IsDir && previous.Name > candidate.Name {
				t.Fatalf("candidates must sort by name: %+v", candidates)
			}
		}
	}
}

func TestStructuredListFilesStaysWorkspaceRelativeAndSorted(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{"b/deep/z.txt", "a.txt", "b/a.txt", "c.txt"} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	candidates := decodeFileList(t, runListFiles(t, map[string]any{"path": ".", "recursive": true, "structured": true}))
	if len(candidates) == 0 {
		t.Fatal("structured recursive listing is empty")
	}
	assertProtocolSafeFileList(t, candidates)

	for _, candidate := range candidates {
		if candidate.Path == "a.txt" && candidate.Name != "a.txt" {
			t.Fatalf("candidate = %+v", candidate)
		}
	}
}

func TestStructuredListFilesRejectsPathsOutsideWorkspace(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	outside := t.TempDir()
	if result := runListFiles(t, map[string]any{"path": outside, "structured": true}); result.Success {
		t.Fatalf("absolute structured path was accepted: %+v", result)
	}
	if result := runListFiles(t, map[string]any{"path": "..", "structured": true}); result.Success {
		t.Fatalf("escaping structured path was accepted: %+v", result)
	}
}

func TestStructuredListFilesHandlesSymlinkedWorkingDirectory(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real", "proj")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	t.Chdir(link)
	t.Setenv("PWD", link)

	candidates := decodeFileList(t, runListFiles(t, map[string]any{"path": ".", "structured": true}))
	if len(candidates) != 1 || candidates[0].Path != "a.txt" {
		t.Fatalf("symlinked cwd candidates = %+v", candidates)
	}
	assertProtocolSafeFileList(t, candidates)
}
