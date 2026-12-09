package agentcore

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

// TestChatSteerAfterToolBatch 验证工具批次、插话准入和持久写入的顺序。
func TestChatSteerAfterToolBatch(t *testing.T) {
	for _, deny := range []bool{false, true} {
		t.Run(fmt.Sprintf("deny=%t", deny), func(t *testing.T) {
			provider := llm.NewScriptedProvider(
				llm.ScriptedStep{Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "call", Name: "read_file", Args: "{}"}}}},
				llm.ScriptedStep{
					Response: llm.LLMResponse{Content: "steered answer"},
					Check: func(request *llm.LLMRequest) error {
						if got := request.Messages; len(got) != 4 ||
							got[1].Role != llm.RoleAssistant || len(got[1].ToolCalls) != 1 ||
							got[2].Role != llm.RoleTool || got[2].ToolID != "call" ||
							got[3].Role != llm.RoleUser || got[3].Content != "transformed steer" {
							return fmt.Errorf("unexpected steered request: %+v", got)
						}
						return nil
					},
				},
			)
			core, db := newLifecycleChatCore(t, provider)
			registry := corelifecycle.NewRegistry()
			phase := []corelifecycle.Phase{corelifecycle.PhaseMessageBeforeAccept}
			if err := registry.RegisterTransformer(corelifecycle.Registration{
				ID: "transform-steer", Kind: corelifecycle.KindTransformer, Phases: phase,
				Capabilities: []corelifecycle.Capability{corelifecycle.CapabilityTransform},
			}, lifecycleTransformer{transform: func(action corelifecycle.MutableAction) corelifecycle.MutableAction {
				if action.Fields["content"] == "raw steer" {
					action.Fields["content"] = "transformed steer"
				}
				return action
			}}); err != nil {
				t.Fatal(err)
			}
			guard := &steerTestGuard{deny: deny}
			if err := registry.RegisterGuard(corelifecycle.Registration{ID: guard.ID(), Kind: corelifecycle.KindGuard, Phases: phase}, guard); err != nil {
				t.Fatal(err)
			}
			if err := core.SetLifecycleRegistry(registry); err != nil {
				t.Fatal(err)
			}

			var queue []SteerMessage
			var applied []ChatSteerApplied
			transport := ChatTransport{
				ToolCalled: func(ChatToolCall) { queue = append(queue, SteerMessage{SteerID: "steer", Content: "raw steer"}) },
				DrainSteers: func() []SteerMessage {
					pending := queue
					queue = nil
					return pending
				},
				SteerApplied: func(event ChatSteerApplied) { applied = append(applied, event) },
			}
			reply, err := core.ChatWithTransport(requestctx.WithRequestID(context.Background(), "chat"), "initial", transport)
			messages, readErr := db.GetMessages(core.SessionID())
			if readErr != nil {
				t.Fatal(readErr)
			}
			var roles []string
			for _, message := range messages {
				roles = append(roles, string(message.Role))
			}
			if !guard.steerSeen {
				t.Fatal("steer did not reach the lifecycle Guard after transformation")
			}
			if deny {
				if err == nil || !strings.Contains(err.Error(), "message denied") || provider.Calls() != 1 || len(applied) != 0 ||
					!slices.Equal(roles, []string{"user", "assistant", "tool"}) {
					t.Fatalf("denied steer: reply=%q, err=%v, calls=%d, applied=%+v, roles=%v", reply, err, provider.Calls(), applied, roles)
				}
				return
			}
			if err != nil || reply != "steered answer" || !slices.Equal(roles, []string{"user", "assistant", "tool", "user", "assistant"}) {
				t.Fatalf("steered Chat: reply=%q, err=%v, roles=%v", reply, err, roles)
			}
			steer := messages[3]
			if len(applied) != 1 || applied[0].SteerID != "steer" || applied[0].MessageSeq != steer.Seq ||
				applied[0].Content != "transformed steer" || steer.Content != applied[0].Content || steer.RequestID != "chat" {
				t.Fatalf("steer persistence mismatch: %+v, callback=%+v", steer, applied)
			}
		})
	}
}

type steerTestGuard struct {
	deny      bool
	steerSeen bool
}

func (*steerTestGuard) ID() string { return "steer-guard" }

func (g *steerTestGuard) Evaluate(_ context.Context, action corelifecycle.FrozenAction) corelifecycle.Verdict {
	if action.ArgsDigest == corelifecycle.HashString("transformed steer") {
		g.steerSeen = true
		if g.deny {
			return corelifecycle.VerdictDeny
		}
	}
	return corelifecycle.VerdictAllow
}

// TestChatSteerContinuesFinalResponse 验证中间响应不提交 Chat 回执检查点。
func TestChatSteerContinuesFinalResponse(t *testing.T) {
	provider := llm.NewScriptedProvider(
		llm.ScriptedStep{Response: llm.LLMResponse{Content: "first reply", ReasoningContent: "first reasoning"}},
		llm.ScriptedStep{
			Response: llm.LLMResponse{Content: "final reply"},
			Check: func(req *llm.LLMRequest) error {
				if got := req.Messages; len(got) != 3 || got[1].Content != "first reply" ||
					got[2].Content != "continue with steer" {
					return fmt.Errorf("missing intermediate assistant or steer: %+v", got)
				}
				return nil
			},
		},
	)
	core, db := newLifecycleChatCore(t, provider)
	chatID, _, err := db.CreateFaceChatReceiptWithReportWatermark(store.FaceChatReceipt{
		PrincipalID: "principal", RequestID: "request", ConversationID: core.SessionID(), AcceptedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithRequestID(context.Background(), chatID)
	ctx = requestctx.WithPrincipalID(ctx, "principal")
	ctx = requestctx.WithFaceChatCheckpoint(ctx, "request")
	var queued []SteerMessage
	var responses []string
	reply, err := core.ChatWithTransport(ctx, "initial", ChatTransport{
		TextDelta: func(delta ChatTextDelta) error {
			if delta.ResponseIndex == 1 {
				queued = []SteerMessage{{SteerID: "steer", Content: "continue with steer"}}
			}
			return nil
		},
		DrainSteers: func() []SteerMessage {
			pending := queued
			queued = nil
			return pending
		},
		ResponseCompleted: func(response ChatResponse) error {
			receipt, err := db.GetFaceChatReceipt("principal", "request")
			if err != nil {
				return err
			}
			want := 0
			if response.ResponseIndex == 2 {
				want = 4
			}
			if receipt == nil || receipt.HistorySeq != want || response.HasToolCalls {
				return fmt.Errorf("response %d receipt = %+v, want history seq %d", response.ResponseIndex, receipt, want)
			}
			responses = append(responses, response.Content)
			return nil
		},
	})
	if err != nil || reply != "final reply" || !slices.Equal(responses, []string{"first reply", "final reply"}) {
		t.Fatalf("Chat = %q, %v, responses=%v", reply, err, responses)
	}
	messages, err := db.GetMessages(core.SessionID())
	if err != nil || len(messages) != 4 || messages[1].Content != "first reply" ||
		messages[1].ReasoningContent != "first reasoning" || messages[2].Content != "continue with steer" || messages[3].Content != "final reply" {
		t.Fatalf("persisted Chat = %+v, %v", messages, err)
	}
}
