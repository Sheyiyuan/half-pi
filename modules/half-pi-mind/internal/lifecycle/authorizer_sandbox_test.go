package lifecycle

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

type spyReviewer struct {
	calls   atomic.Int32
	verdict ReviewVerdict
}

func (r *spyReviewer) Review(_ context.Context, _ ReviewRequest) (ReviewVerdict, error) {
	r.calls.Add(1)
	if r.verdict.Decision == "" {
		return ReviewVerdict{
			SchemaVersion: 1,
			Decision:      ReviewAllow,
			ReasonCode:    "review_allow",
			Summary:       "allowed by spy reviewer",
			PolicyVersion: "v1",
		}, nil
	}
	return r.verdict, nil
}

type recordingApprover struct {
	calls    atomic.Int32
	decision protocol.FaceApprovalDecision
	lastReq  approval.Request
}

func (a *recordingApprover) Confirm(_ context.Context, req approval.Request) approval.Resolution {
	a.calls.Add(1)
	a.lastReq = req
	dec := a.decision
	if dec == "" {
		dec = protocol.FaceApprovalAllowOnce
	}
	return approval.Resolution{
		ApprovalID: "apr-sandbox",
		Decision:   dec,
		Actor:      approval.Actor{ID: "user-1", Source: "face"},
	}
}

func TestSandboxEscalateForcesHumanApprovalInReviewAndYolo(t *testing.T) {
	for _, mode := range []string{"review", "yolo", "normal"} {
		t.Run(mode, func(t *testing.T) {
			approver := &recordingApprover{decision: protocol.FaceApprovalAllowSession}
			reviewer := &spyReviewer{}
			authorizer := NewMindAuthorizer(mode, security.New(), approver)
			authorizer.SetReviewer(reviewer)
			runtime := coreexec.NewToolRuntime(authorizer, nil)

			args := json.RawMessage(`{"command":"ls -la","sandbox_escalate":true,"justification":"inspect host mount"}`)
			inv := coreexec.Invocation{
				Meta:              corelifecycle.NewMeta(corelifecycle.SourceMind).WithGroup("g1"),
				Tool:              "exec_command",
				TargetNode:        "hand-1",
				Args:              args,
				ForceUserApproval: true,
			}
			execTool, ok := coreexec.DefaultCatalog().Find("exec_command")
			if !ok {
				t.Fatal("exec_command not registered")
			}
			rpcDigest := func(frozen coreexec.FrozenInvocation) (string, error) {
				var parsed map[string]any
				_ = json.Unmarshal(frozen.Args, &parsed)
				return protocol.RPCApprovalDigest(protocol.RPC{
					RunID: "run-esc", Tool: "exec_command", Args: parsed,
				}, "hand-1")
			}

			ctx := requestctx.WithTargetHandSandboxed(t.Context(), true)
			prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, rpcDigest)
			if prepared == nil || !prepared.Authorization().Allowed {
				t.Fatalf("expected human-approved escalation to succeed, outcome=%+v", outcome)
			}
			if reviewer.calls.Load() != 0 {
				t.Fatalf("AI Reviewer must NEVER be called for sandbox_escalate, calls=%d", reviewer.calls.Load())
			}
			if approver.calls.Load() != 1 {
				t.Fatalf("human approver calls = %d, want 1", approver.calls.Load())
			}
			if !strings.Contains(approver.lastReq.Reason, "inspect host mount") {
				t.Fatalf("approval reason = %q, want justification included", approver.lastReq.Reason)
			}
			wantDigest, _ := protocol.RPCApprovalDigest(protocol.RPC{
				RunID: "run-esc", Tool: "exec_command", Args: map[string]any{
					"command": "ls -la", "sandbox_escalate": true, "justification": "inspect host mount",
				},
			}, "hand-1")
			if approver.lastReq.ArgsDigest != wantDigest {
				t.Fatalf("approval args_digest = %q, want %q", approver.lastReq.ArgsDigest, wantDigest)
			}

			// AllowSession MUST NOT cache auto-allow for subsequent sandbox_escalate calls.
			prepared2, _ := runtime.PrepareExternal(ctx, inv, execTool, rpcDigest)
			if prepared2 == nil || !prepared2.Authorization().Allowed {
				t.Fatal("expected second human-approved escalation to succeed")
			}
			if approver.calls.Load() != 2 {
				t.Fatalf("second sandbox_escalate must still prompt human, approver calls = %d", approver.calls.Load())
			}
		})
	}
}

func TestSandboxEscalateDeniedInStrictAndWithoutJustification(t *testing.T) {
	execTool, _ := coreexec.DefaultCatalog().Find("exec_command")
	digest := func(frozen coreexec.FrozenInvocation) (string, error) { return frozen.ArgsDigest, nil }

	t.Run("strict mode denies escalation", func(t *testing.T) {
		approver := &recordingApprover{}
		authorizer := NewMindAuthorizer("strict", security.New(), approver)
		runtime := coreexec.NewToolRuntime(authorizer, nil)
		inv := coreexec.Invocation{
			Meta: corelifecycle.NewMeta(corelifecycle.SourceMind),
			Tool: "exec_command", TargetNode: "hand-1",
			Args:              json.RawMessage(`{"command":"ls","sandbox_escalate":true,"justification":"host access"}`),
			ForceUserApproval: true,
		}
		prepared, _ := runtime.PrepareExternal(t.Context(), inv, execTool, digest)
		if prepared != nil || approver.calls.Load() != 0 {
			t.Fatalf("strict mode must deny sandbox_escalate without prompting user")
		}
	})

	t.Run("empty justification denied deterministically", func(t *testing.T) {
		approver := &recordingApprover{}
		authorizer := NewMindAuthorizer("normal", security.New(), approver)
		runtime := coreexec.NewToolRuntime(authorizer, nil)
		inv := coreexec.Invocation{
			Meta: corelifecycle.NewMeta(corelifecycle.SourceMind),
			Tool: "exec_command", TargetNode: "hand-1",
			Args: json.RawMessage(`{"command":"ls","sandbox_escalate":true,"justification":"   "}`),
		}
		prepared, _ := runtime.PrepareExternal(t.Context(), inv, execTool, digest)
		if prepared != nil || approver.calls.Load() != 0 {
			t.Fatalf("empty justification must be denied deterministically")
		}
	})
}

func TestSandboxedTTYNoiseReductionKeepsBlacklistEnforced(t *testing.T) {
	execTool, _ := coreexec.DefaultCatalog().Find("exec_command")
	digest := func(frozen coreexec.FrozenInvocation) (string, error) { return frozen.ArgsDigest, nil }

	t.Run("sandboxed hand allows safe tty command without human approval or reviewer", func(t *testing.T) {
		approver := &recordingApprover{}
		reviewer := &spyReviewer{}
		authorizer := NewMindAuthorizer("review", security.New(), approver)
		authorizer.SetReviewer(reviewer)
		runtime := coreexec.NewToolRuntime(authorizer, nil)

		inv := coreexec.Invocation{
			Meta: corelifecycle.NewMeta(corelifecycle.SourceMind),
			Tool: "exec_command", TargetNode: "hand-1",
			Args: json.RawMessage(`{"command":"ls","tty":true}`),
		}
		ctx := requestctx.WithTargetHandSandboxed(t.Context(), true)
		prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, digest)
		if prepared == nil || !prepared.Authorization().Allowed {
			t.Fatalf("safe tty command on sandboxed hand should be allowed, outcome=%+v", outcome)
		}
		if approver.calls.Load() != 0 || reviewer.calls.Load() != 0 {
			t.Fatalf("expected 0 approver/reviewer calls, got approver=%d reviewer=%d", approver.calls.Load(), reviewer.calls.Load())
		}
	})

	t.Run("sandboxed hand still enforces deterministic deny blacklist on tty", func(t *testing.T) {
		approver := &recordingApprover{}
		authorizer := NewMindAuthorizer("yolo", security.New(), approver)
		runtime := coreexec.NewToolRuntime(authorizer, nil)

		for _, cmd := range []string{"mount /dev/sda1 /mnt", "rm -rf /"} {
			args, _ := json.Marshal(map[string]any{"command": cmd, "tty": true})
			inv := coreexec.Invocation{
				Meta: corelifecycle.NewMeta(corelifecycle.SourceMind),
				Tool: "exec_command", TargetNode: "hand-1",
				Args: args,
			}
			ctx := requestctx.WithTargetHandSandboxed(t.Context(), true)
			prepared, _ := runtime.PrepareExternal(ctx, inv, execTool, digest)
			if prepared != nil {
				t.Fatalf("blacklisted command %q must remain denied even on sandboxed hand", cmd)
			}
		}
		if approver.calls.Load() != 0 {
			t.Fatalf("blacklisted command should not prompt user, calls=%d", approver.calls.Load())
		}
	})

	t.Run("unsandboxed hand still forces human approval for tty", func(t *testing.T) {
		approver := &recordingApprover{decision: protocol.FaceApprovalAllowOnce}
		reviewer := &spyReviewer{}
		authorizer := NewMindAuthorizer("review", security.New(), approver)
		authorizer.SetReviewer(reviewer)
		runtime := coreexec.NewToolRuntime(authorizer, nil)

		inv := coreexec.Invocation{
			Meta: corelifecycle.NewMeta(corelifecycle.SourceMind),
			Tool: "exec_command", TargetNode: "hand-1",
			Args: json.RawMessage(`{"command":"ls","tty":true}`),
		}
		ctx := requestctx.WithTargetHandSandboxed(t.Context(), false)
		prepared, outcome := runtime.PrepareExternal(ctx, inv, execTool, digest)
		if prepared == nil || !prepared.Authorization().Allowed {
			t.Fatalf("expected human-approved tty on unsandboxed hand to succeed, outcome=%+v", outcome)
		}
		if approver.calls.Load() != 1 || reviewer.calls.Load() != 0 {
			t.Fatalf("unsandboxed tty must force human approval: approver=%d reviewer=%d", approver.calls.Load(), reviewer.calls.Load())
		}
	})
}
