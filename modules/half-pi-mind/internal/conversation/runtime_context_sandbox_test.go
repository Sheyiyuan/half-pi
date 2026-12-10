package conversation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestFormatHandSandbox(t *testing.T) {
	cases := []struct {
		info *protocol.SandboxInfo
		want string
	}{
		{info: nil, want: ""},
		{info: &protocol.SandboxInfo{Mode: "workspace-write", Backend: "bwrap", AllowNetwork: true, Available: true}, want: "workspace-write (bwrap, net=on)"},
		{info: &protocol.SandboxInfo{Mode: "read-only", Backend: "bwrap", AllowNetwork: false, Available: true}, want: "read-only (bwrap, net=off)"},
		{info: &protocol.SandboxInfo{Mode: "danger-full-access", Backend: "none", AllowNetwork: true, Available: false}, want: "danger-full-access (none)"},
	}
	for _, tc := range cases {
		if got := formatHandSandbox(tc.info); got != tc.want {
			t.Errorf("formatHandSandbox(%+v) = %q, want %q", tc.info, got, tc.want)
		}
	}
}

func TestRuntimeContextProjectsHandSandbox(t *testing.T) {
	const handID = "sandbox-ctx-hand"
	m, _ := newTestManager(t)
	model := &recordingProvider{content: "done"}
	m.config.Provider = model
	actor, err := m.Create("sandbox context test")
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
			&protocol.HandInfo{
				OS: "linux", Arch: "amd64", Hostname: "fixture", WorkDir: dir,
				Sandbox: &protocol.SandboxInfo{
					Mode: "workspace-write", Backend: "bwrap", AllowNetwork: true, Available: true,
				},
			}, transport)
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

	if _, err := actor.Core().Chat(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	last := model.request.Messages[len(model.request.Messages)-1].Content
	wantAttr := `sandbox="workspace-write (bwrap, net=on)"`
	if !strings.Contains(last, wantAttr) {
		t.Fatalf("runtime_context missing %s:\n%s", wantAttr, last)
	}
}
