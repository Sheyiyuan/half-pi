package lifecycle

import (
	"context"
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

func newTestVaultService(t *testing.T) (*vault.Service, *store.Store) {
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
	return v, db
}

func TestSecretRequireConfirmForcesHumanApproval(t *testing.T) {
	const plaintext = "super-secret-plaintext-token-999"
	v, db := newTestVaultService(t)
	if _, err := db.AddHandCredential("hand-1"); err != nil {
		t.Fatal(err)
	}
	principal, err := db.HandCredentialPrincipalID("hand-1")
	if err != nil {
		t.Fatal(err)
	}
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
			newContext := func() context.Context {
				ctx, _ := vault.WithDispatchAuthorization(requestctx.WithTargetHandSandboxed(t.Context(), true), "hand-1", principal)
				return ctx
			}
			prepared, outcome := runtime.PrepareExternal(newContext(), inv, execTool, rpcDigest)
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
			prepared2, outcome2 := runtime.PrepareExternal(newContext(), inv2, execTool, rpcDigest)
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
		ctx, _ := vault.WithDispatchAuthorization(t.Context(), inv.TargetNode, principal)
		prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, rpcDigest)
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
		ctx, _ := vault.WithDispatchAuthorization(t.Context(), inv.TargetNode, principal)
		if prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, rpcDigest); prepared != nil {
			t.Fatalf("expected hand-2 to be denied, got prepared=%v outcome=%+v", prepared, outcome)
		}

		authorizer.SetVault(nil)
		inv.TargetNode = "hand-1"
		ctx, _ = vault.WithDispatchAuthorization(t.Context(), inv.TargetNode, principal)
		if prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, rpcDigest); prepared != nil {
			t.Fatalf("expected nil vault to fail closed, got prepared=%v outcome=%+v", prepared, outcome)
		}
	})
}

func TestMindLocalExecRejectsVaultHandles(t *testing.T) {
	v, _ := newTestVaultService(t)
	authorizer := NewMindAuthorizer("yolo", security.New(), nil)
	authorizer.SetVault(v)
	runtime := coreexec.NewToolRuntime(authorizer, nil)
	result := runtime.Execute(t.Context(), coreexec.Invocation{
		Tool: "exec_command",
		Args: json.RawMessage(`{"command":"true","secrets":{"TOKEN":"vault:local_token"}}`),
	})
	if result.ExecutionOutcome == coreexec.ExecutionSucceeded || !strings.Contains(result.Output, "require remote Hand execution") {
		t.Fatalf("Mind-local secret result = %+v", result)
	}
}

func TestSecretReviewBypassesSessionAllowance(t *testing.T) {
	v, _ := newTestVaultService(t)
	noConfirm := false
	if _, err := v.Set(vault.SetInput{
		Name: "review_token", Kind: vault.KindEnv, Value: []byte("credential-fixture"), RequireConfirm: &noConfirm,
	}); err != nil {
		t.Fatal(err)
	}
	approver := &recordingApprover{decision: protocol.FaceApprovalAllowSession}
	reviewer := &spyReviewer{}
	authorizer := NewMindAuthorizer("review", security.New().WithMode(security.ModeTrust), approver)
	authorizer.SetReviewer(reviewer)
	authorizer.SetVault(v)
	tool, _ := coreexec.DefaultCatalog().Find("exec_command")
	runtime := coreexec.NewToolRuntime(authorizer, nil)
	run := func(args string) coreexec.Authorization {
		t.Helper()
		ctx, _ := vault.WithDispatchAuthorization(t.Context(), "hand-1", "principal-1")
		prepared, result := runtime.PrepareExternal(ctx, coreexec.Invocation{
			Tool: tool.Name, TargetNode: "hand-1", Args: json.RawMessage(args),
			Meta: corelifecycle.NewMeta(corelifecycle.SourceMind).WithGroup("g1"),
		}, tool, func(frozen coreexec.FrozenInvocation) (string, error) { return frozen.ArgsDigest, nil })
		if prepared == nil {
			t.Fatalf("authorization failed: %+v", result)
		}
		return prepared.Authorization()
	}
	reviewer.verdict = ReviewVerdict{SchemaVersion: 1, Decision: ReviewRequireUser, ReasonCode: "ambiguous_intent", PolicyVersion: "v1"}
	if got := run(`{"command":"chmod 600 config"}`); got.ReasonCode != "user_allow_session" {
		t.Fatalf("could not seed session allowance: %+v", got)
	}
	reviewer.verdict = ReviewVerdict{SchemaVersion: 1, Decision: ReviewAllow, ReasonCode: "safe_operation", PolicyVersion: "v1"}
	const safe = `{"command":"true","secrets":{"TOKEN":"vault:review_token"}}`
	if got := run(safe); got.ReasonCode != "safe_operation" || reviewer.calls.Load() != 2 {
		t.Fatalf("low-risk secret call missed Review: %+v, calls=%d", got, reviewer.calls.Load())
	}
	reviewer.verdict = ReviewVerdict{SchemaVersion: 1, Decision: ReviewRequireUser, ReasonCode: "ambiguous_intent", PolicyVersion: "v1"}
	run(safe)
	if approver.calls.Load() != 2 {
		t.Fatalf("session allowance bypassed Reviewer escalation, calls=%d", approver.calls.Load())
	}
	for _, command := range []string{"printenv TOKEN", `printf "%s" "$TOKEN" | base64`, `cat "$TOKEN" > out`, `python3 -c "import os; print(os.getenv('TOKEN'))"`} {
		raw, err := json.Marshal(map[string]any{"command": command, "secrets": map[string]string{"TOKEN": "vault:review_token"}})
		if err != nil {
			t.Fatal(err)
		}
		got := run(string(raw))
		if got.ReasonCode != "user_allow_session" || !strings.Contains(approver.lastReq.Reason, "may disclose") {
			t.Fatalf("recognized disclosure %q did not force human approval: %+v", command, got)
		}
	}
	if approver.calls.Load() != 6 || reviewer.calls.Load() != 3 {
		t.Fatalf("approval/reviewer calls = %d/%d", approver.calls.Load(), reviewer.calls.Load())
	}
}
