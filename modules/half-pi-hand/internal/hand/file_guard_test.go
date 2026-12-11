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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/config"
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

func TestHandReadOnlySandboxRejectsNativeWritesAtAdmission(t *testing.T) {
	work := t.TempDir()
	existing := filepath.Join(work, "existing.txt")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	node := New(nil, &config.Config{Hand: config.HandConfig{WorkDir: work}})
	node.SetSandbox(&spySandboxRunner{info: sandbox.Info{Mode: sandbox.ModeReadOnly, Available: true}})
	t.Cleanup(node.closeLifecycle)

	call := func(t *testing.T, rpc protocol.RPC, accepted bool) {
		t.Helper()
		var events []string
		node.send = func(typ string, payload any) error {
			events = append(events, typ)
			switch typ {
			case protocol.TypeRPCRejected:
				rejection := payload.(protocol.RPCRejected)
				if rejection.Code != protocol.RejectCheckFailed || !strings.Contains(rejection.Reason, "read-only sandbox mode") {
					t.Fatalf("unexpected rejection: %+v", rejection)
				}
			case protocol.TypeRPCResult:
				result := payload.(protocol.RPCResult)
				if !result.Success || !strings.Contains(result.Output, "original") {
					t.Fatalf("read should succeed: %+v", result)
				}
			}
			return nil
		}
		env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
		if err != nil {
			t.Fatal(err)
		}
		node.handleRPC(t.Context(), *env)
		if accepted {
			if len(events) != 2 || events[0] != protocol.TypeRPCAccepted || events[1] != protocol.TypeRPCResult {
				t.Fatalf("read RPC events = %v", events)
			}
		} else if len(events) != 1 || events[0] != protocol.TypeRPCRejected {
			t.Fatalf("native write must be rejected before acceptance, got events %v", events)
		}
	}

	read := testRPC("read", "read_file", map[string]any{"path": existing}, time.Second)
	call(t, read, true)
	for tool, args := range map[string]map[string]any{
		"write_file": {"path": filepath.Join(work, "new.txt"), "content": "changed", "require_not_exists": true},
		"edit_file":  {"path": existing, "old_string": "original", "new_string": "changed"},
	} {
		t.Run(tool, func(t *testing.T) {
			rpc := testRPC(tool, tool, args, time.Second)
			rpc.Approval = signedApproval(t, rpc, node.nodeID())
			call(t, rpc, false)
		})
	}
	t.Run("fetch_artifact", func(t *testing.T) {
		fetch := testArtifactFetchRPC(t, node.nodeID(), "fetch", "download.txt", "test-ticket", "art_file")
		call(t, fetch, false)
	})
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 1 || entries[0].Name() != "existing.txt" {
		t.Fatalf("mutating tool changed workspace entries: %v, %v", entries, err)
	}
	if content, err := os.ReadFile(existing); err != nil || string(content) != "original" {
		t.Fatalf("mutating tool changed existing file: %q, %v", content, err)
	}
}
