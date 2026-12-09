package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	mindlifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestChatScopedToolAndLongPurpose(t *testing.T) {
	const name = "scoped_read_test"
	executed := 0
	catalog := executor.NewCatalog()
	catalog.MustRegister(executor.Tool{
		Name: name,
		Execute: func(ctx context.Context, _ json.RawMessage) *executor.ToolResult {
			executed++
			if purpose, incomplete := executor.InvocationPurposeFromContext(ctx); !incomplete || !strings.Contains(purpose, "<redacted>") {
				return &executor.ToolResult{Error: "frozen purpose unavailable to nested execution"}
			}
			return &executor.ToolResult{Success: true, Output: "read result"}
		},
	})
	const exampleKey = "test-value-for-redaction"
	input := "api_key=" + exampleKey + "\n" + strings.Repeat("请求读取文档和对账状态。 ", 100)
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Check: func(request *llm.LLMRequest) error {
			if len(request.Tools) != 1 || request.Tools[0].Name != name || request.Messages[0].Content != input+"\n\n"+runtimeContextBlock(RuntimeContextSnapshot{SecurityMode: "normal", HandStatus: "none"}, nil) {
				return fmt.Errorf("scope or user message was changed: tools=%+v", request.Tools)
			}
			return nil
		},
		Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "read-1", Name: name, Args: `{"confirm":true}`}}},
	}, llm.ScriptedStep{
		Check: func(request *llm.LLMRequest) error {
			if last := request.Messages[len(request.Messages)-1]; last.ToolID != "read-1" || last.Content != "read result" {
				return fmt.Errorf("unexpected tool result: %+v", last)
			}
			return nil
		},
		Response: llm.LLMResponse{Content: "done"},
	})
	core, err := NewWithCatalog(provider, nil, catalog)
	if err != nil {
		t.Fatal(err)
	}
	defer core.CloseLifecycle(context.Background())
	approver := &recordingToolApprover{}
	core.SetApprover(approver)
	guard := &recordingPurposeGuard{}
	if err := core.lifecycle.RegisterGuard(corelifecycle.Registration{
		ID: guard.ID(), Kind: corelifecycle.KindGuard,
		Phases: []corelifecycle.Phase{corelifecycle.PhaseToolBeforeExecute}, FailureMode: corelifecycle.FailureFailClosed,
	}, guard); err != nil {
		t.Fatal(err)
	}
	if reply, err := core.Chat(context.Background(), input); err != nil || reply != "done" || executed != 1 || approver.calls != 1 {
		t.Fatalf("reply=%q, execution=%d, approval=%d, err=%v", reply, executed, approver.calls, err)
	}
	if len(guard.purpose) > executor.MaxInvocationPurposeBytes || !utf8.ValidString(guard.purpose) ||
		strings.Contains(guard.purpose, exampleKey) || !strings.Contains(guard.purpose, "<redacted>") {
		t.Fatal("tool purpose was not safely bounded and redacted")
	}
}

func TestRemotePreparationPreservesFrozenPurposeForReview(t *testing.T) {
	const fallback = "remote execution via Hand"
	for _, tc := range []struct {
		name, input, wantPurpose string
		incomplete, direct       bool
	}{
		{name: "outer purpose", input: "检查文档状态", wantPurpose: "检查文档状态"},
		{name: "redacted purpose", input: "api_key=synthetic-test-value", wantPurpose: "api_key=<redacted>", incomplete: true},
		{name: "direct preparation", wantPurpose: fallback, direct: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definition := executor.Tool{
				Name: "metadata_review_stub",
				PolicyCheck: func(json.RawMessage, *security.Policy) (executor.Decision, string) {
					return executor.DecisionConfirm, "stub metadata requires review"
				},
			}
			var core *Core
			var prepared *executor.PreparedExternal
			var terminal executor.Result
			prepare := func(ctx context.Context) {
				prepared, terminal = core.PrepareRemoteTool(ctx, executor.Invocation{
					Tool: definition.Name, TargetNode: "test-hand", Purpose: fallback,
				}, definition, func(frozen executor.FrozenInvocation) (string, error) {
					return frozen.ArgsDigest, nil
				})
			}
			catalog := executor.NewCatalog()
			catalog.MustRegister(definition)
			catalog.MustRegister(executor.Tool{Name: "remote_wrapper_stub", Execute: func(ctx context.Context, _ json.RawMessage) *executor.ToolResult {
				prepare(ctx)
				return &executor.ToolResult{Success: true}
			}})
			var err error
			core, err = NewWithCatalog(nil, nil, catalog)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = core.CloseLifecycle(context.Background()) })
			if err := core.SetMode("review"); err != nil {
				t.Fatal(err)
			}
			provider := llm.NewScriptedProvider(llm.ScriptedStep{Response: llm.LLMResponse{Content: `{
				"schema_version":1,"decision":"require_user","reason_code":"ambiguous_intent","summary":"confirm metadata","policy_version":"v1"}`}})
			reviewer, err := mindlifecycle.NewAIReviewer(provider, mindlifecycle.ReviewerConfig{})
			if err != nil {
				t.Fatal(err)
			}
			core.SetReviewer(reviewer)
			approver := &recordingToolApprover{}
			core.SetApprover(approver)

			if tc.direct {
				prepare(t.Context())
			} else if result := core.executeTool(t.Context(), "remote_wrapper_stub", nil, false, tc.input); !result.Success {
				t.Fatalf("outer invocation failed: %+v", result)
			}
			if prepared == nil {
				t.Fatalf("remote preparation failed: %+v", terminal)
			}
			frozen := prepared.Frozen()
			if frozen.Purpose != tc.wantPurpose || frozen.PurposeIncomplete != tc.incomplete {
				t.Fatalf("unexpected frozen purpose %q, incomplete=%t", frozen.Purpose, frozen.PurposeIncomplete)
			}
			wantReviewerCalls := 1
			if tc.incomplete {
				wantReviewerCalls = 0
			}
			if provider.Calls() != wantReviewerCalls || approver.calls != 1 {
				t.Fatalf("reviewer calls=%d, user approvals=%d", provider.Calls(), approver.calls)
			}
		})
	}
}

type recordingToolApprover struct{ calls int }

func (a *recordingToolApprover) Confirm(context.Context, approval.Request) approval.Resolution {
	a.calls++
	return approval.Resolution{Decision: protocol.FaceApprovalAllowOnce}
}

type recordingPurposeGuard struct{ purpose string }

func (*recordingPurposeGuard) ID() string { return "test-purpose-guard" }

func (g *recordingPurposeGuard) Evaluate(_ context.Context, action corelifecycle.FrozenAction) corelifecycle.Verdict {
	g.purpose = action.Purpose
	return corelifecycle.VerdictAbstain
}
