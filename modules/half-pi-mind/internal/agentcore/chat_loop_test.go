package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestChatToolStepLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		cap  int
	}{
		{name: "unlimited"},
		{name: "explicit cap", cap: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const steps = 13
			runs := 0
			tool := executor.Tool{
				Name: "count_chat_steps",
				Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
					runs++
					return &executor.ToolResult{Success: true, Output: fmt.Sprintf("step %d", runs)}
				},
			}
			requests := 0
			provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
				requests++
				last := req.Messages[len(req.Messages)-1]
				if strings.Contains(last.Content, "doom_loop_guard") {
					t.Fatalf("changing tool results triggered a loop notice: %q", last.Content)
				}
				if requests > steps {
					return &llm.LLMResponse{Content: "done"}, nil
				}
				return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
					ID: fmt.Sprintf("call-%d", requests), Name: tool.Name, Args: "{}",
				}}}, nil
			})
			core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
			if err != nil {
				t.Fatal(err)
			}
			core.MaxToolSteps = tc.cap
			reply, err := core.Chat(t.Context(), "count steps")
			if tc.cap == 0 {
				if err != nil || reply != "done" || runs != steps || requests != steps+1 {
					t.Fatalf("unlimited reply=%q, tool runs=%d, requests=%d, err=%v", reply, runs, requests, err)
				}
			} else if err == nil || err.Error() != "tool call loop exceeded max steps" || runs != tc.cap || requests != tc.cap {
				t.Fatalf("capped reply=%q, tool runs=%d, requests=%d, err=%v", reply, runs, requests, err)
			}
		})
	}
}

func TestChatDoomLoopEscalationGenericRepeat(t *testing.T) {
	runs := 0
	tool := executor.Tool{
		Name: "always_fails_for_chat_loop",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			runs++
			return &executor.ToolResult{Error: "same tool failure"}
		},
	}
	requests := 0
	var sawWarning, sawCritical bool
	provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		requests++
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			if strings.Contains(last.Content, "[doom_loop_guard: warning") {
				sawWarning = true
			}
			if strings.Contains(last.Content, "[doom_loop_guard: critical") {
				sawCritical = true
			}
		}
		// 故意使用不同键序验证规范 JSON 摘要归一。
		args := `{"a":1,"b":2}`
		if requests%2 == 0 {
			args = `{ "b" : 2 , "a" : 1 }`
		}
		return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
			ID: fmt.Sprintf("failure-%d", requests), Name: tool.Name, Args: args,
		}}}, nil
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := core.Chat(t.Context(), "try the tool")
	if err != nil {
		t.Fatalf("expected clean circuit breaker summary, got err=%v", err)
	}
	if !strings.Contains(reply, "doom-loop circuit breaker") || !strings.Contains(reply, "generic_repeat") {
		t.Fatalf("unexpected circuit breaker reply: %q", reply)
	}
	if !sawWarning || !sawCritical {
		t.Fatalf("expected warning and critical stages before circuit breaker: warning=%t critical=%t", sawWarning, sawCritical)
	}
	// 默认 warning=3, critical=4(拦截不执行), circuitBreaker=5(熔断): 工具只应实际执行 3 次，请求 5 次。
	if runs != 3 || requests != 5 {
		t.Fatalf("got runs=%d requests=%d, want runs=3 requests=5", runs, requests)
	}
	// 确认历史末尾没有悬空的 tool_calls。
	last := core.history[len(core.history)-1]
	if last.Role != llm.RoleAssistant || len(last.ToolCalls) != 0 || last.Content != reply {
		t.Fatalf("unexpected final history entry: %+v", last)
	}
}

func TestChatToolLoopStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tool := executor.Tool{
		Name: "cancel_chat_step",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			cancel()
			return &executor.ToolResult{Success: true}
		},
	}
	requests := 0
	provider := providerFuncForContext(func(context.Context, *llm.LLMRequest) (*llm.LLMResponse, error) {
		requests++
		return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "cancel", Name: tool.Name, Args: "{}"}}}, nil
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat(ctx, "cancel after executing the tool"); !errors.Is(err, context.Canceled) || requests != 1 {
		t.Fatalf("requests=%d, err=%v", requests, err)
	}
}
