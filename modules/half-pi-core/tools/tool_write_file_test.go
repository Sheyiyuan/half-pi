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

func runWriteFile(t *testing.T, path, content string) *executor.ToolResult {
	t.Helper()
	tool, ok := executor.FindTool("write_file")
	if !ok {
		t.Fatal("write_file is not registered")
	}
	raw, err := json.Marshal(map[string]string{"path": path, "content": content})
	if err != nil {
		t.Fatal(err)
	}
	result := tool.Execute(context.Background(), raw)
	if result == nil {
		t.Fatal("write_file returned nil result")
	}
	return result
}

func TestWriteFileProducesBoundedDiff(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	small := runWriteFile(t, path, "new\n")
	if !small.Success || len(small.Blocks) != 1 || !strings.Contains(small.Blocks[0].Content, "-old") {
		t.Fatalf("small overwrite = %+v", small)
	}

	large := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(large, []byte(strings.Repeat("x", maxDiffInputBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	result := runWriteFile(t, large, "small\n")
	if !result.Success {
		t.Fatalf("large overwrite failed: %+v", result)
	}
	if len(result.Blocks) != 1 || len(result.Blocks[0].Warnings) != 1 || result.Blocks[0].Warnings[0] != "diff_unavailable" {
		t.Fatalf("large overwrite blocks = %+v", result.Blocks)
	}
}
