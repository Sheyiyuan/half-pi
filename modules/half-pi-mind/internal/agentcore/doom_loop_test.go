package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestDoomLoopCircuitBreakerUsesAssistantDeliveryControls(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deny    bool
		audit   bool
		wantErr string
	}{
		{name: "transform and allow"},
		{name: "guard denial", deny: true, wantErr: "assistant response denied"},
		{name: "mandatory audit failure", audit: true, wantErr: "assistant delivery audit failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const tool = "provider_supplied_name"
			const safeSummary = "Tool execution stopped."
			calls := 0
			provider := providerFuncForContext(func(context.Context, *llm.LLMRequest) (*llm.LLMResponse, error) {
				calls++
				return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: fmt.Sprint(calls), Name: tool, Args: "{}"}}}, nil
			})
			core, db := newLifecycleChatCore(t, provider)
			core.MaxToolSteps = 6
			registry := corelifecycle.NewRegistry()
			phase := []corelifecycle.Phase{corelifecycle.PhaseAssistantBeforeDeliver}
			transformed := false
			if err := registry.RegisterTransformer(corelifecycle.Registration{
				ID: "redact-loop-summary", Kind: corelifecycle.KindTransformer, Phases: phase,
				Capabilities: []corelifecycle.Capability{corelifecycle.CapabilityTransform},
			}, lifecycleTransformer{transform: func(action corelifecycle.MutableAction) corelifecycle.MutableAction {
				if content, _ := action.Fields["content"].(string); strings.Contains(content, "doom-loop circuit breaker") {
					transformed = strings.Contains(content, tool)
					action.Fields["content"] = safeSummary
				}
				return action
			}}); err != nil {
				t.Fatal(err)
			}
			digest := corelifecycle.HashString(safeSummary)
			guard := &doomLoopSummaryGuard{digest: digest, deny: tc.deny}
			if err := registry.RegisterGuard(corelifecycle.Registration{
				ID: guard.ID(), Kind: corelifecycle.KindGuard, Phases: phase,
			}, guard); err != nil {
				t.Fatal(err)
			}
			auditor := &doomLoopSummaryAuditor{digest: digest, fail: tc.audit}
			if err := registry.RegisterAuditor(corelifecycle.Registration{
				ID: auditor.ID(), Kind: corelifecycle.KindAuditor,
				Phases: []corelifecycle.Phase{corelifecycle.PhaseAssistantDelivered}, FailureMode: corelifecycle.FailureFailClosed,
			}, auditor); err != nil {
				t.Fatal(err)
			}
			core.SetLifecycleRegistry(registry)
			var deltas strings.Builder
			reply, err := core.ChatWithTransport(t.Context(), "try repeatedly", ChatTransport{
				TextDelta: func(delta ChatTextDelta) error {
					deltas.WriteString(delta.Delta)
					return nil
				},
			})
			if !transformed || !guard.seen || auditor.seen == tc.deny {
				t.Fatalf("summary transformation=%t guard=%t audit=%t", transformed, guard.seen, auditor.seen)
			}
			messages, readErr := db.GetMessages(core.SessionID())
			if readErr != nil {
				t.Fatal(readErr)
			}
			last := messages[len(messages)-1]
			if tc.wantErr == "" {
				if err != nil || reply != safeSummary || deltas.String() != safeSummary || last.Role != "assistant" || last.Content != safeSummary {
					t.Fatalf("reply=%q deltas=%q last=%+v err=%v", reply, deltas.String(), last, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) || reply != "" || deltas.Len() != 0 || last.Role != "tool" {
				t.Fatalf("undeliverable summary reply=%q deltas=%q last=%+v err=%v", reply, deltas.String(), last, err)
			}
		})
	}
}

type doomLoopSummaryGuard struct {
	digest string
	deny   bool
	seen   bool
}

func (*doomLoopSummaryGuard) ID() string { return "doom-loop-summary-guard" }

func (g *doomLoopSummaryGuard) Evaluate(_ context.Context, action corelifecycle.FrozenAction) corelifecycle.Verdict {
	if g.digest == action.ArgsDigest {
		g.seen = true
		if g.deny {
			return corelifecycle.VerdictDeny
		}
	}
	return corelifecycle.VerdictAllow
}

type doomLoopSummaryAuditor struct {
	digest string
	fail   bool
	seen   bool
}

func (*doomLoopSummaryAuditor) ID() string { return "doom-loop-summary-auditor" }

func (a *doomLoopSummaryAuditor) Commit(_ context.Context, mutation corelifecycle.AuditMutation) error {
	if a.digest == mutation.InputDigest {
		a.seen = true
		if a.fail {
			return errors.New("injected summary audit failure")
		}
	}
	return nil
}

func TestDoomLoopGuardGenericRepeatLevelsAndReset(t *testing.T) {
	guard := newDoomLoopGuard(DoomLoopConfig{
		WarningThreshold:        3,
		CriticalThreshold:       4,
		CircuitBreakerThreshold: 5,
	})
	sameRes := &executor.ToolResult{Success: true, Output: "unchanged"}

	// 第 1、2 次：正常放行，不警告。
	for i := 1; i <= 2; i++ {
		if d := guard.BeforeDispatch("read_file", json.RawMessage(`{"path":"a.go","offset":0}`)); d.Action != doomLoopActionAllow {
			t.Fatalf("step %d BeforeDispatch = %v, want allow", i, d.Action)
		}
		if d := guard.AfterDispatch("read_file", json.RawMessage(`{"offset":0,"path":"a.go"}`), sameRes); d.Action != doomLoopActionAllow {
			t.Fatalf("step %d AfterDispatch = %v, want allow", i, d.Action)
		}
	}

	// 第 3 次：放行并在 AfterDispatch 触发 warning。
	if d := guard.BeforeDispatch("read_file", json.RawMessage(`{"path":"a.go","offset":0}`)); d.Action != doomLoopActionAllow {
		t.Fatalf("step 3 BeforeDispatch = %v, want allow", d.Action)
	}
	d3 := guard.AfterDispatch("read_file", json.RawMessage(`{"path":"a.go","offset":0}`), sameRes)
	if d3.Action != doomLoopActionWarning || d3.Detector != doomLoopDetectorGenericRepeat || d3.Count != 3 {
		t.Fatalf("step 3 AfterDispatch = %+v, want warning/generic_repeat/3", d3)
	}

	// 第 4 次：BeforeDispatch 直接拦截（critical）。
	d4 := guard.BeforeDispatch("read_file", json.RawMessage(`{"offset":0,"path":"a.go"}`))
	if d4.Action != doomLoopActionCritical || d4.Detector != doomLoopDetectorGenericRepeat || d4.Count != 4 {
		t.Fatalf("step 4 BeforeDispatch = %+v, want critical/generic_repeat/4", d4)
	}

	// 第 5 次：BeforeDispatch 触发 circuitBreaker。
	d5 := guard.BeforeDispatch("read_file", json.RawMessage(`{"path":"a.go","offset":0}`))
	if d5.Action != doomLoopActionCircuitBreaker || d5.Detector != doomLoopDetectorGenericRepeat || d5.Count != 5 {
		t.Fatalf("step 5 BeforeDispatch = %+v, want circuitBreaker/generic_repeat/5", d5)
	}

	// 换用不同参数或不同工具代表真实进展，应重置停滞计数。
	if d := guard.BeforeDispatch("read_file", json.RawMessage(`{"path":"b.go","offset":0}`)); d.Action != doomLoopActionAllow {
		t.Fatalf("different args BeforeDispatch = %v, want allow", d.Action)
	}
	if d := guard.AfterDispatch("read_file", json.RawMessage(`{"path":"b.go","offset":0}`), &executor.ToolResult{Success: true, Output: "new content"}); d.Action != doomLoopActionAllow {
		t.Fatalf("different args AfterDispatch = %v, want allow", d.Action)
	}
}

func TestDoomLoopGuardProgressResetsStallCounter(t *testing.T) {
	guard := newDoomLoopGuard(DoomLoopConfig{
		WarningThreshold:        3,
		CriticalThreshold:       4,
		CircuitBreakerThreshold: 5,
	})
	args := json.RawMessage(`{"cmd":"status"}`)
	// 两次相同输出，紧接着第 3 次产生新输出（真实进展），不应触发 warning。
	for i := 0; i < 2; i++ {
		if d := guard.BeforeDispatch("poll_status", args); d.Action != doomLoopActionAllow {
			t.Fatalf("call %d blocked unexpectedly", i+1)
		}
		if d := guard.AfterDispatch("poll_status", args, &executor.ToolResult{Success: true, Output: "state=running"}); d.Action != doomLoopActionAllow {
			t.Fatalf("call %d warned unexpectedly", i+1)
		}
	}
	if d := guard.BeforeDispatch("poll_status", args); d.Action != doomLoopActionAllow {
		t.Fatalf("call 3 blocked unexpectedly")
	}
	if d := guard.AfterDispatch("poll_status", args, &executor.ToolResult{Success: true, Output: "state=done"}); d.Action != doomLoopActionAllow {
		t.Fatalf("call 3 with real progress should not warn, got %+v", d)
	}
	// 之后再调用一次同参（仅 1 次新结果在窗口末尾），也不应触发 critical。
	if d := guard.BeforeDispatch("poll_status", args); d.Action != doomLoopActionAllow {
		t.Fatalf("call 4 after progress should allow, got %+v", d)
	}
}

func TestDoomLoopGuardUsesStableProgressAcrossDisplayChanges(t *testing.T) {
	guard := newDoomLoopGuard(DoomLoopConfig{})
	const tool = "write_stdin"
	args := json.RawMessage(`{"session_id":"terminal","chars":""}`)
	result := func(i int, state string) *executor.ToolResult {
		return &executor.ToolResult{Success: true, Output: fmt.Sprintf("run=%d elapsed=%d", i, 500*i), ProgressDigest: state}
	}
	for i, state := range []string{"running", "running", "new output", "new output", "new output"} {
		if got := guard.BeforeDispatch(tool, args); got.Action != doomLoopActionAllow {
			t.Fatalf("poll %d unexpectedly blocked: %+v", i, got)
		}
		got := guard.AfterDispatch(tool, args, result(i, state))
		if (got.Action == doomLoopActionWarning) != (i == 4) {
			t.Fatalf("poll %d decision = %+v", i, got)
		}
	}
	if got := guard.BeforeDispatch(tool, args); got.Action != doomLoopActionCritical {
		t.Fatalf("repeated empty poll decision = %+v", got)
	}
}

func TestChatDoomLoopPingPongEscalation(t *testing.T) {
	runsA, runsB := 0, 0
	toolA := executor.Tool{
		Name: "tool_a",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			runsA++
			return &executor.ToolResult{Success: true, Output: "state A"}
		},
	}
	toolB := executor.Tool{
		Name: "tool_b",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			runsB++
			return &executor.ToolResult{Success: true, Output: "state B"}
		},
	}

	requests := 0
	var sawWarning, sawCritical bool
	provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		requests++
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			if strings.Contains(last.Content, "[doom_loop_guard: warning (ping_pong") {
				sawWarning = true
			}
			if strings.Contains(last.Content, "[doom_loop_guard: critical (ping_pong") {
				sawCritical = true
			}
		}
		name := "tool_a"
		if requests%2 == 0 {
			name = "tool_b"
		}
		return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
			ID: fmt.Sprintf("pp-%d", requests), Name: name, Args: `{"k":"v"}`,
		}}}, nil
	})

	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{toolA, toolB}})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := core.Chat(t.Context(), "alternate tools")
	if err != nil {
		t.Fatalf("expected clean circuit breaker summary, got err=%v", err)
	}
	if !strings.Contains(reply, "doom-loop circuit breaker") || !strings.Contains(reply, "ping_pong") {
		t.Fatalf("unexpected ping-pong circuit breaker reply: %q", reply)
	}
	if !sawWarning || !sawCritical {
		t.Fatalf("expected ping-pong warning and critical before circuit breaker: warning=%t critical=%t", sawWarning, sawCritical)
	}
	// A(1), B(2), A(3), B(4)->warning, A(5)->critical(blocked), B(6)->circuitBreaker
	if runsA != 2 || runsB != 2 || requests != 6 {
		t.Fatalf("got runsA=%d runsB=%d requests=%d, want 2/2/6", runsA, runsB, requests)
	}
}
