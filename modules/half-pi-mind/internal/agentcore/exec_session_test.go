package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

type denyInteractiveApprover chan approval.Request

func (a denyInteractiveApprover) Confirm(ctx context.Context, req approval.Request) approval.Resolution {
	select {
	case a <- req:
	case <-ctx.Done():
	}
	return approval.Resolution{Decision: protocol.FaceApprovalDenyOnce}
}

func TestUnifiedExecApprovalAndHardDenies(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	server := hub.New()
	t.Cleanup(server.Close)
	server.OnHandshake(func(peer hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: workspaceTestToken, ApplicationKey: workspaceTestKey, PrincipalID: peer.Label}, nil
	})
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(server, runs, nil)
	server.OnMessage(authority.HandleHandMessage)
	bridge := &local.RemoteBridge{Hub: server, Authority: authority, Runs: runs}
	core, err := New(&stubLLM{}, local.New(bridge))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.CloseLifecycle(context.Background()) })
	bridge.PrepareRemote = core.PrepareRemoteTool
	controller := make(denyInteractiveApprover)
	core.SetApprover(controller)
	core.SetAllowLocalTools(true)

	const handID = "unified-exec-hand"
	var schemas []protocol.ToolInfo
	for _, name := range []string{"exec_command", "write_stdin"} {
		tool, _ := core.Catalog().Find(name)
		schemas = append(schemas, protocol.ToolInfo{Name: name, Description: tool.Description, Parameters: tool.SchemaParameters()})
	}
	calls := connectWorkspaceHand(t, ctx, server, t.TempDir(), handID, "linux", schemas)

	for _, mode := range []string{"yolo", "review"} {
		if err := core.SetMode(mode); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{"local", handID} {
			args := fileGuardArgs(t, map[string]any{"command": "echo test", "tty": true, "hand_id": target})
			done := make(chan *executor.ToolResult, 1)
			go func() { done <- core.ExecuteTool(ctx, "exec_command", args) }()
			select {
			case request := <-controller:
				if request.Reason != tools.InteractiveExecWarning || target == handID && request.TargetNode != handID {
					t.Fatalf("mode=%s target=%s approval = %+v", mode, target, request)
				}
			case early := <-done:
				t.Fatalf("mode=%s target=%s returned before approval: %+v", mode, target, early)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			select {
			case result := <-done:
				if !strings.Contains(result.Output, tools.InteractiveExecWarning) {
					t.Fatalf("denied tty = %+v", result)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}

	for _, args := range []string{
		`{"command":"echo test","tty":true,"durable":true,"hand_id":"local"}`,
		`{"command":"echo test","tty":true,"durable":true,"hand_id":"unified-exec-hand"}`,
	} {
		result := core.ExecuteTool(ctx, "exec_command", json.RawMessage(args))
		if result.Success || result.Error != tools.DurableTTYError {
			t.Fatalf("durable tty = %+v", result)
		}
	}
	blocked := core.ExecuteTool(ctx, "write_stdin", json.RawMessage(`{"session_id":"ignored","hand_id":"unified-exec-hand","chars":"mkfs\n"}`))
	if !strings.Contains(blocked.Output, "blocked by security policy") || !strings.Contains(blocked.Output, "status=rejected") {
		t.Fatalf("blocked stdin = %+v", blocked)
	}
	select {
	case rpc := <-calls:
		t.Fatalf("denied request was dispatched: %+v", rpc)
	default:
	}
}
