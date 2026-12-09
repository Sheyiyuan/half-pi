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

func runTool(t *testing.T, name string, args map[string]any) *executor.ToolResult {
	t.Helper()
	tool, ok := executor.FindTool(name)
	if !ok {
		t.Fatalf("%s is not registered", name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Execute(context.Background(), raw)
}

func putToolTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireFileObservation(t *testing.T, result *executor.ToolResult, path, content string) executor.FileObservation {
	t.Helper()
	if !result.Success {
		t.Fatalf("tool failed: %s", result.Error)
	}
	_, observations := executor.StripInternalBlocks(result.Blocks)
	if len(observations) != 1 {
		t.Fatalf("observations = %+v", observations)
	}
	obs := observations[0]
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if obs.CanonicalPath != canonicalFilePath(path) || obs.Size != int64(len(content)) ||
		obs.SHA256 != fileDigest([]byte(content)) || obs.MtimeUnixNs != info.ModTime().UnixNano() || obs.HashSkipped {
		t.Fatalf("unexpected file observation: %+v", obs)
	}
	return obs
}

func requireToolFile(t *testing.T, path, want string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("file = %q, %v, want %q", data, err, want)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != mode {
		t.Fatalf("file permissions = %v, %v, want %v", info, err, mode)
	}
}

func TestReadFileLineLimitAndObservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lines.txt")
	content := strings.Repeat("界", 2001) + "尾\n" + strings.Repeat("short\n", 200)
	putToolTestFile(t, path, content)
	result := runTool(t, "read_file", map[string]any{"path": path})
	requireFileObservation(t, result, path, content)
	for _, want := range []string{strings.Repeat("界", 2000) + "…[行截断]", "char_offset=2000", "总行数: 201", "offset=201"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("read output missing %q", want)
		}
	}
	if strings.Count(result.Output, "short\n") != 199 || strings.Contains(result.Output, "尾") {
		t.Fatal("default read did not stop at 200 lines or truncated the long line incorrectly")
	}
	continued := runTool(t, "read_file", map[string]any{"path": path, "char_offset": 2000, "limit": 1})
	if !continued.Success || !strings.Contains(continued.Output, "界尾\n") || !strings.Contains(continued.Output, "offset=2") {
		t.Fatalf("continuation = %+v", continued)
	}
}

func TestReadFileBinaryAndLargeFile(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"nul": "text\x00secret", "invalid": "text\xffsecret", "controls": strings.Repeat("\x01", 16) + "secret"} {
		path := filepath.Join(dir, name)
		putToolTestFile(t, path, content)
		got := runTool(t, "read_file", map[string]any{"path": path})
		if got.Success || !strings.Contains(got.Error, "binary file") || strings.Contains(got.Error, "secret") || len(got.Blocks) != 0 {
			t.Fatalf("binary %s = %+v", name, got)
		}
	}
	path := filepath.Join(dir, "large")
	prefix := strings.Repeat("line\n", binaryProbeBytes)
	putToolTestFile(t, path, prefix)
	if err := os.Truncate(path, MaxObservationHashBytes+1); err != nil {
		t.Fatal(err)
	}
	got := runTool(t, "read_file", map[string]any{"path": path, "limit": 1})
	_, observations := executor.StripInternalBlocks(got.Blocks)
	if !got.Success || len(observations) != 1 || !observations[0].HashSkipped || observations[0].SHA256 != "" ||
		observations[0].Size != MaxObservationHashBytes+1 || !strings.Contains(got.Output, "offset=2") || strings.ContainsRune(got.Output, 0) {
		t.Fatalf("large file read = %+v", got)
	}
	if got := runTool(t, "edit_file", map[string]any{"path": path, "old_string": "line", "new_string": "new"}); got.Success || !strings.Contains(got.Error, "16 MiB") {
		t.Fatalf("large edit = %+v", got)
	}
	if got := runTool(t, "write_file", map[string]any{"path": path, "content": "new", "append": true}); got.Success || !strings.Contains(got.Error, "16 MiB") {
		t.Fatalf("large append = %+v", got)
	}
}

func TestEditFileSingleBatchAndFreshness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edit.txt")
	const original = "one\nrepeat\nrepeat\n"
	putToolTestFile(t, path, original)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	ambiguous := runTool(t, "edit_file", map[string]any{"path": path, "old_string": "repeat", "new_string": "x"})
	if ambiguous.Success || !strings.Contains(ambiguous.Error, "行号 2, 3") {
		t.Fatalf("ambiguous edit = %+v", ambiguous)
	}
	single := runTool(t, "edit_file", map[string]any{
		"path": path, "old_string": "one", "new_string": "two", "expected_sha256": fileDigest([]byte(original)),
	})
	const afterSingle = "two\nrepeat\nrepeat\n"
	obs := requireFileObservation(t, single, path, afterSingle)
	if len(single.Blocks) != 2 || single.Blocks[0].Kind != executor.ResultBlockDiff {
		t.Fatalf("single edit blocks = %+v", single.Blocks)
	}
	edits := []map[string]any{
		{"old_string": "repeat", "new_string": "same", "replace_all": true},
		{"old_string": "missing", "new_string": "changed"},
	}
	batch := map[string]any{"path": path, "edits": edits, "expected_sha256": obs.SHA256}
	if got := runTool(t, "edit_file", batch); got.Success || !strings.Contains(got.Error, "编辑 2") {
		t.Fatalf("failing batch = %+v", got)
	}
	requireToolFile(t, path, afterSingle, before.Mode().Perm())
	edits[1]["old_string"] = "two\nsame"
	edits[1]["new_string"] = "first"
	const afterBatch = "first\nsame\n"
	requireFileObservation(t, runTool(t, "edit_file", batch), path, afterBatch)
	requireToolFile(t, path, afterBatch, before.Mode().Perm())
	if got := runTool(t, "edit_file", batch); got.Success || got.Error != errFileChanged.Error() {
		t.Fatalf("stale batch = %+v", got)
	}
}

func TestWriteFileFreshnessAppendAndCreateDirs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parent", "child", "write.txt")
	create := map[string]any{"path": path, "content": "initial\n", "require_not_exists": true, "create_dirs": true}
	obs := requireFileObservation(t, runTool(t, "write_file", create), path, "initial\n")
	if got := runTool(t, "write_file", create); got.Success || got.Error != errUnreadFile.Error() {
		t.Fatalf("existing unread destination = %+v", got)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write := map[string]any{"path": path, "content": "replacement\n", "expected_sha256": obs.SHA256}
	obs = requireFileObservation(t, runTool(t, "write_file", write), path, "replacement\n")
	if got := runTool(t, "write_file", write); got.Success || got.Error != errFileChanged.Error() {
		t.Fatalf("stale overwrite = %+v", got)
	}
	write["append"], write["expected_sha256"], write["content"] = true, obs.SHA256, "tail\n"
	requireFileObservation(t, runTool(t, "write_file", write), path, "replacement\ntail\n")
	if got := runTool(t, "write_file", write); got.Success || got.Error != errFileChanged.Error() {
		t.Fatalf("stale append = %+v", got)
	}
	requireToolFile(t, path, "replacement\ntail\n", before.Mode().Perm())
}

func TestAtomicCreatePreservesRacingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "racing")
	snapshot, err := readWriteSnapshot(path, "", true)
	if err != nil {
		t.Fatal(err)
	}
	putToolTestFile(t, path, "external")
	if _, err := snapshot.commit(t.Context(), path, []byte("unsafe")); err != errUnreadFile {
		t.Fatalf("racing create = %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "external" {
		t.Fatalf("racing file = %q, %v", data, err)
	}
}
