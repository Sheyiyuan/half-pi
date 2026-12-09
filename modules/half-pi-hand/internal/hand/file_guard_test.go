package hand

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func TestHandFileGuardRPC(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	hand := New(nil, nil)
	t.Cleanup(hand.closeLifecycle)
	var result protocol.RPCResult
	hand.send = func(typ string, payload any) error {
		switch typ {
		case protocol.TypeRPCResult:
			result = payload.(protocol.RPCResult)
			if err := protocol.ValidateRPCResult(result); err != nil {
				t.Errorf("Hand produced an invalid wire result: %v", err)
			}
		case protocol.TypeRPCRejected:
			t.Errorf("unexpected RPC rejection: %+v", payload)
		}
		return nil
	}
	run := func(id, tool string, args map[string]any) protocol.RPCResult {
		t.Helper()
		args["path"] = path
		rpc := testRPC(id, tool, args, 3*time.Second)
		digest, err := protocol.RPCApprovalDigest(rpc, hand.nodeID())
		if err != nil {
			t.Fatal(err)
		}
		rpc.Approval = &protocol.Approval{
			Approved: true, Source: "mind", OneShot: true, Mode: "normal", ArgsDigest: digest,
			ApprovedAt: time.Now().UnixMilli(), ExpiresAt: rpc.DeadlineAt,
		}
		env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
		if err != nil {
			t.Fatal(err)
		}
		result = protocol.RPCResult{}
		hand.handleRPC(t.Context(), *env)
		if result.RunID != id {
			t.Fatalf("RPC %s produced %+v", id, result)
		}
		return result
	}
	created := run("create", "write_file", map[string]any{"content": "start", "require_not_exists": true})
	if !created.Success || len(created.Blocks) != 2 || created.Blocks[1].Kind != protocol.ToolResultBlockFileObservation {
		t.Fatalf("new file result = %+v", created)
	}
	unread := run("unread", "write_file", map[string]any{"content": "unsafe", "require_not_exists": true})
	if unread.Success || !strings.Contains(unread.Error, "本会话尚未读取") {
		t.Fatalf("unread overwrite = %+v", unread)
	}
	read := run("read", "read_file", map[string]any{})
	if !read.Success || len(read.Blocks) != 1 || read.Blocks[0].Kind != protocol.ToolResultBlockFileObservation {
		t.Fatalf("read result = %+v", read)
	}
	var expected executor.FileObservation
	if err := json.Unmarshal([]byte(read.Blocks[0].Content), &expected); err != nil || expected.SHA256 == "" {
		t.Fatalf("read fingerprint = %+v, %v", expected, err)
	}
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	staleEdit := run("edit", "edit_file", map[string]any{"old_string": "external", "new_string": "unsafe", "expected_sha256": expected.SHA256})
	staleWrite := run("write", "write_file", map[string]any{"content": "unsafe", "expected_sha256": expected.SHA256})
	for _, stale := range []protocol.RPCResult{staleEdit, staleWrite} {
		if stale.Success || !strings.Contains(stale.Error, "已被外部修改") || len(stale.Blocks) != 0 {
			t.Fatalf("stale RPC = %+v", stale)
		}
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "external" {
		t.Fatalf("file = %q, %v", content, err)
	}
}
