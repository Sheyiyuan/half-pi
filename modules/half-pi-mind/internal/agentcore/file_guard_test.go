package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

type fileGuardApprover struct {
	calls int
}

func (a *fileGuardApprover) Confirm(context.Context, approval.Request) approval.Resolution {
	a.calls++
	return approval.Resolution{Decision: protocol.FaceApprovalAllowOnce, Actor: approval.Actor{ID: "repl", Source: "repl"}}
}

func fileGuardArgs(t *testing.T, values map[string]any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFileGuardThroughCore(t *testing.T) {
	ctx := context.Background()
	core, err := New(&stubLLM{}, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	approver := &fileGuardApprover{}
	core.SetApprover(approver)
	dir := t.TempDir()
	path := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	edit := func(path, old, replacement string) *executor.ToolResult {
		return core.ExecuteTool(ctx, "edit_file", fileGuardArgs(t, map[string]any{
			"path": path, "old_string": old, "new_string": replacement, "expected_sha256": "bogus",
		}))
	}
	write := func(path, content string) *executor.ToolResult {
		return core.ExecuteTool(ctx, "write_file", fileGuardArgs(t, map[string]any{
			"path": path, "content": content, "require_not_exists": false, "expected_sha256": "bogus",
		}))
	}
	read := func(path string) {
		t.Helper()
		result := core.ExecuteTool(ctx, "read_file", fileGuardArgs(t, map[string]any{"path": path}))
		if !result.Success || len(result.Blocks) != 0 {
			t.Fatalf("read = %+v", result)
		}
	}
	if got := edit(path, "existing", "unsafe"); got.Success || !strings.Contains(got.Error, "必须先调用 read_file") || approver.calls != 0 {
		t.Fatalf("unread edit = %+v, approvals = %d", got, approver.calls)
	}
	if got := write(path, "unsafe"); got.Success || !strings.Contains(got.Error, "本会话尚未读取") {
		t.Fatalf("unread overwrite = %+v", got)
	}
	newPath := filepath.Join(dir, "new.txt")
	if got := write(newPath, "one"); !got.Success || len(got.Blocks) != 1 || got.Blocks[0].Kind != executor.ResultBlockDiff {
		t.Fatalf("unread create = %+v", got)
	}
	for _, step := range [][2]string{{"one", "two"}, {"two", "three"}} {
		if got := edit(newPath, step[0], step[1]); !got.Success || len(got.Blocks) != 1 || got.Blocks[0].Kind != executor.ResultBlockDiff {
			t.Fatalf("consecutive edit = %+v", got)
		}
	}
	read(path)
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, got := range []*executor.ToolResult{edit(path, "external", "unsafe"), write(path, "unsafe")} {
		if got.Success || !strings.Contains(got.Error, "已被外部修改") {
			t.Fatalf("stale write = %+v", got)
		}
	}
	read(path)
	if got := edit(path, "external", "fresh"); !got.Success {
		t.Fatalf("fresh edit = %+v", got)
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "fresh" {
		t.Fatalf("file content = %q, %v", content, err)
	}
}

func TestFileGuardLRUAndAliases(t *testing.T) {
	var core Core
	const node = "hand:test"
	original := executor.FileObservation{CanonicalPath: "/workspace/relative.txt", SHA256: "sha256:original"}
	core.RecordFileObservation(node, "./relative.txt", original)
	updated := original
	updated.SHA256 = "sha256:updated"
	core.RecordFileObservation(node, original.CanonicalPath, updated)
	args := fileGuardArgs(t, map[string]any{"path": "relative.txt"})
	if raw, err := core.PrepareFileWriteGuard(node, "edit_file", args); err != nil || !strings.Contains(string(raw), updated.SHA256) {
		t.Fatalf("alias guard = %s, %v", raw, err)
	}
	if _, err := core.PrepareFileWriteGuard(localFileNode, "edit_file", args); err == nil {
		t.Fatal("remote observation leaked into the local scope")
	}
	for i := range maxObservedFileKeys {
		path := fmt.Sprintf("/workspace/%d", i)
		core.RecordFileObservation(node, path, executor.FileObservation{CanonicalPath: path, HashSkipped: true})
	}
	if _, err := core.PrepareFileWriteGuard(node, "edit_file", args); err == nil {
		t.Fatal("old observation was not evicted")
	}
	record := core.FileObservationRecorder()
	core.ClearObservedFiles()
	record(node, "relative.txt", updated)
	if len(core.observedFiles.entries) != 0 {
		t.Fatal("an in-flight result restored an observation after clearing")
	}
}

func TestFileGuardCleansModelArgsAndChatBlocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")
	args := fileGuardArgs(t, map[string]any{"path": path, "content": "text", "require_not_exists": false, "expected_sha256": "bogus"})
	count := 0
	provider := providerFuncForContext(func(context.Context, *llm.LLMRequest) (*llm.LLMResponse, error) {
		count++
		if count == 1 {
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "guard-write", Name: "write_file", Args: string(args)}}}, nil
		}
		return &llm.LLMResponse{Content: "done"}, nil
	})
	core, err := New(provider, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	core.SetApprover(&fileGuardApprover{})
	cleaned, _ := core.prepareToolArgs("write_file", string(args))
	if strings.Contains(string(cleaned), "expected_sha256") || strings.Contains(string(cleaned), "require_not_exists") {
		t.Fatalf("model args retained internal properties: %s", cleaned)
	}
	remoteArgs := fileGuardArgs(t, map[string]any{"tool": "write_file", "args": args})
	cleaned, _ = core.prepareToolArgs("use_hand", string(remoteArgs))
	if strings.Contains(string(cleaned), "expected_sha256") || strings.Contains(string(cleaned), "require_not_exists") {
		t.Fatalf("use_hand args retained internal properties: %s", cleaned)
	}
	var completed ChatToolResult
	reply, err := core.ChatWithTransport(context.Background(), "write a file", ChatTransport{
		ToolCompleted: func(result ChatToolResult) { completed = result },
	})
	if err != nil || reply != "done" || !completed.Success || len(completed.Blocks) != 1 || completed.Blocks[0].Kind != executor.ResultBlockDiff {
		t.Fatalf("chat result = %q, %+v, %v", reply, completed, err)
	}
}
