package local

import (
	"context"
	"encoding/json"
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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/testhand"
)

type remoteTestAuthorizer func(context.Context, executor.FrozenInvocation) executor.Authorization

func (a remoteTestAuthorizer) Authorize(ctx context.Context, frozen executor.FrozenInvocation) executor.Authorization {
	if a != nil {
		return a(ctx, frozen)
	}
	return executor.Authorization{Allowed: true, Decision: "allow", ReasonCode: "test_allow"}
}

func testRemotePreparer(authorizer remoteTestAuthorizer) func(context.Context, executor.Invocation, executor.Tool, executor.ExternalDigestFunc) (*executor.PreparedExternal, executor.Result) {
	runtime := executor.NewToolRuntime(authorizer, nil)
	return runtime.PrepareExternal
}

func TestUseHandRemoteUnknownToolKeepsHandChecks(t *testing.T) {
	h := hub.New()
	enableTestHandshake(h)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		h.ServeWS(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	session, err := wss.NewClient(wsURL).ConnectAndRegister(testHandCredentials("remote-hand"))
	if err != nil {
		t.Fatalf("ConnectAndRegister: %v", err)
	}
	defer session.Conn.Close()
	waitForTestHand(t, h, "remote-hand")

	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(h, runs, nil)
	h.OnMessage(func(peer *hub.Peer, msg protocol.Envelope) {
		switch msg.Type {
		case protocol.TypeHandInfoResp:
			authority.HandleHandMessage(peer, msg)
		case protocol.TypeRPCAccepted:
			accepted, err := protocol.DecodePayload[protocol.RPCAccepted](&msg)
			if err == nil {
				_ = runs.ApplyAcceptedFrom(peer.ID, peer.SessionID(), accepted)
			}
		case protocol.TypeRPCResult:
			result, err := protocol.DecodePayload[protocol.RPCResult](&msg)
			if err == nil {
				_ = runs.ApplyResultFrom(peer.ID, peer.SessionID(), result)
			}
		}
	})

	bridge := &RemoteBridge{
		Hub:        h,
		Authority:  authority,
		Runs:       runs,
		ActiveHand: func() string { return "remote-hand" },
		SessionID:  func() string { return "session-1" },
		PrepareRemote: testRemotePreparer(func(_ context.Context, frozen executor.FrozenInvocation) executor.Authorization {
			if frozen.Tool != "remote_only_tool" || !frozen.ForceUserApproval {
				t.Error("remote-only tool did not force Mind approval")
			}
			return executor.Authorization{Allowed: true, Decision: "allow", ReasonCode: "test_allow"}
		}),
	}

	tool, ok := executor.FindTool("use_hand")
	if !ok {
		t.Fatal("use_hand tool not registered")
	}

	resultCh := make(chan *executor.ToolResult, 1)
	startedCh := make(chan string, 1)
	go func() {
		args, _ := json.Marshal(map[string]any{
			"tool":       "remote_only_tool",
			"args":       map[string]any{},
			"timeout_ms": 1000,
		})
		ctx := WithRemoteBridge(context.Background(), bridge)
		ctx = WithRunStarted(ctx, func(runID string) { startedCh <- runID })
		resultCh <- tool.Execute(ctx, args)
	}()

	env, err := testhand.ReadOperation(session)
	if err != nil {
		t.Fatalf("read rpc: %v", err)
	}
	rpc, err := protocol.DecodePayload[protocol.RPC](&env)
	if err != nil {
		t.Fatalf("decode rpc: %v", err)
	}
	if rpc.DeadlineAt <= time.Now().Add(3500*time.Millisecond).UnixMilli() || rpc.DeadlineAt > time.Now().Add(4100*time.Millisecond).UnixMilli() {
		t.Fatalf("rpc deadline is outside expected range: %d", rpc.DeadlineAt)
	}
	if err := protocol.ValidateApproval(rpc.Approval, rpc.RunID, "remote-hand", rpc.Tool, rpc.Args, time.Now()); err != nil {
		t.Fatalf("invalid Mind approval: %v", err)
	}

	accepted, err := protocol.NewEnvelope("", protocol.TypeRPCAccepted, protocol.RPCAccepted{
		RunID:     rpc.RunID,
		StartedAt: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatalf("create accepted: %v", err)
	}
	if err := session.Send(*accepted); err != nil {
		t.Fatalf("send accepted: %v", err)
	}
	if started := <-startedCh; started != rpc.RunID {
		t.Fatalf("started run = %q, want %q", started, rpc.RunID)
	}

	reply, err := protocol.NewEnvelope("", protocol.TypeRPCResult, protocol.RPCResult{
		RunID:   rpc.RunID,
		Success: true,
		Output:  "ok",
	})
	if err != nil {
		t.Fatalf("create reply: %v", err)
	}
	if err := session.Send(*reply); err != nil {
		t.Fatalf("send reply: %v", err)
	}

	select {
	case result := <-resultCh:
		if !result.Success {
			t.Fatalf("use_hand result failed: %s", result.Error)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting use_hand result")
	}
}
