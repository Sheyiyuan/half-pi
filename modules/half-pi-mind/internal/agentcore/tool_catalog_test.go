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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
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
			if len(request.Tools) != 1 || request.Tools[0].Name != name || request.Messages[0].Content != input {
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
