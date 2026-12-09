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
				if strings.Contains(last.Content, doomLoopNotice) {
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

func TestChatDoomLoopNoticeAfterEveryFourIdenticalResults(t *testing.T) {
	tool := executor.Tool{
		Name: "always_fails_for_chat_loop",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			return &executor.ToolResult{Error: "same tool failure"}
		},
	}
	requests := 0
	provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		requests++
		ordinal := 0
		for _, msg := range req.Messages {
			if msg.Role != llm.RoleTool {
				continue
			}
			ordinal++
			want := "same tool failure"
			if ordinal%4 == 0 {
				want += doomLoopNotice
			}
			if msg.Content != want {
				t.Fatalf("request %d tool step %d: got %q, want %q", requests, ordinal, msg.Content, want)
			}
		}
		if ordinal == 8 {
			return &llm.LLMResponse{Content: "stopped retrying"}, nil
		}
		return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
			ID: fmt.Sprintf("failure-%d", requests), Name: tool.Name, Args: "{}",
		}}}, nil
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := core.Chat(t.Context(), "try the tool"); err != nil || reply != "stopped retrying" || requests != 9 {
		t.Fatalf("reply=%q, requests=%d, err=%v", reply, requests, err)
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
