package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func TestRemoteFileGuardThroughUseHand(t *testing.T) {
	const (
		node  = "local" // 同名 Hand 不得继承 Mind 本机观测。
		token = "11111111111111111111111111111111"
		key   = "22222222222222222222222222222222"
	)
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	server := hub.New()
	server.OnHandshake(func(peer hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: peer.Label}, nil
	})
	connected := make(chan struct{})
	server.OnConnect(func(*hub.Peer) { close(connected) })
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(server, runs, nil)
	server.OnMessage(authority.HandleHandMessage)
	transport := &fileGuardTransport{ctx: ctx, incoming: make(chan protocol.Envelope, 2), workspace: root, node: node}
	stopped := make(chan struct{})
	var transportErr error
	go func() {
		defer close(stopped)
		transportErr = server.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: node}, token, key,
			&protocol.HandInfo{OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: "test", WorkDir: root}, transport)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	select {
	case <-connected:
	case <-stopped:
		t.Fatalf("transport stopped before connecting: %v", transportErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	bridge := &local.RemoteBridge{Hub: server, Authority: authority, Runs: runs, ActiveHand: func() string { return node }}
	core, err := New(&stubLLM{}, local.New(bridge))
	if err != nil {
		t.Fatal(err)
	}
	bridge.PrepareRemote, bridge.FileGuard = core.PrepareRemoteTool, core
	core.SetAllowLocalTools(true)
	approver := &fileGuardApprover{}
	core.SetApprover(approver)

	call := func(tool, path string, args map[string]any) *executor.ToolResult {
		t.Helper()
		args["path"] = path
		return core.ExecuteTool(ctx, "use_hand", fileGuardArgs(t, map[string]any{"tool": tool, "args": args}))
	}
	edit := func(path, old, replacement string) *executor.ToolResult {
		return call("edit_file", path, map[string]any{"edits": []map[string]any{{"old_string": old, "new_string": replacement}}})
	}
	write := func(path, content string) *executor.ToolResult {
		return call("write_file", path, map[string]any{"content": content, "require_not_exists": false, "expected_sha256": "forged"})
	}
	read := func(path string) {
		t.Helper()
		if got := call("read_file", path, map[string]any{}); !got.Success || len(got.Blocks) != 0 {
			t.Fatalf("remote read = %+v", got)
		}
	}
	requireSuccess := func(got *executor.ToolResult) {
		t.Helper()
		if !got.Success || len(got.Blocks) != 1 || got.Blocks[0].Kind != executor.ResultBlockDiff {
			t.Fatalf("remote mutation = %+v", got)
		}
	}
	existing := filepath.Join(root, "existing")
	if err := os.WriteFile(existing, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := core.ExecuteTool(ctx, "read_file", fileGuardArgs(t, map[string]any{"path": existing, "hand_id": "local"})); !got.Success {
		t.Fatalf("local read = %+v", got)
	}
	if got := edit(existing, "existing", "unsafe"); got.Success || !strings.Contains(got.Error, "必须先调用 read_file") || approver.calls != 0 {
		t.Fatalf("unread remote edit = %+v, approvals=%d", got, approver.calls)
	}
	if got := write(existing, "unsafe"); got.Success || !strings.Contains(got.Error, "本会话尚未读取") {
		t.Fatalf("unread remote overwrite = %+v", got)
	}

	created := filepath.Join(root, "new")
	requireSuccess(write(created, "one"))
	canonicalCreated, err := filepath.EvalSymlinks(created)
	if err != nil {
		t.Fatal(err)
	}
	requireSuccess(edit(canonicalCreated, "one", "two"))
	requireSuccess(edit(created, "two", "three"))
	read(existing)
	if err := os.WriteFile(existing, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, got := range []*executor.ToolResult{edit(existing, "external", "unsafe"), write(existing, "unsafe")} {
		if got.Success || !strings.Contains(got.Error, "已被外部修改") {
			t.Fatalf("stale remote write = %+v", got)
		}
	}
	read(existing)
	requireSuccess(edit(existing, "external", "fresh"))
}

type fileGuardTransport struct {
	ctx       context.Context
	incoming  chan protocol.Envelope
	workspace string
	node      string
	tools     []protocol.ToolInfo
	calls     chan protocol.RPC
	sessions  *tools.SessionManager
}

func (f *fileGuardTransport) Ready(string) error { return nil }
func (f *fileGuardTransport) Close() error       { return nil }

func (f *fileGuardTransport) Read() (protocol.Envelope, error) {
	select {
	case env := <-f.incoming:
		return env, nil
	case <-f.ctx.Done():
		return protocol.Envelope{}, io.EOF
	}
}

func (f *fileGuardTransport) SendContext(ctx context.Context, env protocol.Envelope) error {
	reply := func(typ string, payload any) error {
		response, err := protocol.NewEnvelope(env.MsgID, typ, payload)
		if err != nil {
			return err
		}
		select {
		case f.incoming <- *response:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	switch env.Type {
	case protocol.TypeHandInfoReq:
		req, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
		if err != nil {
			return err
		}
		info := protocol.HandInfoResp{ID: req.ID, WorkDir: f.workspace, Tools: f.tools}
		if f.tools == nil {
			for _, name := range []string{"read_file", "edit_file", "write_file"} {
				tool, _ := executor.FindTool(name)
				info.Tools = append(info.Tools, protocol.ToolInfo{Name: name, Description: tool.Description, Parameters: tool.SchemaParameters()})
			}
		}
		return reply(protocol.TypeHandInfoResp, info)
	case protocol.TypeRPC:
		rpc, err := protocol.DecodePayload[protocol.RPC](&env)
		if err != nil {
			return err
		}
		if err := protocol.ValidateRPCApproval(rpc.Approval, rpc, f.node, time.Now()); err != nil {
			return err
		}
		raw, err := json.Marshal(rpc.Args)
		if err != nil {
			return err
		}
		if err := reply(protocol.TypeRPCAccepted, protocol.RPCAccepted{RunID: rpc.RunID, StartedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		if f.calls != nil {
			select {
			case f.calls <- rpc:
			case <-ctx.Done():
				return ctx.Err()
			}
			if rpc.Tool == "exec_cmd" || rpc.Tool == "exec_ps" {
				result := protocol.RPCResult{RunID: rpc.RunID, Success: true, Output: "legacy command"}
				if rpc.Background != nil {
					result.TaskID, result.TaskStatus = rpc.Background.TaskID, protocol.TaskRunning
				}
				return reply(protocol.TypeRPCResult, result)
			}
		}
		runtime := executor.NewToolRuntime(fileGuardTestAuthorizer{}, nil)
		toolCtx := tools.WithSessionManager(ctx, f.sessions)
		result := runtime.Execute(toolCtx, executor.Invocation{Tool: rpc.Tool, Args: raw})
		wire := protocol.RPCResult{RunID: rpc.RunID, Success: result.ExecutionOutcome == executor.ExecutionSucceeded &&
			result.DeliveryOutcome == corelifecycle.OutcomeSucceeded}
		if session, ok := result.Data.(tools.ExecSessionResult); ok {
			if session.Running {
				wire.ExecSession = &protocol.ExecSessionResult{ID: session.SessionID}
			} else if sid, _ := rpc.Args["session_id"].(string); sid != "" && session.ExitCode != nil {
				wire.ExecSession = &protocol.ExecSessionResult{ID: sid, Exited: true}
			}
		}
		if wire.Success {
			wire.Output = result.Output
			for _, block := range result.Blocks {
				wire.Blocks = append(wire.Blocks, protocol.ToolResultBlock{
					Kind: protocol.ToolResultBlockKind(block.Kind), Content: block.Content, Bytes: len(block.Content), Title: block.Title,
				})
			}
		} else {
			wire.Error = result.Output
		}
		return reply(protocol.TypeRPCResult, wire)
	default:
		return errors.New("unexpected message: " + env.Type)
	}
}

type fileGuardTestAuthorizer struct{}

func (fileGuardTestAuthorizer) Authorize(context.Context, executor.FrozenInvocation) executor.Authorization {
	return executor.Authorization{Allowed: true, Decision: "allow"}
}
