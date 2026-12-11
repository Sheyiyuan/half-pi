package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

func TestWriteStdinRejectsStaleSessionAndConflictingHandWithoutTransmitting(t *testing.T) {
	const (
		handLabel = "exec-hand"
		otherHand = "other-hand"
		sessionID = "ab0123456789abcdab0123456789abcd"
		token     = "11111111111111111111111111111111"
		appKey    = "22222222222222222222222222222222"
	)

	var mu sync.Mutex
	principalByLabel := map[string]string{
		handLabel: "principal-1",
		otherHand: "principal-other",
	}

	h := hub.New()
	h.OnHandshake(func(key hub.PeerKey) (hub.Authentication, error) {
		mu.Lock()
		principal := principalByLabel[key.Label]
		mu.Unlock()
		return hub.Authentication{Token: token, ApplicationKey: appKey, PrincipalID: principal}, nil
	})
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(h, runs, nil)
	h.OnMessage(authority.HandleHandMessage)
	h.OnDisconnect(authority.HandleHandDisconnect)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil); err == nil {
			_ = h.ServeWS(conn)
		}
	}))
	t.Cleanup(func() {
		_ = authority.Close()
		srv.Close()
	})

	connect := func(label string) (*wss.SessionConn, *hub.Peer) {
		t.Helper()
		conn, err := wss.NewClient("ws" + strings.TrimPrefix(srv.URL, "http")).ConnectAndRegister(wss.Credentials{
			Label: label, Type: hub.PeerHand, Token: token, ApplicationKey: appKey,
			Info: &protocol.HandInfo{Hostname: "test", OS: "linux", Arch: "amd64", WorkDir: testhand.Workspace},
		})
		if err != nil {
			t.Fatal(err)
		}
		waitForTestHand(t, h, label)
		return conn, h.PeerByType(hub.PeerHand, label)
	}

	hand1, peer1 := connect(handLabel)
	otherConn, _ := connect(otherHand)
	t.Cleanup(func() { _ = otherConn.Conn.Close() })

	bridge := &RemoteBridge{
		Hub: h, Authority: authority, Runs: runs,
		ActiveHand:    func() string { return handLabel },
		PrepareRemote: testRemotePreparer(nil),
	}

	// 1. 在 hand1 上执行 exec_command，返回 running=true 的 session_id。
	execDone := make(chan *executor.ToolResult, 1)
	go func() {
		execDone <- executeDeviceTool(context.Background(), bridge, HandCallOptions{
			Tool: "exec_command", Args: map[string]any{"cmd": "cat"},
		})
	}()
	_ = hand1.Conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	// 回复 HandInfoReq，声明 exec_command 与 write_stdin 工具。
	infoEnv, err := hand1.Read()
	if err != nil || infoEnv.Type != protocol.TypeHandInfoReq {
		t.Fatalf("expected HandInfoReq, got %+v, %v", infoEnv, err)
	}
	infoReq, err := protocol.DecodePayload[protocol.HandInfoReq](&infoEnv)
	if err != nil {
		t.Fatal(err)
	}
	infoReply, err := protocol.NewEnvelope(infoReq.ID, protocol.TypeHandInfoResp, protocol.HandInfoResp{
		ID: infoReq.ID, WorkDir: testhand.Workspace,
		Tools: []protocol.ToolInfo{
			{Name: "exec_command", Parameters: map[string]any{"type": "object", "properties": map[string]any{"cmd": map[string]any{"type": "string"}}}},
			{Name: "write_stdin", Parameters: map[string]any{"type": "object", "properties": map[string]any{"session_id": map[string]any{"type": "string"}, "chars": map[string]any{"type": "string"}}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hand1.Send(*infoReply); err != nil {
		t.Fatal(err)
	}
	rpcEnv, err := hand1.Read()
	if err != nil || rpcEnv.Type != protocol.TypeRPC {
		t.Fatalf("expected RPC, got %+v, %v", rpcEnv, err)
	}
	rpc, err := protocol.DecodePayload[protocol.RPC](&rpcEnv)
	if err != nil {
		t.Fatal(err)
	}
	ackEnv, _ := protocol.NewEnvelope("", protocol.TypeRPCAccepted, protocol.RPCAccepted{RunID: rpc.RunID, StartedAt: time.Now().UnixMilli()})
	_ = hand1.Send(*ackEnv)
	resEnv, _ := protocol.NewEnvelope("", protocol.TypeRPCResult, protocol.RPCResult{
		RunID: rpc.RunID, Success: true,
		ExecSession: &protocol.ExecSessionResult{ID: sessionID},
		Output:      "[session_id=" + sessionID + " running=true duration_ms=5 truncated=false]\nready",
	})
	_ = hand1.Send(*resEnv)

	execRes := <-execDone
	if execRes == nil || !execRes.Success {
		t.Fatalf("exec_command failed: %+v", execRes)
	}
	if owner, ok := bridge.LookupExecSession(sessionID); !ok || owner != handLabel {
		t.Fatalf("LookupExecSession = %q, %t; want %q, true", owner, ok, handLabel)
	}

	// 2. 显式指定冲突的 hand_id 必须在本地拒绝，不向 otherHand 发送任何数据。
	otherReceived := make(chan protocol.Envelope, 2)
	go func() {
		for {
			env, err := otherConn.Read()
			if err != nil {
				return
			}
			otherReceived <- env
		}
	}()
	conflictRes := executeDeviceTool(context.Background(), bridge, HandCallOptions{
		HandID: otherHand,
		Tool:   "write_stdin",
		Args:   map[string]any{"session_id": sessionID, "chars": "secret-password\n"},
	})
	if conflictRes == nil || conflictRes.Success || !strings.Contains(conflictRes.Error, handLabel) {
		t.Fatalf("conflicting hand_id result = %+v, want local rejection", conflictRes)
	}
	select {
	case env := <-otherReceived:
		t.Fatalf("otherHand received unexpected message on conflicting write_stdin: %+v", env)
	case <-time.After(80 * time.Millisecond):
	}

	// 3. 断开 hand1 并以相同 label、不同 principal 连接替换 Hand（hand2）。
	_ = hand1.Conn.Close()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if h.PeerByType(hub.PeerHand, handLabel) == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	principalByLabel[handLabel] = "principal-2"
	mu.Unlock()
	hand2, peer2 := connect(handLabel)
	t.Cleanup(func() { _ = hand2.Conn.Close() })
	if peer2 == peer1 || peer2.PrincipalID != "principal-2" {
		t.Fatalf("expected new peer instance with principal-2, got %+v", peer2)
	}

	hand2Received := make(chan protocol.Envelope, 4)
	go func() {
		for {
			env, err := hand2.Read()
			if err != nil {
				return
			}
			hand2Received <- env
		}
	}()

	// 连续两次调用（隐式 hand_id 和显式同 label hand_id）都必须在本地拒绝，且不发送任何字节到 hand2。
	for _, target := range []string{"", handLabel} {
		res := executeDeviceTool(context.Background(), bridge, HandCallOptions{
			HandID: target,
			Tool:   "write_stdin",
			Args:   map[string]any{"session_id": sessionID, "chars": "top-secret-stdin\n"},
		})
		if res == nil || res.Success || res.Error == "" {
			t.Fatalf("stale write_stdin (hand_id=%q) should fail locally, got %+v", target, res)
		}
	}

	select {
	case env := <-hand2Received:
		t.Fatalf("replacement Hand received unexpected stdin/RPC for stale session: %+v", env)
	case <-time.After(100 * time.Millisecond):
	}
}
