package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	mindlifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type workspaceApprover struct {
	requests chan approval.Request
	resume   chan struct{}
}

func (a workspaceApprover) Confirm(ctx context.Context, req approval.Request) approval.Resolution {
	select {
	case a.requests <- req:
	case <-ctx.Done():
		return approval.Resolution{}
	}
	select {
	case <-a.resume:
		return approval.Resolution{Decision: protocol.FaceApprovalAllowOnce, Actor: approval.Actor{ID: "user", Source: "test"}}
	case <-ctx.Done():
		return approval.Resolution{}
	}
}

func TestWorkspaceRoutingBindsApprovalAndCanonicalArguments(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "audits.db")
	db, err := store.New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "routing-conversation"
	if err := db.CreateSession(group.ID, sessionID); err != nil {
		t.Fatal(err)
	}

	server := hub.New()
	t.Cleanup(server.Close)
	server.OnHandshake(func(peer hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: workspaceTestToken, ApplicationKey: workspaceTestKey, PrincipalID: peer.Label}, nil
	})
	runs := remoteexec.NewRegistry(db)
	authority := remoteexec.NewAuthority(server, runs, nil)
	server.OnMessage(authority.HandleHandMessage)
	bridge := &local.RemoteBridge{Hub: server, Authority: authority, Runs: runs, Tasks: remoteexec.NewTaskService(authority, db)}
	core, err := New(&stubLLM{}, local.New(bridge))
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	coordinator, err := mindlifecycle.NewCoordinator(mindlifecycle.Config{Auditor: mindlifecycle.NewStoreAuditor(db)})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetLifecycleRegistry(coordinator.Registry); err != nil {
		t.Fatal(err)
	}
	bridge.ActiveHand, bridge.SessionID, bridge.PrepareRemote, bridge.FileGuard = core.ActiveHand, core.SessionID, core.PrepareRemoteTool, core
	approver := workspaceApprover{requests: make(chan approval.Request), resume: make(chan struct{})}
	core.SetApprover(approver)

	root := t.TempDir()
	file := filepath.Join(root, "fixture")
	if err := os.WriteFile(file, []byte("remote fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	core.SetAllowLocalTools(true)
	if result := core.ExecuteTool(ctx, "read_file", fileGuardArgs(t, map[string]any{"path": file})); !result.Success {
		t.Fatalf("local mode without online Hands did not fall back: %+v", result)
	}
	core.SetRequireExplicitLocal(true)
	if result := core.ExecuteTool(ctx, "read_file", fileGuardArgs(t, map[string]any{"path": file})); result.Success || !strings.Contains(result.Error, "hand_target_required") {
		t.Fatalf("service mode used implicit local execution after opt-in: %+v", result)
	}
	core.SetRequireExplicitLocal(false)
	core.SetAllowLocalTools(false)
	legacy := func(name string) protocol.ToolInfo {
		return protocol.ToolInfo{Name: name, Parameters: map[string]any{
			"type": "object", "required": []string{"command"},
			"properties": map[string]any{"command": map[string]any{"type": "string"}},
		}}
	}
	first := connectWorkspaceHand(t, ctx, server, root, "hand-a", "linux", nil)
	second := connectWorkspaceHand(t, ctx, server, root, "hand-b", "windows", []protocol.ToolInfo{legacy("exec_ps"), legacy("exec_cmd")})

	localArgs := fileGuardArgs(t, map[string]any{"path": file, "hand_id": "local"})
	if result := core.ExecuteTool(ctx, "read_file", localArgs); result.Success || !strings.Contains(result.Error, "未启用本地") {
		t.Fatalf("disabled explicit local read returned %+v", result)
	}
	core.SetAllowLocalTools(true)
	if result := core.ExecuteTool(ctx, "read_file", localArgs); !result.Success {
		t.Fatalf("enabled explicit local read returned %+v", result)
	}
	if result := core.ExecuteTool(ctx, "exec_command", json.RawMessage(`{"command":"echo local","hand_id":"local","durable":true}`)); result.Success || !strings.Contains(result.Error, "本机不支持") {
		t.Fatalf("local durable call returned %+v", result)
	}
	for _, allow := range []bool{false, true} {
		core.SetAllowLocalTools(allow)
		result := core.ExecuteTool(ctx, "read_file", fileGuardArgs(t, map[string]any{"path": file}))
		if result.Success || !strings.Contains(result.Error, `"online_hands":["hand-a","hand-b"]`) {
			t.Fatalf("no-target call with allowLocal=%v returned %+v", allow, result)
		}
	}

	if err := core.SetActiveHand("hand-b"); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	for _, test := range []struct {
		name, input, target, wireTool string
		args                          map[string]any
		calls                         chan protocol.RPC
		switchTo                      string
	}{
		{"explicit override", "read_file", "hand-a", "read_file", map[string]any{"path": file, "hand_id": "hand-a", "confirm": true}, first, ""},
		{"default frozen during approval", "read_file", "hand-a", "read_file", map[string]any{"path": file, "confirm": true}, first, "hand-b"},
		{"legacy powershell", "exec_command", "hand-b", "exec_ps", map[string]any{"command": "echo hello", "hand_id": "hand-b"}, second, ""},
		{"legacy cmd", "exec_command", "hand-b", "exec_cmd", map[string]any{"command": "echo hello", "hand_id": "hand-b", "shell": "cmd"}, second, ""},
		{"durable command", "exec_command", "hand-b", "exec_ps", map[string]any{"command": "echo hello", "durable": true, "task_timeout_ms": 1000}, second, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.switchTo != "" {
				if err := core.SetActiveHand(test.target); err != nil {
					t.Fatal(err)
				}
			}
			args, confirm := core.prepareToolArgs(test.input, string(fileGuardArgs(t, test.args)))
			result := make(chan *executor.ToolResult, 1)
			go func() { result <- core.executeTool(ctx, test.input, args, confirm, "route test") }()
			var pending approval.Request
			select {
			case pending = <-approver.requests:
			case got := <-result:
				t.Fatalf("call finished before approval: %+v", got)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if pending.TargetNode != test.target || pending.Tool != test.wireTool {
				t.Errorf("approval binding = %+v", pending)
			}
			if test.switchTo != "" {
				if err := core.SetActiveHand(test.switchTo); err != nil {
					t.Fatal(err)
				}
			}
			approver.resume <- struct{}{}
			select {
			case rpc := <-test.calls:
				var wantArgs map[string]any
				if test.wireTool == "read_file" {
					wantArgs = map[string]any{"path": file}
				} else {
					wantArgs = map[string]any{"command": "echo hello"}
				}
				if test.args["durable"] == true {
					if rpc.Background == nil || rpc.Background.TaskID != rpc.RunID || rpc.Background.MaxRuntimeMS != 1000 {
						t.Errorf("durable options were not bound: %+v", rpc.Background)
					}
				} else if rpc.Background != nil {
					t.Errorf("foreground call became a durable task: %+v", rpc.Background)
				}
				digest, err := protocol.RPCApprovalDigest(rpc, test.target)
				if err != nil || rpc.RunID != pending.RunID || rpc.Tool != test.wireTool || !reflect.DeepEqual(rpc.Args, wantArgs) ||
					digest != pending.ArgsDigest || rpc.Approval.ArgsDigest != pending.ArgsDigest {
					t.Errorf("RPC binding = %+v, digest %q, err %v", rpc, digest, err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if got := <-result; !got.Success {
				t.Fatalf("call failed: %+v", got)
			}
			var target string
			if err := sqlDB.QueryRow(`SELECT target_node FROM security_decisions WHERE input_digest = ? AND resource_name = ?`,
				pending.ArgsDigest, test.wireTool).Scan(&target); err != nil || target != test.target {
				t.Fatalf("audit target = %q, %v", target, err)
			}
		})
	}
	if result := core.ExecuteTool(ctx, "exec_command", json.RawMessage(`{"command":"echo hello","cwd":"/any","hand_id":"hand-b"}`)); result.Success || !strings.Contains(result.Error, "不支持 cwd") {
		t.Fatalf("unsupported legacy cwd returned %+v", result)
	}
}

const workspaceTestToken = "11111111111111111111111111111111"
const workspaceTestKey = "22222222222222222222222222222222"

func connectWorkspaceHand(t *testing.T, ctx context.Context, server *hub.Hub, root, id, osName string, tools []protocol.ToolInfo) chan protocol.RPC {
	t.Helper()
	calls := make(chan protocol.RPC, 2)
	transport := &fileGuardTransport{ctx: ctx, incoming: make(chan protocol.Envelope, 2), workspace: root, node: id, tools: tools, calls: calls}
	connectWorkspaceTransport(t, ctx, server, osName, transport)
	return calls
}

func connectWorkspaceTransport(t *testing.T, ctx context.Context, server *hub.Hub, osName string, transport *fileGuardTransport) {
	t.Helper()
	id, root := transport.node, transport.workspace
	stopped := make(chan error, 1)
	go func() {
		stopped <- server.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: id}, workspaceTestToken, workspaceTestKey,
			&protocol.HandInfo{OS: osName, Arch: "amd64", Hostname: id, WorkDir: root}, transport)
	}()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for server.PeerByType(hub.PeerHand, id) == nil {
		select {
		case <-tick.C:
		case err := <-stopped:
			t.Fatalf("test Hand connection stopped: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
