package remoteexec_test

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/events"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestHandSecretOutputRedactedBeforeAuditProjectionAndRunSnapshot(t *testing.T) {
	const secret = "left-HIDDEN-right"
	const marker = "***REDACTED:test_key***"
	db, err := store.New(filepath.Join(t.TempDir(), "secret-ingress.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := hub.New()
	peer := connectSecretTestHand(t, h)
	registry := remoteexec.NewRegistry(db)
	bus := events.NewEventBus()
	defer bus.Close()
	writer := &secretEventWriter{}
	bus.Subscribe(writer)
	authority := remoteexec.NewAuthority(h, registry, bus)
	matcher := security.NewSecretRedactor([]security.RedactionSecret{{Name: "test_key", Value: []byte(secret)}})
	if err := registry.Create("unbound", "conversation", peer.ID, "exec_command"); err != nil {
		t.Fatal(err)
	}
	if err := registry.BindSecretRedactor("unbound", peer.ID, peer.SessionID(), matcher); err == nil {
		t.Fatal("attached matcher without a prebound connection")
	}
	createRun := func(id string) {
		t.Helper()
		if err := registry.CreateForPeer(id, "conversation", peer.ID, peer.SessionID(), "exec_command", remoteexec.AuditMetadata{}); err != nil {
			t.Fatal(err)
		}
		if err := registry.BindSecretRedactor(id, peer.ID, "different-session", matcher); err == nil {
			t.Fatal("bound matcher to a different connection")
		}
		if err := registry.BindSecretRedactor(id, peer.ID, peer.SessionID(), matcher); err != nil {
			t.Fatal(err)
		}
		for _, status := range []protocol.RunStatus{protocol.RunApproved, protocol.RunSent} {
			if err := registry.Transition(id, status); err != nil {
				t.Fatal(err)
			}
		}
	}
	handle := func(from *hub.Peer, typ string, payload any) {
		t.Helper()
		env, err := protocol.NewEnvelope("", typ, payload)
		if err != nil {
			t.Fatal(err)
		}
		authority.HandleHandMessage(from, *env)
	}
	const runID = "secret-run"
	createRun(runID)
	var projected []string
	defer authority.BindProgressPolicy(runID, func(observation remoteexec.ProgressObservation) bool {
		projected = append(projected, observation.Progress.Data)
		return true
	})()
	handle(peer, protocol.TypeRPCAccepted, protocol.RPCAccepted{RunID: runID, StartedAt: time.Now().UnixMilli()})
	progress := func(from *hub.Peer, seq int64, kind protocol.ProgressKind, data string) {
		t.Helper()
		handle(from, protocol.TypeRPCProgress, protocol.RPCProgress{RunID: runID, Seq: seq, Kind: kind, Data: data})
	}
	progress(peer, 1, protocol.ProgressStdout, "visible prefix left-HID")
	progress(&hub.Peer{ID: peer.ID, Type: peer.Type}, 2, protocol.ProgressStdout, "WRONG-CONNECTION-OUTPUT")
	progress(peer, 2, protocol.ProgressStderr, strings.Repeat("stderr text ", 6))
	progress(peer, 2, protocol.ProgressStdout, "ignored duplicate")
	progress(peer, 3, protocol.ProgressStdout, "DEN-right")
	// Invalid structural fields can also contain arbitrary text from the Hand.
	progress(peer, 4, protocol.ProgressKind(secret), "invalid kind")
	handle(peer, protocol.TypeRPCCancelResult, protocol.RPCCancelResult{RunID: runID, Status: protocol.CancelFailed, Error: "cancel " + secret})
	block := protocol.ToolResultBlock{
		Kind: protocol.ToolResultBlockDiff, Title: "title " + secret,
		Content: secret, Bytes: len(secret), Warnings: []string{"warning " + secret},
	}
	handle(peer, protocol.TypeRPCResult, protocol.RPCResult{
		RunID: runID, Output: "result " + secret, Error: "error " + secret,
		Blocks: []protocol.ToolResultBlock{block}, ProgressDigest: "sha256:" + strings.Repeat("a", 64),
	})
	run, ok := registry.Snapshot(runID)
	if !ok || run.Status != protocol.RunFailed || run.Result == nil || run.Result.ProgressDigest != "" ||
		run.Result.Output != "result "+marker || run.Error != "error "+marker || len(run.Result.Blocks) != 1 {
		t.Fatalf("unsafe run result %+v", run)
	}
	gotBlock := run.Result.Blocks[0]
	if gotBlock.Title != "title "+marker || gotBlock.Content != marker || gotBlock.Bytes != len(marker) ||
		len(gotBlock.Warnings) != 1 || gotBlock.Warnings[0] != "warning "+marker {
		t.Fatalf("unsafe block %+v", gotBlock)
	}
	storedRun, err := db.GetRemoteRun(runID)
	if err != nil || storedRun.Error != "error "+marker {
		t.Fatalf("unsafe stored result %+v: %v", storedRun, err)
	}
	audit, err := db.ListRemoteRunEvents(runID)
	if err != nil {
		t.Fatal(err)
	}
	var auditStdout strings.Builder
	var sawCancel bool
	for _, event := range audit {
		checkSecretIngressText(t, event.Message, secret)
		if event.Type == "progress" && event.Kind == protocol.ProgressStdout {
			auditStdout.WriteString(event.Message)
		}
		if event.Type == "cancel_failed" && event.Message == "cancel "+marker {
			sawCancel = true
		}
	}
	if !sawCancel || !strings.Contains(auditStdout.String(), "visible prefix "+marker) ||
		!strings.Contains(strings.Join(projected, ""), marker) {
		t.Fatalf("redacted progress or cancel missing from audit or projection: %q, %q, %t", auditStdout.String(), projected, sawCancel)
	}
	checkSecretIngressText(t, strings.Join(projected, ""), secret)
	const rejectionID = "secret-rejection"
	createRun(rejectionID)
	handle(peer, protocol.TypeRPCRejected, protocol.RPCRejected{RunID: rejectionID, Code: protocol.RejectCheckFailed, Reason: "rejected " + secret})
	rejection, _ := registry.Snapshot(rejectionID)
	storedRejection, err := db.GetRemoteRun(rejectionID)
	if rejection.Rejection == nil || rejection.Rejection.Reason != "rejected "+marker || err != nil || storedRejection.Error != "rejected "+marker {
		t.Fatalf("unsafe rejection: %+v, %+v, %v", rejection, storedRejection, err)
	}
	bus.Close()
	writer.mu.Lock()
	defer writer.mu.Unlock()
	var busStdout strings.Builder
	for _, event := range writer.events {
		checkSecretIngressText(t, fmt.Sprint(event.Message, event.Data), secret)
		if data, ok := event.Data.(remoteexec.ToolProgressEventData); ok && data.Kind == protocol.ProgressStdout {
			busStdout.WriteString(data.Data)
		}
	}
	if busStdout.String() != auditStdout.String() {
		t.Fatalf("EventBus and SQLite stdout differ: %q vs %q", busStdout.String(), auditStdout.String())
	}
}

func checkSecretIngressText(t *testing.T, text, secret string) {
	t.Helper()
	for _, unsafe := range []string{secret, "left-HID", "DEN-right", "WRONG-CONNECTION-OUTPUT", "ignored duplicate"} {
		if strings.Contains(text, unsafe) {
			t.Fatalf("unsafe Hand output crossed the ingress boundary: %q", text)
		}
	}
}

type secretEventWriter struct {
	mu     sync.Mutex
	events []events.Event
}

func (w *secretEventWriter) WriteEvent(event events.Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, event)
	return nil
}

func (w *secretEventWriter) Close() error { return nil }

type secretTestTransport struct{ ctx context.Context }

func (p secretTestTransport) Ready(string) error { return nil }

func (p secretTestTransport) Read() (protocol.Envelope, error) {
	<-p.ctx.Done()
	return protocol.Envelope{}, io.EOF
}

func (p secretTestTransport) SendContext(context.Context, protocol.Envelope) error { return nil }

func (p secretTestTransport) Close() error { return nil }

func connectSecretTestHand(t *testing.T, h *hub.Hub) *hub.Peer {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	token, applicationKey := strings.Repeat("a", 32), strings.Repeat("b", 32)
	connected := make(chan *hub.Peer, 1)
	h.OnConnect(func(peer *hub.Peer) { connected <- peer })
	h.OnHandshake(func(hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: applicationKey, PrincipalID: "hand-principal"}, nil
	})
	stopped := make(chan error, 1)
	go func() {
		key := hub.PeerKey{Type: hub.PeerHand, Label: "test-hand"}
		info := &protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "test"}
		stopped <- h.ServeTransport(ctx, key, token, applicationKey, info, secretTestTransport{ctx: ctx})
	}()
	t.Cleanup(func() {
		cancel()
		h.Close()
	})
	select {
	case peer := <-connected:
		return peer
	case err := <-stopped:
		t.Fatalf("authenticate Hand: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Hand did not connect")
	}
	return nil
}
