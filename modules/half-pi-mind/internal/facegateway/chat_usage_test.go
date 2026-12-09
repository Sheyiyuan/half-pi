package facegateway

import (
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestChatUsageFeatureGatesLiveEventAndRestoresSnapshot(t *testing.T) {
	provider := llm.NewScriptedProvider(llm.ScriptedStep{Response: llm.LLMResponse{
		Content: "done", Usage: llm.Usage{InputTokens: 20, CacheReadTokens: 7, CacheWriteTokens: 4, OutputTokens: 2},
	}})
	fixture := newGatewayFixtureWithProvider(t, 32, provider)
	actor, err := fixture.conversations.Create("usage")
	if err != nil {
		t.Fatal(err)
	}
	actor.Core().SetCompactRuntime(compact.RuntimeConfig{MainContextWindow: 100000, MainMaxTokens: 100}, nil)
	id := actor.Core().SessionID()
	identity := registerTestChatIdentity(t, fixture, "usage-face")
	origin := newGatewayTestConnection(32, identity)
	watcher := newGatewayTestConnection(32, identity)
	legacy := newGatewayTestConnection(32, identity)

	negotiateModelFeatures(t, fixture, watcher, identity, protocol.FaceFeatureChatUsage)
	for _, state := range []*connection{watcher, legacy} {
		fixture.gateway.mu.Lock()
		fixture.gateway.connections[state.peer] = state
		fixture.gateway.mu.Unlock()
		fixture.gateway.handleSubscribe(state, identity, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
			RequestID: "subscribe", ConversationIDs: []string{id}, EventTypes: []protocol.FaceEventType{protocol.FaceEventChatUsage},
		}))
		nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	}
	fixture.gateway.handleChat(origin, identity, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "with-usage", ConversationID: id, Content: "hello",
	}))
	nextPayload[protocol.FaceAccepted](t, origin, protocol.TypeFaceAccepted)
	event := nextPayload[protocol.FaceEvent](t, watcher, protocol.TypeFaceEvent)
	payload, err := protocol.StrictDecode[protocol.ChatUsageEventData](event.Data)
	if err != nil {
		t.Fatal(err)
	}
	turn := protocol.FaceUsage{InputTokens: 20, CacheReadTokens: 7, CacheWriteTokens: 4, OutputTokens: 2, ContextWindow: 100000}
	cumulative := turn
	cumulative.ContextWindow = 0
	if event.Type != protocol.FaceEventChatUsage || event.RequestID != "with-usage" || payload.RequestID != event.RequestID ||
		payload.Turn != turn || payload.Cumulative != cumulative || payload.Turns != 1 || payload.ContextWindow != 100000 {
		t.Fatalf("usage event = %+v, payload = %+v", event, payload)
	}
	if result := nextPayload[protocol.FaceResult](t, origin, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("Chat result = %+v", result)
	}
	assertNoQueuedMessage(t, legacy)
	fixture.gateway.HandleFaceDisconnect(watcher.peer)
	reconnected := newGatewayTestConnection(32, identity)
	negotiateModelFeatures(t, fixture, reconnected, identity, protocol.FaceFeatureChatUsage)
	for _, state := range []*connection{reconnected, legacy} {
		fixture.gateway.handleConversationSnapshot(state, identity, commandEnvelope(t, protocol.TypeFaceConversationSnapshot, protocol.FaceConversationSnapshot{
			RequestID: "restore", ConversationID: id,
		}))
		nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		snapshot := nextPayload[protocol.FaceSnapshot](t, state, protocol.TypeFaceSnapshot)
		if state == legacy {
			if snapshot.Snapshot.Usage != nil {
				t.Fatal("legacy snapshot includes usage")
			}
			continue
		}
		want := protocol.FaceSessionUsage{LastTurn: turn, Cumulative: cumulative, Turns: 1}
		if snapshot.Snapshot.Usage == nil || *snapshot.Snapshot.Usage != want {
			t.Fatalf("reconnected usage = %+v", snapshot.Snapshot.Usage)
		}
	}
	// 同时检查只协商能力、没有会话读取 scope 时的拦截。
	denied := newGatewayTestConnection(32, protocol.FaceIdentity{Scopes: []protocol.FaceScope{protocol.FaceScopeChat}})
	denied.subscribed = true
	denied.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureChatUsage: {}}
	if fixture.gateway.matchesLocked(denied, domainEvent{typ: protocol.FaceEventChatUsage, conversationID: id}) {
		t.Fatal("usage event was visible without sessions read scope")
	}
	if provider.Calls() != 1 || event.Timestamp.Equal(time.Time{}) {
		t.Fatal("expected one provider response and a timestamped event")
	}
}
