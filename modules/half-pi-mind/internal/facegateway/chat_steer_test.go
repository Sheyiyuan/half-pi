package facegateway

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

// TestFaceChatSteerLive 验证工具和流式回复期间的协商、接纳、事件、落库及重放。
func TestFaceChatSteerLive(t *testing.T) {
	for _, mode := range []string{"tool", "stream"} {
		t.Run(mode, func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			steered := make(chan struct{})
			finish := make(chan struct{})
			var provider llm.Provider
			checkSteer := func(request *llm.LLMRequest) error {
				if got := latestUserMessage(request.Messages); got != "second instruction" {
					return fmt.Errorf("latest user input = %q", got)
				}
				close(steered)
				return nil
			}
			if mode == "tool" {
				const name = "facegateway_steer_wait"
				executor.Register(executor.Tool{
					Name: name,
					Execute: func(ctx context.Context, _ json.RawMessage) *executor.ToolResult {
						close(started)
						select {
						case <-ctx.Done():
							return &executor.ToolResult{Error: ctx.Err().Error()}
						case <-release:
							return &executor.ToolResult{Success: true, Output: "complete"}
						}
					},
				})
				provider = llm.NewScriptedProvider(
					llm.ScriptedStep{Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "first", Name: name, Args: "{}"}}}},
					llm.ScriptedStep{Response: llm.LLMResponse{Content: "steered reply"}, Check: checkSteer, Wait: finish},
				)
			} else {
				provider = &steerStreamProvider{started: started, release: release, check: checkSteer, finish: finish}
			}
			fixture := newGatewayFixtureWithProvider(t, 32, provider)
			t.Cleanup(func() {
				for _, ch := range []chan struct{}{release, finish} {
					select {
					case <-ch:
					default:
						close(ch)
					}
				}
			})
			const conversation = "steer-conversation"
			createConversation(t, fixture, conversation)
			identity := registerTestChatIdentity(t, fixture, "origin")
			observer := registerTestChatIdentity(t, fixture, "watcher")
			older := registerTestChatIdentity(t, fixture, "legacy")
			origin, watcher, legacy := newGatewayTestConnection(32, identity), newGatewayTestConnection(32, observer), newGatewayTestConnection(32, older)
			for _, state := range []*connection{origin, watcher} {
				negotiateModelFeatures(t, fixture, state, state.identity, protocol.FaceFeatureChatSteer)
			}
			negotiateModelFeatures(t, fixture, origin, identity, protocol.FaceFeatureChatCorrelation)
			for _, state := range []*connection{watcher, legacy} {
				fixture.gateway.mu.Lock()
				fixture.gateway.connections[state.peer] = state
				fixture.gateway.mu.Unlock()
				var filter []protocol.FaceEventType
				if state == watcher {
					filter = []protocol.FaceEventType{protocol.FaceEventChatSteered}
				} else {
					blocked := protocol.FaceSubscribe{RequestID: "legacy", EventTypes: []protocol.FaceEventType{protocol.FaceEventChatSteered}}
					fixture.gateway.handleCommand(state, state.identity, commandEnvelope(t, protocol.TypeFaceSubscribe, blocked))
					if failure := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); failure.Code != protocol.FaceErrorInvalidRequest {
						t.Fatalf("legacy subscription = %+v", failure)
					}
				}
				fixture.gateway.handleCommand(state, state.identity, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
					RequestID: "subscribe", ConversationIDs: []string{conversation}, EventTypes: filter,
				}))
				nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
			}

			chat := protocol.FaceChat{RequestID: "chat", ConversationID: conversation, Content: "initial"}
			fixture.gateway.handleCommand(origin, identity, commandEnvelope(t, protocol.TypeFaceChat, chat))
			accepted := nextPayload[protocol.FaceAccepted](t, origin, protocol.TypeFaceAccepted)
			chatID := accepted.ChatID
			if chatID == "" {
				chatID = accepted.RequestID
			}
			waitSteerTestSignal(t, started)
			steer := protocol.FaceChatSteer{RequestID: "first-steer", ConversationID: conversation,
				TargetRequestID: chatID, SteerID: "steer", Content: "second instruction"}
			submit := func(request protocol.FaceChatSteer) {
				t.Helper()
				fixture.gateway.handleCommand(origin, identity, commandEnvelope(t, protocol.TypeFaceChatSteer, request))
			}
			assertResult := func(applied bool) {
				t.Helper()
				result := modelCommandResult[protocol.FaceChatSteerResult](t, origin, protocol.FaceOperationChatSteer, "")
				if !result.Accepted || result.Applied != applied || result.TargetRequestID != chatID || result.SteerID != steer.SteerID {
					t.Fatalf("steer result = %+v", result)
				}
			}
			submit(steer)
			assertResult(false)
			steer.RequestID = "replay"
			submit(steer)
			assertResult(false)
			changed := steer
			changed.Content = "different input"
			submit(changed)
			if got := nextPayload[protocol.FaceError](t, origin, protocol.TypeFaceError); got.Code != protocol.FaceErrorRequestConflict {
				t.Fatalf("changed steer error = %+v", got)
			}
			close(release)
			event := nextPayload[protocol.FaceEvent](t, watcher, protocol.TypeFaceEvent)
			payload, err := protocol.StrictDecode[protocol.FaceChatSteered](event.Data)
			if err != nil || event.Type != protocol.FaceEventChatSteered || payload.RequestID != chatID || payload.Content != steer.Content {
				t.Fatalf("steered event = %+v, %+v, %v", event, payload, err)
			}
			rows, err := fixture.store.GetMessages(conversation)
			if err != nil || len(rows) != payload.MessageSeq || len(rows) < 3 ||
				rows[len(rows)-1].Content != steer.Content || rows[len(rows)-1].Seq != payload.MessageSeq {
				t.Fatalf("steered history = %+v, %v, event=%+v", rows, err, payload)
			}
			waitSteerTestSignal(t, steered)
			for len(legacy.queue) > 0 {
				if got := nextPayload[protocol.FaceEvent](t, legacy, protocol.TypeFaceEvent); got.Type == protocol.FaceEventChatSteered {
					t.Fatal("legacy subscriber received a steered event")
				}
			}
			submit(steer)
			assertResult(true)
			close(finish)
			if result := nextPayload[protocol.FaceResult](t, origin, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded || result.Content != "steered reply" {
				t.Fatalf("terminal Chat = %+v", result)
			}
			submit(steer)
			assertResult(true)
			steer.SteerID = "new"
			submit(steer)
			if got := nextPayload[protocol.FaceError](t, origin, protocol.TypeFaceError); got.Code != protocol.FaceErrorConflict {
				t.Fatalf("completed Chat steer = %+v", got)
			}
		})
	}
}

type steerStreamProvider struct {
	started chan struct{}
	release <-chan struct{}
	finish  <-chan struct{}
	check   func(*llm.LLMRequest) error
}

func (p *steerStreamProvider) Chat(ctx context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
	return p.ChatStream(ctx, req, func(string) error { return nil })
}

func (p *steerStreamProvider) ChatStream(ctx context.Context, req *llm.LLMRequest, emit llm.TextDeltaFunc) (*llm.LLMResponse, error) {
	content, wait := "first reply", p.release
	if latestUserMessage(req.Messages) == "initial" {
		if err := emit(content); err != nil {
			return nil, err
		}
		close(p.started)
	} else {
		if err := p.check(req); err != nil {
			return nil, err
		}
		content, wait = "steered reply", p.finish
		if err := emit(content); err != nil {
			return nil, err
		}
	}
	select {
	case <-wait:
		return &llm.LLMResponse{Content: content}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func waitSteerTestSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("Chat did not reach the expected steer boundary")
	}
}

// TestFaceChatSteerAccess 验证能力、权限及会话归属。
func TestFaceChatSteerAccess(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	createConversation(t, fixture, "conversation")
	group, err := fixture.store.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.CreateSessionNamed(group.ID, "other", "other"); err != nil {
		t.Fatal(err)
	}
	operator := registerTestChatIdentity(t, fixture, "steer-operator")
	if _, err := fixture.store.AddFaceToken("steer-reader", []protocol.FaceScope{protocol.FaceScopeSessionsRead}); err != nil {
		t.Fatal(err)
	}
	reader, err := fixture.store.FaceIdentityByLabel("steer-reader")
	if err != nil || reader == nil {
		t.Fatalf("read Face identity: %v", err)
	}
	for _, test := range []struct {
		name, conversation string
		feature, scope     bool
		want               protocol.FaceErrorCode
	}{
		{"unnegotiated", "conversation", false, true, protocol.FaceErrorInvalidRequest},
		{"missing scope", "conversation", true, false, protocol.FaceErrorForbidden},
		{"unknown", "unknown", true, true, protocol.FaceErrorConversationNotFound},
		{"wrong group", "other", true, true, protocol.FaceErrorConversationNotFound},
		{"idle", "conversation", true, true, protocol.FaceErrorConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := operator
			if !test.scope {
				identity = *reader
			}
			state := newGatewayTestConnection(16, identity)
			if test.feature {
				negotiateModelFeatures(t, fixture, state, identity, protocol.FaceFeatureChatSteer)
			}
			fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceChatSteer, protocol.FaceChatSteer{
				RequestID: "command", ConversationID: test.conversation, SteerID: "steer", Content: "continue",
			}))
			if got := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); got.Code != test.want {
				t.Fatalf("steer error = %+v, want %v", got, test.want)
			}
		})
	}
}

// TestChatSteerQueueBoundAndFinalSeal 验证有界队列及最终响应接纳边界。
func TestChatSteerQueueBoundAndFinalSeal(t *testing.T) {
	registry := newChatRegistry()
	request := protocol.FaceChat{RequestID: "active", ConversationID: "conversation", Content: "initial"}
	record := registry.beginChat(chatIdentity(), request, [32]byte{}, chatWaiter{}, nil, false).record
	enqueue := func(target, id string, want protocol.FaceErrorCode) {
		t.Helper()
		if _, got, _ := registry.enqueueSteer(request.ConversationID, target, id, "test", ""); got != want {
			t.Fatalf("enqueue %s = %q, want %q", id, got, want)
		}
	}
	enqueue("wrong", "wrong", protocol.FaceErrorConflict)
	for i := range maxPendingSteers {
		enqueue("", fmt.Sprint(i), "")
	}
	enqueue("", "overflow", protocol.FaceErrorBusy)
	drained := registry.drainSteers(record, true)
	if len(drained) != maxPendingSteers {
		t.Fatalf("drained %d steers", len(drained))
	}
	for i, steer := range drained {
		if steer.SteerID != fmt.Sprint(i) {
			t.Fatalf("unexpected queue order: %+v", drained)
		}
	}
	enqueue("active", "next", "")
	if got := registry.drainSteers(record, true); len(got) != 1 || got[0].SteerID != "next" {
		t.Fatalf("next drain = %+v", got)
	}
	registry.drainSteers(record, true)
	enqueue("active", "too late", protocol.FaceErrorConflict)
	enqueue("active", "next", "")
}
