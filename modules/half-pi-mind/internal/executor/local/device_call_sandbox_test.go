package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/testhand"
)

func TestDeviceCallSandboxApprovalFlags(t *testing.T) {
	cases := []struct {
		name              string
		sandbox           *protocol.SandboxInfo
		args              map[string]any
		wantForceApproval bool
		wantSandboxedCtx  bool
	}{
		{
			name:              "sandboxed hand tty does not force approval",
			sandbox:           &protocol.SandboxInfo{Mode: "workspace-write", Backend: "bwrap", AllowNetwork: true, Available: true},
			args:              map[string]any{"command": "ls", "tty": true},
			wantForceApproval: false,
			wantSandboxedCtx:  true,
		},
		{
			name:              "unsandboxed hand tty forces approval",
			sandbox:           &protocol.SandboxInfo{Mode: "danger-full-access", Backend: "none", AllowNetwork: true, Available: false},
			args:              map[string]any{"command": "ls", "tty": true},
			wantForceApproval: true,
			wantSandboxedCtx:  false,
		},
		{
			name:              "sandbox_escalate always forces approval even on sandboxed hand",
			sandbox:           &protocol.SandboxInfo{Mode: "workspace-write", Backend: "bwrap", AllowNetwork: true, Available: true},
			args:              map[string]any{"command": "ls", "sandbox_escalate": true, "justification": "need host file"},
			wantForceApproval: true,
			wantSandboxedCtx:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := hub.New()
			enableTestHandshake(h)
			runs := remoteexec.NewRegistry()
			authority := remoteexec.NewAuthority(h, runs, nil)
			h.OnMessage(authority.HandleHandMessage)
			h.OnDisconnect(authority.HandleHandDisconnect)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
					_ = h.ServeWS(conn)
				}
			}))
			t.Cleanup(srv.Close)

			creds := testHandCredentials("sandbox-hand")
			creds.Info.Sandbox = tc.sandbox
			hand, err := wss.NewClient("ws" + strings.TrimPrefix(srv.URL, "http")).ConnectAndRegister(creds)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = hand.Conn.Close() })
			_ = hand.Conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			waitForTestHand(t, h, "sandbox-hand")

			var gotForce bool
			var gotSandboxed bool
			bridge := &RemoteBridge{
				Hub: h, Authority: authority, Runs: runs, ActiveHand: func() string { return "sandbox-hand" },
				PrepareRemote: func(ctx context.Context, inv executor.Invocation, _ executor.Tool, _ executor.ExternalDigestFunc) (*executor.PreparedExternal, executor.Result) {
					gotForce = inv.ForceUserApproval
					gotSandboxed = requestctx.TargetHandSandboxed(ctx)
					return nil, executor.Result{Output: "stopped after inspection"}
				},
			}

			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = executeDeviceTool(context.Background(), bridge, HandCallOptions{
					Tool: "exec_command", Args: tc.args,
				})
			}()

			// Reply to HandInfoReq with exec_command advertised.
			env, err := hand.Read()
			if err != nil {
				t.Fatalf("read HandInfoReq: %v", err)
			}
			req, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
			if err != nil {
				t.Fatalf("decode HandInfoReq: %v", err)
			}
			execTool, _ := executor.DefaultCatalog().Find("exec_command")
			if err := hand.SendPayload(env.MsgID, protocol.TypeHandInfoResp, protocol.HandInfoResp{
				ID: req.ID, OS: "linux", Host: "sandbox-host", WorkDir: testhand.Workspace,
				Tools: []protocol.ToolInfo{{Name: execTool.Name, Description: execTool.Description, Parameters: execTool.SchemaParameters()}},
			}); err != nil {
				t.Fatal(err)
			}

			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("timeout waiting for executeDeviceTool")
			}
			if gotForce != tc.wantForceApproval {
				t.Fatalf("ForceUserApproval = %t, want %t", gotForce, tc.wantForceApproval)
			}
			if gotSandboxed != tc.wantSandboxedCtx {
				t.Fatalf("TargetHandSandboxed(ctx) = %t, want %t", gotSandboxed, tc.wantSandboxedCtx)
			}
		})
	}
}
