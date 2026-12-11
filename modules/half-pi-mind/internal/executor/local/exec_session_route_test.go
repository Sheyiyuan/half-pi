package local

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func connectSessionFixtureHand(t *testing.T, h *hub.Hub, label string, transport hub.Transport) *hub.Peer {
	t.Helper()
	credentials := testHandCredentials(label)
	go func() {
		_ = h.ServeTransport(t.Context(), hub.PeerKey{Type: hub.PeerHand, Label: label},
			credentials.Token, credentials.ApplicationKey, credentials.Info, transport)
	}()
	return waitForTestHand(t, h, label)
}

func TestRemoteBridgeExecSessionOwnership(t *testing.T) {
	h := hub.New()
	enableTestHandshake(h)
	t.Cleanup(h.Close)
	connect := func(label string) *hub.Peer {
		return connectSessionFixtureHand(t, h, label, &handControlTransport{ctx: t.Context()})
	}
	first, second := connect("hand-a"), connect("hand-b")
	b := &RemoteBridge{Hub: h}
	const sid = "ab0123456789abcdab0123456789abcd"
	stdoutOnly := &protocol.RPCResult{Success: true, Output: "[session_id=" + sid + " running=true]"}
	if err := b.applyExecSessionResult("exec_command", "", second, nil, stdoutOnly); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.LookupExecSession(sid); ok {
		t.Fatal("stdout created an ownership binding")
	}
	start := &protocol.RPCResult{Success: true, ExecSession: &protocol.ExecSessionResult{ID: sid}}
	if err := b.applyExecSessionResult("exec_command", "", first, nil, start); err != nil {
		t.Fatal(err)
	}
	if err := b.applyExecSessionResult("exec_command", "", second, nil, start); err == nil {
		t.Fatal("second peer overwrote the original ownership")
	}

	for i := range maxTrackedExecSessions - 1 {
		if err := b.recordExecSession(fmt.Sprintf("%032x", i), first, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.recordExecSession("too-many", first, nil); err == nil {
		t.Fatal("new ownership should fail at capacity")
	}
	if err := b.applyExecSessionResult("write_stdin", sid, first, nil, &protocol.RPCResult{
		Error: "temporary polling error",
	}); err != nil {
		t.Fatal(err)
	}
	exit := &protocol.RPCResult{ExecSession: &protocol.ExecSessionResult{ID: sid, Exited: true}}
	if err := b.applyExecSessionResult("write_stdin", sid, second, nil, exit); err != nil {
		t.Fatal(err)
	}
	if owner, ok := b.LookupExecSession(sid); !ok || owner != first.ID {
		t.Fatalf("ownership lost after capacity or failed polling: %q, %t", owner, ok)
	}
	if err := b.applyExecSessionResult("write_stdin", sid, first, nil, exit); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.LookupExecSession(sid); ok {
		t.Fatal("confirmed owner exit retained the binding")
	}

	staleID := fmt.Sprintf("%032x", 0)
	h.RemovePeer(first)
	replacement := connect(first.ID)
	if replacement == first || replacement.PrincipalID != first.PrincipalID {
		t.Fatal("test did not reconnect the same credential")
	}
	if _, _, _, err := b.ResolveExecSession(staleID, replacement.ID); err == nil {
		t.Fatal("reconnection inherited a session from the previous connection")
	}
	if err := b.recordExecSession(staleID, replacement, nil); err == nil {
		t.Fatal("replacement overwrote an existing session binding")
	}
}

func TestUnknownExecSessionCannotUseDefaultOrExplicitRemoteHand(t *testing.T) {
	h := hub.New()
	enableTestHandshake(h)
	t.Cleanup(h.Close)
	transport := &countingExecTransport{handControlTransport: handControlTransport{
		ctx: t.Context(), incoming: make(chan protocol.Envelope, 1),
	}}
	peer := connectSessionFixtureHand(t, h, "hand-a", transport)
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(h, runs, nil)
	defer authority.Close()
	b := &RemoteBridge{Hub: h, Runs: runs, Authority: authority,
		PrepareRemote: testRemotePreparer(nil), ActiveHand: func() string { return peer.ID }}
	for _, target := range []string{"", peer.ID} {
		result := executeDeviceTool(t.Context(), b, HandCallOptions{
			HandID: target, Tool: "write_stdin", Args: map[string]any{"session_id": "unknown", "chars": "fixture"},
		})
		if result.Success || !strings.Contains(result.Error, "远程 exec session 未知") {
			t.Fatalf("unknown session with target %q = %+v", target, result)
		}
	}
	if transport.requests != 0 {
		t.Fatalf("unknown session reached Hand %d times", transport.requests)
	}
}

type countingExecTransport struct {
	handControlTransport
	requests int
}

func (t *countingExecTransport) SendContext(ctx context.Context, env protocol.Envelope) error {
	t.requests++
	if env.Type == protocol.TypeHandInfoReq {
		req, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
		if err != nil {
			return err
		}
		tool, _ := executor.FindTool("exec_command")
		reply, err := protocol.NewEnvelope(env.MsgID, protocol.TypeHandInfoResp, protocol.HandInfoResp{
			ID: req.ID, WorkDir: t.workspace, Host: "test", OS: "linux",
			Tools: []protocol.ToolInfo{{Name: tool.Name, Description: tool.Description, Parameters: tool.SchemaParameters()}},
		})
		if err != nil {
			return err
		}
		select {
		case t.incoming <- *reply:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return t.handControlTransport.SendContext(ctx, env)
}
