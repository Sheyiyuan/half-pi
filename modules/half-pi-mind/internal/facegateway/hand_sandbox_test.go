package facegateway

import (
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestProjectStaticHandPropagatesSandboxInfo(t *testing.T) {
	peer := &hub.Peer{
		ID:   "hand-sb",
		Type: hub.PeerHand,
		Info: &protocol.HandInfo{
			OS:       "linux",
			Arch:     "amd64",
			Hostname: "devbox",
			Sandbox: &protocol.SandboxInfo{
				Mode:         "workspace-write",
				Backend:      "bwrap",
				AllowNetwork: true,
				Available:    true,
			},
		},
	}
	summary := projectStaticHand(peer)
	if summary.Sandbox == nil {
		t.Fatal("expected HandSummary.Sandbox to be propagated")
	}
	if summary.Sandbox.Mode != "workspace-write" || summary.Sandbox.Backend != "bwrap" || !summary.Sandbox.AllowNetwork || !summary.Sandbox.Available {
		t.Fatalf("unexpected HandSummary.Sandbox: %+v", summary.Sandbox)
	}
	// Verify defensive value copy so mutating summary doesn't mutate peer.Info.
	summary.Sandbox.Mode = "read-only"
	if peer.Info.Sandbox.Mode != "workspace-write" {
		t.Fatal("mutating HandSummary.Sandbox should not mutate peer.Info.Sandbox")
	}
}
