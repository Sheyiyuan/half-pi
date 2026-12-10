package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestHandDelegateNameRequiresOnlyRemoteApproval(t *testing.T) {
	catalog := coreexec.NewCatalog()
	catalog.MustRegister(coreexec.Tool{Name: delegation.ToolName, Check: func(json.RawMessage) (coreexec.Decision, string) {
		t.Error("a Hand delegate used the local delegate policy")
		return coreexec.DecisionAllow, ""
	}})
	approver := &countingApprover{decision: protocol.FaceApprovalAllowOnce}
	authorizer := NewMindAuthorizer("normal", nil, approver)
	authorizer.SetCatalog(catalog)
	runtime := coreexec.NewToolRuntimeWithCatalog(authorizer, nil, catalog)
	inv := coreexec.Invocation{
		Meta: corelifecycle.NewMeta(corelifecycle.SourceMind), Tool: delegation.ToolName,
		TargetNode: "hand", Args: json.RawMessage(`{"kind":"status"}`),
	}
	remote := coreexec.Tool{Name: delegation.ToolName}
	digest := func(frozen coreexec.FrozenInvocation) (string, error) { return frozen.ArgsDigest, nil }
	if prepared, outcome := runtime.PrepareExternal(t.Context(), inv, remote, digest); prepared != nil || outcome.DeliveryOutcome != corelifecycle.OutcomeDenied || approver.calls.Load() != 0 {
		t.Fatalf("Hand delegate without approval intent was accepted: %+v", outcome)
	}
	inv.ForceUserApproval = true
	prepared, outcome := runtime.PrepareExternal(t.Context(), inv, remote, digest)
	if prepared == nil || !prepared.Authorization().Allowed || approver.calls.Load() != 1 {
		t.Fatalf("Hand delegate with explicit approval was rejected: %+v", outcome)
	}
}

func TestDefaultConfirmWorkspaceEditsInReviewMode(t *testing.T) {
	cases := []struct {
		name           string
		tool           string
		args           string
		visibleChecks  []string
		redactedSecret string
	}{
		{
			name:           "write_file",
			tool:           "write_file",
			args:           `{"path":"internal/app.go","content":"secret-write-body","append":true}`,
			visibleChecks:  []string{`"path":"internal/app.go"`, `"append":true`, `"content":"[redacted]"`},
			redactedSecret: "secret-write-body",
		},
		{
			name:           "edit_file",
			tool:           "edit_file",
			args:           `{"path":"internal/app.go","old_string":"secret-old","new_string":"secret-new","replace_all":true}`,
			visibleChecks:  []string{`"path":"internal/app.go"`, `"replace_all":true`, `"old_string":"[redacted]"`, `"new_string":"[redacted]"`},
			redactedSecret: "secret-old",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/reviewer_allow", func(t *testing.T) {
			var seenReq ReviewRequest
			provider := llm.NewScriptedProvider(llm.ScriptedStep{
				Response: llm.LLMResponse{Content: allowReviewJSON},
				Check: func(req *llm.LLMRequest) error {
					if err := checkIsolatedReviewRequest(defaultReviewMaxTokens)(req); err != nil {
						return err
					}
					if !strings.Contains(req.System, "write_file") || !strings.Contains(req.System, "edit_file") {
						t.Errorf("review system prompt missing write_file/edit_file criteria: %s", req.System)
					}
					body := strings.TrimPrefix(req.Messages[0].Content, "ACTION_CERTIFICATE\n")
					if err := json.Unmarshal([]byte(body), &seenReq); err != nil {
						return err
					}
					return nil
				},
			})
			reviewer, err := NewAIReviewer(provider, ReviewerConfig{PolicyVersion: "v1"})
			if err != nil {
				t.Fatal(err)
			}
			approver := &countingApprover{decision: protocol.FaceApprovalDenyOnce}
			authorizer := NewMindAuthorizer("review", security.New(), approver)
			authorizer.SetReviewer(reviewer)
			var phases []corelifecycle.Phase
			var mu sync.Mutex
			authorizer.SetReviewObserver(func(_ context.Context, phase corelifecycle.Phase, _ coreexec.FrozenInvocation, _ ReviewVerdict, _ error) error {
				mu.Lock()
				phases = append(phases, phase)
				mu.Unlock()
				return nil
			})

			result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
			if !result.Allowed || result.ReasonCode != "safe_operation" || approver.calls.Load() != 0 {
				t.Fatalf("review allow result = %+v, approver calls = %d", result, approver.calls.Load())
			}
			projected := string(seenReq.Args)
			for _, want := range tc.visibleChecks {
				if !strings.Contains(projected, want) {
					t.Fatalf("projected args %s missing %s", projected, want)
				}
			}
			if strings.Contains(projected, tc.redactedSecret) {
				t.Fatalf("projected args leaked redacted secret: %s", projected)
			}
			if len(phases) != 3 ||
				phases[0] != corelifecycle.PhaseSecurityReviewRequested ||
				phases[1] != corelifecycle.PhaseSecurityReviewResolved ||
				phases[2] != corelifecycle.PhaseSecurityDecision {
				t.Fatalf("review phases = %v, want requested/resolved/decision", phases)
			}
		})

		t.Run(tc.name+"/reviewer_require_user", func(t *testing.T) {
			reviewer := &countingReviewer{verdict: ReviewVerdict{
				SchemaVersion: 1, Decision: ReviewRequireUser, ReasonCode: "sensitive_argument",
				Summary: "writes sensitive file", PolicyVersion: "v1",
			}}
			approver := &countingApprover{decision: protocol.FaceApprovalAllowOnce}
			authorizer := NewMindAuthorizer("review", security.New(), approver)
			authorizer.SetReviewer(reviewer)

			result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
			if !result.Allowed || result.ReasonCode != "user_allow_once" || reviewer.calls.Load() != 1 || approver.calls.Load() != 1 {
				t.Fatalf("review escalate result = %+v, reviewer=%d approver=%d", result, reviewer.calls.Load(), approver.calls.Load())
			}
		})

		t.Run(tc.name+"/reviewer_failure_escalates", func(t *testing.T) {
			reviewer := &countingReviewer{err: errors.New("reviewer timeout")}
			approver := &countingApprover{decision: protocol.FaceApprovalDenyOnce}
			authorizer := NewMindAuthorizer("review", security.New(), approver)
			authorizer.SetReviewer(reviewer)
			var phases []corelifecycle.Phase
			authorizer.SetReviewObserver(func(_ context.Context, phase corelifecycle.Phase, _ coreexec.FrozenInvocation, _ ReviewVerdict, _ error) error {
				phases = append(phases, phase)
				return nil
			})

			result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
			if result.Allowed || result.ReasonCode != "user_denied" || reviewer.calls.Load() != 1 || approver.calls.Load() != 1 {
				t.Fatalf("review failure escalate result = %+v, reviewer=%d approver=%d", result, reviewer.calls.Load(), approver.calls.Load())
			}
			if len(phases) != 3 ||
				phases[0] != corelifecycle.PhaseSecurityReviewRequested ||
				phases[1] != corelifecycle.PhaseSecurityReviewFailed ||
				phases[2] != corelifecycle.PhaseSecurityDecision {
				t.Fatalf("review failure phases = %v, want requested/failed/decision", phases)
			}
		})

		t.Run(tc.name+"/explicit_confirm_skips_reviewer", func(t *testing.T) {
			reviewer := &countingReviewer{verdict: ReviewVerdict{
				SchemaVersion: 1, Decision: ReviewAllow, ReasonCode: "safe_operation", PolicyVersion: "v1",
			}}
			approver := &countingApprover{decision: protocol.FaceApprovalAllowOnce}
			authorizer := NewMindAuthorizer("review", security.New(), approver)
			authorizer.SetReviewer(reviewer)

			result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, true))
			if !result.Allowed || result.ReasonCode != "user_allow_once" || reviewer.calls.Load() != 0 || approver.calls.Load() != 1 {
				t.Fatalf("explicit confirm result = %+v, reviewer=%d approver=%d", result, reviewer.calls.Load(), approver.calls.Load())
			}
		})
	}
}

func TestPublishFileReviewRequiresUserForSensitiveSources(t *testing.T) {
	reviewer := &countingReviewer{verdict: ReviewVerdict{
		SchemaVersion: 1, Decision: ReviewAllow, ReasonCode: "safe_operation", PolicyVersion: "v1",
	}}
	approver := &countingApprover{decision: protocol.FaceApprovalDenyOnce}
	authorizer := NewMindAuthorizer("review", security.New(), approver)
	authorizer.SetReviewer(reviewer)
	for _, path := range []string{"report.pdf", "chart.png", "output.csv"} {
		args, _ := json.Marshal(map[string]string{"path": path})
		result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "publish_file", string(args), false))
		if !result.Allowed || result.ReasonCode != "safe_operation" {
			t.Fatalf("ordinary artifact %q: %+v", path, result)
		}
	}
	for _, path := range []string{".env", ".env.local", "dev.pem", "id_rsa", "credentials", "/etc/shadow"} {
		args, _ := json.Marshal(map[string]string{"path": path, "display_name": "report.pdf"})
		result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "publish_file", string(args), false))
		if result.Allowed {
			t.Fatalf("sensitive artifact %q: %+v", path, result)
		}
	}
	if reviewer.calls.Load() != 3 || approver.calls.Load() != 6 {
		t.Fatalf("reviewer calls=%d, user approvals=%d", reviewer.calls.Load(), approver.calls.Load())
	}
}

func TestDefaultConfirmWorkspaceEditsInYoloMode(t *testing.T) {
	approver := &countingApprover{decision: protocol.FaceApprovalAllowOnce}
	authorizer := NewMindAuthorizer("yolo", security.New(), approver)

	for _, tc := range []struct {
		tool string
		args string
	}{
		{"write_file", `{"path":"internal/app.go","content":"ok"}`},
		{"edit_file", `{"path":"internal/app.go","old_string":"a","new_string":"b"}`},
	} {
		result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
		if !result.Allowed || result.Decision != "allow" || approver.calls.Load() != 0 {
			t.Fatalf("yolo %s result = %+v, approver calls = %d", tc.tool, result, approver.calls.Load())
		}
	}

	// Explicit confirm: true (ForceUserApproval) still requires user approval in yolo mode.
	explicit := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "write_file", `{"path":"internal/app.go","content":"ok"}`, true))
	if !explicit.Allowed || explicit.ReasonCode != "user_allow_once" || approver.calls.Load() != 1 {
		t.Fatalf("yolo explicit confirm result = %+v, approver calls = %d", explicit, approver.calls.Load())
	}

	// Interactive TTY command still requires user approval in yolo mode.
	ttyResult := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "exec_command", `{"command":"echo hi","tty":true}`, false))
	if !ttyResult.Allowed || ttyResult.ReasonCode != "user_allow_once" || approver.calls.Load() != 2 {
		t.Fatalf("yolo tty result = %+v, approver calls = %d", ttyResult, approver.calls.Load())
	}

	// Hard blacklist still denies in yolo mode.
	denyResult := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "exec_command", `{"command":"rm -rf /"}`, false))
	if denyResult.Allowed || denyResult.ReasonCode != "deterministic_deny" || approver.calls.Load() != 2 {
		t.Fatalf("yolo hard deny result = %+v, approver calls = %d", denyResult, approver.calls.Load())
	}
}

func TestDefaultConfirmWorkspaceEditsInNormalModeAndSessionAllow(t *testing.T) {
	for _, tc := range []struct {
		tool string
		args string
	}{
		{"write_file", `{"path":"internal/app.go","content":"ok"}`},
		{"edit_file", `{"path":"internal/app.go","old_string":"a","new_string":"b"}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			approver := &countingApprover{decision: protocol.FaceApprovalAllowSession}
			authorizer := NewMindAuthorizer("normal", security.New(), approver)

			// First call prompts user and records allow_session.
			first := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
			if !first.Allowed || first.ReasonCode != "user_allow_session" || approver.calls.Load() != 1 {
				t.Fatalf("first normal %s = %+v, approver=%d", tc.tool, first, approver.calls.Load())
			}

			// Second call reuses allow_session without prompting.
			second := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
			if !second.Allowed || second.ReasonCode != "session_allow" || approver.calls.Load() != 1 {
				t.Fatalf("second normal %s = %+v, approver=%d", tc.tool, second, approver.calls.Load())
			}

			// Explicit ForceUserApproval bypasses allow_session and still prompts.
			forced := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, true))
			if !forced.Allowed || forced.ReasonCode != "user_allow_session" || approver.calls.Load() != 2 {
				t.Fatalf("forced normal %s = %+v, approver=%d", tc.tool, forced, approver.calls.Load())
			}
		})
	}

	t.Run("tty_never_auto_allowed", func(t *testing.T) {
		approver := &countingApprover{decision: protocol.FaceApprovalAllowSession}
		authorizer := NewMindAuthorizer("normal", security.New(), approver)

		first := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "exec_command", `{"command":"echo hi","tty":true}`, false))
		second := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, "exec_command", `{"command":"echo hi","tty":true}`, false))
		if !first.Allowed || !second.Allowed || approver.calls.Load() != 2 {
			t.Fatalf("tty calls first=%+v second=%+v approver=%d", first, second, approver.calls.Load())
		}
	})
}

func TestDefaultConfirmWorkspaceEditsDeniedInStrictMode(t *testing.T) {
	approver := &countingApprover{decision: protocol.FaceApprovalAllowOnce}
	authorizer := NewMindAuthorizer("strict", security.New(), approver)

	for _, tc := range []struct {
		tool string
		args string
	}{
		{"write_file", `{"path":"internal/app.go","content":"ok"}`},
		{"edit_file", `{"path":"internal/app.go","old_string":"a","new_string":"b"}`},
	} {
		result := authorizer.Authorize(t.Context(), freezeDefaultCatalogTool(t, tc.tool, tc.args, false))
		if result.Allowed || result.ReasonCode != "strict_deny" || approver.calls.Load() != 0 {
			t.Fatalf("strict %s result = %+v, approver calls = %d", tc.tool, result, approver.calls.Load())
		}
	}
}

func freezeDefaultCatalogTool(t *testing.T, toolName, rawArgs string, forceUser bool) coreexec.FrozenInvocation {
	t.Helper()
	meta := corelifecycle.NewMeta(corelifecycle.SourceMind).
		WithConversation("conversation-authorizer").WithGroup("group-authorizer").WithRequest("request-authorizer")
	frozen, err := coreexec.DefaultCatalog().Freeze(coreexec.Invocation{
		Meta: meta, Tool: toolName, Args: json.RawMessage(rawArgs), ForceUserApproval: forceUser,
	})
	if err != nil {
		t.Fatalf("freeze %s: %v", toolName, err)
	}
	return frozen
}
