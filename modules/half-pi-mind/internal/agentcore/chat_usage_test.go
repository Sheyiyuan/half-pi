package agentcore

import (
	"encoding/json"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestChatReportsUsageWithoutStore(t *testing.T) {
	first := llm.Usage{InputTokens: 10, CacheReadTokens: 5, OutputTokens: 1}
	second := llm.Usage{InputTokens: 6, CacheWriteTokens: 3, OutputTokens: 2}
	core, err := New(llm.NewScriptedProvider(
		llm.ScriptedStep{Response: llm.LLMResponse{Content: "first", Usage: first}},
		llm.ScriptedStep{Response: llm.LLMResponse{Content: "second", Usage: second}},
		llm.ScriptedStep{Response: llm.LLMResponse{Content: "no usage"}},
	), &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	core.SetCompactRuntime(compact.RuntimeConfig{MainContextWindow: 100000, MainMaxTokens: 128}, nil)
	var records []ChatUsage
	transport := ChatTransport{UsageRecorded: func(usage ChatUsage) { records = append(records, usage) }}
	for range 3 {
		if _, err := core.ChatWithTransport(t.Context(), "test", transport); err != nil {
			t.Fatal(err)
		}
	}
	if len(records) != 2 {
		t.Fatalf("usage records = %+v", records)
	}
	want := ChatUsage{Turn: second, Cumulative: llm.Usage{InputTokens: 16, CacheReadTokens: 5, CacheWriteTokens: 3, OutputTokens: 3},
		Turns: 2, ContextWindow: 100000}
	if records[0].Cumulative != first || records[0].Turns != 1 || records[1] != want {
		t.Fatalf("usage records = %+v, want %+v on second turn", records, want)
	}
}

func TestApplyPersistedModeSynchronizesToolAuthorizer(t *testing.T) {
	core, err := New(&stubLLM{}, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := core.Catalog().Freeze(executor.Invocation{
		Tool: "exec_command", Args: json.RawMessage(`{"command":"ls -la"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if authorization := core.authorizer.Authorize(t.Context(), frozen); !authorization.Allowed {
		t.Fatalf("normal mode authorization = %+v", authorization)
	}
	core.ApplyPersistedMode("strict")
	if core.SecurityMode() != "strict" || core.policy.Mode != security.ModeStrict {
		t.Fatal("persisted mode did not update core policy")
	}
	if authorization := core.authorizer.Authorize(t.Context(), frozen); authorization.Allowed {
		t.Fatalf("strict mode authorization = %+v", authorization)
	}
}
