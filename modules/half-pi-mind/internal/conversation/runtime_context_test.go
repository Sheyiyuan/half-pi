package conversation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

func TestRuntimeContextReadsActiveHandWorkspaceOnEveryTurn(t *testing.T) {
	const handID = "context-hand"
	m, db := newTestManager(t)
	model := &recordingProvider{content: "done"}
	m.config.Provider = model
	actor, err := m.Create("context test")
	if err != nil {
		t.Fatal(err)
	}
	if err := actor.SetActiveHand(handID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const token = "11111111111111111111111111111111"
	const key = "22222222222222222222222222222222"
	authority := m.config.Authority
	authority.Hub.OnHandshake(func(keyInfo hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: keyInfo.Label}, nil
	})
	authority.Hub.OnMessage(authority.HandleHandMessage)
	online := make(chan struct{})
	authority.Hub.OnConnect(func(*hub.Peer) { close(online) })
	dir := t.TempDir()
	transport := &runtimeContextTransport{ctx: ctx, payloads: make(chan protocol.Envelope, 2), workDir: dir, handID: handID}
	stopped := make(chan error, 1)
	go func() {
		stopped <- authority.Hub.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: handID}, token, key,
			&protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "fixture", WorkDir: dir}, transport)
	}()
	select {
	case <-online:
	case err := <-stopped:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	defer func() {
		cancel()
		if err := <-stopped; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()

	path := filepath.Join(dir, "AGENTS.md")
	for turns, body := range []string{"initial content", "initial content", "edited content"} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := actor.Core().Chat(ctx, fmt.Sprintf("turn %d", turns)); err != nil {
			t.Fatal(err)
		}
		last := model.request.Messages[len(model.request.Messages)-1].Content
		if (turns != 1) != strings.Contains(last, body) {
			t.Fatalf("turn %d did not project workspace incrementally: %q", turns, last)
		}
	}
	if runs := authority.Registry.SnapshotsBySession(actor.Core().SessionID()); len(runs) != 0 {
		t.Fatalf("auxiliary reads created conversation runs: %+v", runs)
	}
	if pending, err := m.config.Approvals.Pending(actor.Core().SessionID()); err != nil || len(pending) != 0 {
		t.Fatalf("auxiliary reads requested approval: %+v, %v", pending, err)
	}
	if _, err := actor.Core().PrepareFileWriteGuard(handID, "edit_file", []byte(`{"path":"AGENTS.md"}`)); err == nil {
		t.Fatal("auxiliary reads recorded AGENTS.md as observed for edits")
	}
	history, err := db.GetMessages(actor.Core().SessionID())
	if err != nil || len(history) != 6 || history[2].ContextBlocks != "" {
		t.Fatalf("workspace history = %+v, %v", history, err)
	}
}

type runtimeContextTransport struct {
	ctx      context.Context
	payloads chan protocol.Envelope
	workDir  string
	handID   string
}

func (*runtimeContextTransport) Ready(string) error { return nil }
func (*runtimeContextTransport) Close() error       { return nil }

func (transport *runtimeContextTransport) Read() (protocol.Envelope, error) {
	select {
	case env := <-transport.payloads:
		return env, nil
	case <-transport.ctx.Done():
		return protocol.Envelope{}, io.EOF
	}
}

func (transport *runtimeContextTransport) SendContext(ctx context.Context, env protocol.Envelope) error {
	reply := func(typ string, data any) error {
		answer, err := protocol.NewEnvelope(env.MsgID, typ, data)
		if err != nil {
			return err
		}
		select {
		case transport.payloads <- *answer:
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
		read, _ := executor.FindTool("read_file")
		return reply(protocol.TypeHandInfoResp, protocol.HandInfoResp{
			ID: req.ID, WorkDir: transport.workDir,
			Tools: []protocol.ToolInfo{{Name: read.Name, Description: read.Description, Parameters: read.SchemaParameters()}},
		})
	case protocol.TypeRPC:
		rpc, err := protocol.DecodePayload[protocol.RPC](&env)
		if err != nil {
			return err
		}
		if rpc.Tool != "read_file" || rpc.Args["path"] != "AGENTS.md" || rpc.Args["workspace_instructions"] != true {
			return fmt.Errorf("unexpected workspace RPC %q", rpc.Tool)
		}
		if err := protocol.ValidateRPCApproval(rpc.Approval, rpc, transport.handID, time.Now()); err != nil {
			return err
		}
		if err := reply(protocol.TypeRPCAccepted, protocol.RPCAccepted{RunID: rpc.RunID, StartedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		return reply(protocol.TypeRPCResult, protocol.RPCResult{
			RunID: rpc.RunID, Success: true, Output: tools.ReadWorkspaceInstructions(transport.workDir),
		})
	default:
		return fmt.Errorf("unexpected workspace request %s", env.Type)
	}
}
