package lifecycle

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func newTestVaultService(t *testing.T) *vault.Service {
	t.Helper()
	db, err := store.New(filepath.Join(t.TempDir(), "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	v, err := vault.NewFromKeyPath(db, filepath.Join(t.TempDir(), "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	return v
}

func TestSecretRequireConfirmForcesHumanApproval(t *testing.T) {
	const plaintext = "super-secret-plaintext-token-999"
	v := newTestVaultService(t)
	confirmTrue := true
	if _, err := v.Set(vault.SetInput{
		Name:           "deploy_token",
		Kind:           vault.KindEnv,
		Value:          []byte(plaintext),
		AllowedHands:   []string{"hand-1"},
		RequireConfirm: &confirmTrue,
	}); err != nil {
		t.Fatal(err)
	}

	execTool, ok := coreexec.DefaultCatalog().Find("exec_command")
	if !ok {
		t.Fatal("exec_command not registered")
	}
	args := json.RawMessage(`{"command":"echo ok","secrets":{"DEPLOY_TOKEN":"vault:deploy_token"}}`)
	rpcDigest := func(frozen coreexec.FrozenInvocation) (string, error) {
		var parsed map[string]any
		_ = json.Unmarshal(frozen.Args, &parsed)
		return protocol.RPCApprovalDigest(protocol.RPC{
			RunID: "run-sec", Tool: "exec_command", Args: parsed,
		}, "hand-1")
	}

	for _, mode := range []string{"review", "yolo", "normal"} {
		t.Run(mode, func(t *testing.T) {
			approver := &recordingApprover{decision: protocol.FaceApprovalAllowSession}
			reviewer := &spyReviewer{}
			authorizer := NewMindAuthorizer(mode, security.New(), approver)
			authorizer.SetReviewer(reviewer)
			authorizer.SetVault(v)
			runtime := coreexec.NewToolRuntime(authorizer, nil)

			inv := coreexec.Invocation{
				Meta:              corelifecycle.NewMeta(corelifecycle.SourceMind).WithGroup("g1"),
				Tool:              "exec_command",
				TargetNode:        "hand-1",
				Args:              args,
				ForceUserApproval: true,
			}
			ctx := requestctx.WithTargetHandSandboxed(t.Context(), true)
			prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, rpcDigest)
			if prepared == nil || !prepared.Authorization().Allowed {
				t.Fatalf("expected human-approved secret access to succeed, outcome=%+v", outcome)
			}
			if reviewer.calls.Load() != 0 {
				t.Fatalf("AI Reviewer must NEVER be called for require_confirm secret, calls=%d", reviewer.calls.Load())
			}
			if approver.calls.Load() != 1 {
				t.Fatalf("human approver calls = %d, want 1", approver.calls.Load())
			}
			if !strings.Contains(approver.lastReq.Reason, "vault:deploy_token") {
				t.Fatalf("approval reason = %q, want handle vault:deploy_token", approver.lastReq.Reason)
			}
			if strings.Contains(approver.lastReq.Reason, plaintext) {
				t.Fatalf("approval reason leaked plaintext secret!")
			}

			// AllowSession MUST NOT cache auto-allow for subsequent require_confirm secret calls.
			inv2 := inv
			inv2.RunID = "run-sec-2"
			prepared2, outcome2 := runtime.PrepareExternal(ctx, inv2, execTool, rpcDigest)
			if prepared2 == nil || !prepared2.Authorization().Allowed {
				t.Fatalf("second secret call failed: %+v", outcome2)
			}
			if approver.calls.Load() != 2 {
				t.Fatalf("second require_confirm secret call must still prompt human, approver calls = %d", approver.calls.Load())
			}
		})
	}

	t.Run("strict_denied", func(t *testing.T) {
		approver := &recordingApprover{decision: protocol.FaceApprovalAllowOnce}
		authorizer := NewMindAuthorizer("strict", security.New(), approver)
		authorizer.SetVault(v)
		runtime := coreexec.NewToolRuntime(authorizer, nil)
		inv := coreexec.Invocation{
			Meta:              corelifecycle.NewMeta(corelifecycle.SourceMind).WithGroup("g1"),
			Tool:              "exec_command",
			TargetNode:        "hand-1",
			Args:              args,
			ForceUserApproval: true,
		}
		prepared, outcome := runtime.PrepareExternal(t.Context(), inv, execTool, rpcDigest)
		if prepared != nil || outcome.ErrorCode != "authorizer_denied" {
			t.Fatalf("strict mode must deny require_confirm secret, prepared=%v outcome=%+v", prepared, outcome)
		}
		if approver.calls.Load() != 0 {
			t.Fatalf("strict mode must not prompt user, calls=%d", approver.calls.Load())
		}
	})

	t.Run("allowed_hands_mismatch_and_vault_nil", func(t *testing.T) {
		approver := &recordingApprover{decision: protocol.FaceApprovalAllowOnce}
		authorizer := NewMindAuthorizer("yolo", security.New(), approver)
		authorizer.SetVault(v)
		runtime := coreexec.NewToolRuntime(authorizer, nil)
		inv := coreexec.Invocation{
			Meta:       corelifecycle.NewMeta(corelifecycle.SourceMind).WithGroup("g1"),
			Tool:       "exec_command",
			TargetNode: "hand-2",
			Args:       args,
		}
		if prepared, outcome := runtime.PrepareExternal(t.Context(), inv, execTool, rpcDigest); prepared != nil {
			t.Fatalf("expected hand-2 to be denied, got prepared=%v outcome=%+v", prepared, outcome)
		}

		authorizer.SetVault(nil)
		inv.TargetNode = "hand-1"
		if prepared, outcome := runtime.PrepareExternal(t.Context(), inv, execTool, rpcDigest); prepared != nil {
			t.Fatalf("expected nil vault to fail closed, got prepared=%v outcome=%+v", prepared, outcome)
		}
	})
}
