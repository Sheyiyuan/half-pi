package hand

import (
	"context"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/config"
)

type spySandboxRunner struct {
	info      sandbox.Info
	wrapCount atomic.Int32
}

func (s *spySandboxRunner) Wrap(cmd *exec.Cmd) (*exec.Cmd, error) {
	s.wrapCount.Add(1)
	return cmd, nil
}

func (s *spySandboxRunner) Info() sandbox.Info {
	return s.info
}

func boolPointer(v bool) *bool { return &v }

func signedApproval(t *testing.T, rpc protocol.RPC, handID string) *protocol.Approval {
	t.Helper()
	digest, err := protocol.RPCApprovalDigest(rpc, handID)
	if err != nil {
		t.Fatalf("RPCApprovalDigest: %v", err)
	}
	now := time.Now()
	return &protocol.Approval{
		Approved:   true,
		Source:     "face",
		Mode:       "normal",
		Approver:   "user-1",
		Reason:     "approved",
		OneShot:    true,
		ArgsDigest: digest,
		ApprovedAt: now.Add(-time.Second).UnixMilli(),
		ExpiresAt:  now.Add(time.Minute).UnixMilli(),
	}
}

func TestInitSandboxAutoFallbackVsExplicitFailClosed(t *testing.T) {
	workDir := t.TempDir()
	missingBwrap := "/nonexistent/half-pi-bwrap-binary"

	autoCfg := &config.Config{
		Hand: config.HandConfig{
			WorkDir: workDir,
			Sandbox: config.SandboxConfig{
				Mode:      "auto",
				BwrapPath: missingBwrap,
			},
		},
	}
	sb, err := InitSandbox(t.Context(), autoCfg)
	if err != nil {
		t.Fatalf("auto mode should fall back cleanly, got error: %v", err)
	}
	info := sb.Info()
	if info.Mode != sandbox.ModeDangerFullAccess || info.Available || info.Backend != sandbox.BackendNone || !info.AllowNetwork {
		t.Fatalf("unexpected fallback sandbox info: %+v", info)
	}

	for _, mode := range []string{"workspace-write", "read-only"} {
		explicitCfg := &config.Config{
			Hand: config.HandConfig{
				WorkDir: workDir,
				Sandbox: config.SandboxConfig{
					Mode:      mode,
					BwrapPath: missingBwrap,
				},
			},
		}
		if _, err := InitSandbox(t.Context(), explicitCfg); err == nil {
			t.Fatalf("explicit mode %q with unavailable backend must fail closed", mode)
		}
	}
}

func TestCollectHandInfoWithSandbox(t *testing.T) {
	sbInfo := sandbox.Info{
		Mode:         sandbox.ModeWorkspaceWrite,
		Backend:      sandbox.BackendBwrap,
		AllowNetwork: true,
		Available:    true,
	}
	info := CollectHandInfoWithSandbox(&sbInfo)
	if info.Sandbox == nil {
		t.Fatal("expected SandboxInfo to be populated")
	}
	if info.Sandbox.Mode != "workspace-write" || info.Sandbox.Backend != "bwrap" || !info.Sandbox.AllowNetwork || !info.Sandbox.Available {
		t.Fatalf("unexpected HandInfo.Sandbox: %+v", info.Sandbox)
	}
}

func TestHandRejectsExecWhenExplicitSandboxUnavailable(t *testing.T) {
	cfg := &config.Config{
		Hand: config.HandConfig{
			ID:      "fail-closed-hand",
			WorkDir: t.TempDir(),
			Sandbox: config.SandboxConfig{
				Mode:      "workspace-write",
				BwrapPath: "/nonexistent/half-pi-bwrap-binary",
			},
		},
	}
	rejectedCh := make(chan protocol.RPCRejected, 1)
	h := startTestHand(t, "fail-closed-hand", cfg, func(msg protocol.Envelope) {
		if msg.Type == protocol.TypeRPCRejected {
			rej, _ := protocol.DecodePayload[protocol.RPCRejected](&msg)
			rejectedCh <- rej
		}
	})

	env, err := protocol.NewEnvelope("", protocol.TypeRPC,
		testRPC("sandbox-fail-1", "exec_command", map[string]any{"command": "echo hi"}, 3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SendToType(hub.PeerHand, "fail-closed-hand", *env); err != nil {
		t.Fatal(err)
	}
	select {
	case rej := <-rejectedCh:
		if rej.Code != protocol.RejectCheckFailed {
			t.Fatalf("reject code = %q, want %q (reason=%s)", rej.Code, protocol.RejectCheckFailed, rej.Reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for sandbox fail-closed rejection")
	}
}

func TestHandSandboxEscalatePolicies(t *testing.T) {
	t.Run("rejects escalation when allow_escalate is false even with valid approval", func(t *testing.T) {
		const handID = "no-escalate-hand"
		cfg := &config.Config{
			Hand: config.HandConfig{
				ID:      handID,
				WorkDir: t.TempDir(),
				Sandbox: config.SandboxConfig{
					Mode:          "auto",
					AllowEscalate: boolPointer(false),
				},
			},
		}
		rejectedCh := make(chan protocol.RPCRejected, 1)
		h := hub.New()
		h.OnMessage(func(_ *hub.Peer, msg protocol.Envelope) {
			if msg.Type == protocol.TypeRPCRejected {
				rej, _ := protocol.DecodePayload[protocol.RPCRejected](&msg)
				rejectedCh <- rej
			}
		})
		session := testHandDialer(t, h)(handID)
		handNode := New(session, cfg)
		spy := &spySandboxRunner{info: sandbox.Info{
			Mode: sandbox.ModeWorkspaceWrite, Backend: sandbox.BackendBwrap, AllowNetwork: true, Available: true,
		}}
		handNode.SetSandbox(spy)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go handNode.Serve(ctx)

		rpc := testRPC("esc-denied-1", "exec_command", map[string]any{
			"command":          "echo escalated",
			"sandbox_escalate": true,
			"justification":    "need host access",
		}, 3*time.Second)
		rpc.Approval = signedApproval(t, rpc, handID)
		env, _ := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
		if err := h.SendToType(hub.PeerHand, handID, *env); err != nil {
			t.Fatal(err)
		}
		select {
		case rej := <-rejectedCh:
			if rej.Code != protocol.RejectCheckFailed {
				t.Fatalf("reject code = %q, want %q (reason=%s)", rej.Code, protocol.RejectCheckFailed, rej.Reason)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for allow_escalate=false rejection")
		}
	})

	t.Run("wraps normal exec and bypasses sandbox only on approved escalation", func(t *testing.T) {
		const handID = "spy-sandbox-hand"
		cfg := &config.Config{
			Hand: config.HandConfig{
				ID:      handID,
				WorkDir: t.TempDir(),
				Sandbox: config.SandboxConfig{
					Mode:          "auto",
					AllowEscalate: boolPointer(true),
				},
			},
		}
		resultCh := make(chan protocol.RPCResult, 2)
		rejectedCh := make(chan protocol.RPCRejected, 2)
		h := hub.New()
		h.OnMessage(func(_ *hub.Peer, msg protocol.Envelope) {
			switch msg.Type {
			case protocol.TypeRPCResult:
				res, _ := protocol.DecodePayload[protocol.RPCResult](&msg)
				resultCh <- res
			case protocol.TypeRPCRejected:
				rej, _ := protocol.DecodePayload[protocol.RPCRejected](&msg)
				rejectedCh <- rej
			}
		})
		session := testHandDialer(t, h)(handID)
		handNode := New(session, cfg)
		spy := &spySandboxRunner{info: sandbox.Info{
			Mode: sandbox.ModeWorkspaceWrite, Backend: sandbox.BackendBwrap, AllowNetwork: true, Available: true,
		}}
		handNode.SetSandbox(spy)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go handNode.Serve(ctx)

		// 1. Normal exec_command must pass through sandbox Wrap.
		normalRPC := testRPC("normal-1", "exec_command", map[string]any{"command": "echo sandboxed"}, 3*time.Second)
		env1, _ := protocol.NewEnvelope("", protocol.TypeRPC, normalRPC)
		if err := h.SendToType(hub.PeerHand, handID, *env1); err != nil {
			t.Fatal(err)
		}
		select {
		case res := <-resultCh:
			if !res.Success {
				t.Fatalf("normal exec failed: %s", res.Error)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for normal exec result")
		}
		if got := spy.wrapCount.Load(); got != 1 {
			t.Fatalf("wrapCount after normal exec = %d, want 1", got)
		}

		// 2. Escalation without Mind approval must be rejected.
		unapprovedRPC := testRPC("esc-unapproved", "exec_command", map[string]any{
			"command":          "echo unapproved",
			"sandbox_escalate": true,
			"justification":    "missing approval",
		}, 3*time.Second)
		env2, _ := protocol.NewEnvelope("", protocol.TypeRPC, unapprovedRPC)
		if err := h.SendToType(hub.PeerHand, handID, *env2); err != nil {
			t.Fatal(err)
		}
		select {
		case rej := <-rejectedCh:
			if rej.Code != protocol.RejectApprovalRequired {
				t.Fatalf("reject code = %q, want %q", rej.Code, protocol.RejectApprovalRequired)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for unapproved escalation rejection")
		}

		// 3. Escalation with valid one-shot Mind approval bypasses sandbox Wrap for this invocation.
		approvedRPC := testRPC("esc-approved", "exec_command", map[string]any{
			"command":          "echo bypassed",
			"sandbox_escalate": true,
			"justification":    "user approved host command",
		}, 3*time.Second)
		approvedRPC.Approval = signedApproval(t, approvedRPC, handID)
		env3, _ := protocol.NewEnvelope("", protocol.TypeRPC, approvedRPC)
		if err := h.SendToType(hub.PeerHand, handID, *env3); err != nil {
			t.Fatal(err)
		}
		select {
		case res := <-resultCh:
			if !res.Success {
				t.Fatalf("approved escalation failed: %s", res.Error)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for approved escalation result")
		}
		if got := spy.wrapCount.Load(); got != 1 {
			t.Fatalf("wrapCount after approved escalation = %d, want still 1", got)
		}
	})
}
