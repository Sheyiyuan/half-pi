package facegateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestEncryptedChatsKeepDistinctConversationIDsForReusedRequestID(t *testing.T) {
	const (
		conversationID = "shared-chat-conversation"
		requestID      = "reused-chat-request"
		tool           = "facegateway_shared_chat_fixture"
	)
	executor.Register(executor.Tool{
		Name: tool,
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			return &executor.ToolResult{Success: true, Output: "tool ran"}
		},
	})
	toolStep := llm.ScriptedStep{Response: llm.LLMResponse{
		ToolCalls: []llm.ToolCall{{ID: "fixture-call", Name: tool, Args: "{}"}},
	}}
	provider := llm.NewScriptedProvider(
		toolStep, llm.ScriptedStep{Response: llm.LLMResponse{Content: "first reply"}},
		toolStep, llm.ScriptedStep{Response: llm.LLMResponse{Content: "second reply"}},
	)
	fixture := newGatewayFixtureWithProvider(t, 32, provider)
	createConversation(t, fixture, conversationID)
	url := startGatewayWireServer(t, fixture)
	replies := []string{"first reply", "second reply"}
	chatIDs := make([]string, 0, len(replies))
	for index, reply := range replies {
		label := []string{"chat-first", "chat-second"}[index]
		credential, err := fixture.store.AddFaceToken(label, []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead})
		if err != nil {
			t.Fatal(err)
		}
		face := connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)
		capabilities := historyCommand[protocol.FaceCapabilitiesResult](t, face, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesGet{
				RequestID: "capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureChatCorrelation), string(protocol.FaceFeatureChatReceipts)},
			})
		if !slices.Contains(capabilities.Features, protocol.FaceFeatureChatCorrelation) {
			t.Fatal("Chat correlation capability was not negotiated")
		}
		request := protocol.FaceChat{RequestID: requestID, ConversationID: conversationID, Content: reply}
		if err := face.SendPayload(requestID, protocol.TypeFaceChat, request); err != nil {
			t.Fatal(err)
		}
		_, accepted, err := wss.ReadPayload[protocol.FaceAccepted](face)
		if err != nil || accepted.RequestID != requestID || accepted.Operation != protocol.FaceOperationChat {
			t.Fatalf("acceptance = %+v, %v", accepted, err)
		}
		_, result, err := wss.ReadPayload[protocol.FaceResult](face)
		if err != nil || result.RequestID != requestID || result.ChatID != accepted.ChatID || result.Content != reply {
			t.Fatalf("protocol result = %+v, %v", result, err)
		}
		chatID := requestID
		if accepted.ChatID != "" {
			chatID = accepted.ChatID
		}
		chatIDs = append(chatIDs, chatID)
		receipt := historyCommand[protocol.ChatReceiptGetResult](t, face, protocol.TypeFaceChatReceiptGet,
			protocol.FaceOperationChatReceiptGet, protocol.FaceChatReceiptGet{
				RequestID: "receipt", ConversationID: conversationID, TargetRequestID: requestID,
			})
		if receipt.State != protocol.FaceChatReceiptTerminal || receipt.ChatID != accepted.ChatID || receipt.Result.Content != reply {
			t.Fatalf("receipt = %+v", receipt)
		}
		for i, id := range chatIDs {
			stream := historyCommand[protocol.ChatStreamGetResult](t, face, protocol.TypeFaceChatStreamGet,
				protocol.FaceOperationChatStreamGet, protocol.FaceChatStreamGet{
					RequestID: "stream", ConversationID: conversationID, TargetRequestID: id,
				})
			if !stream.Terminal || len(stream.Responses) != 2 || stream.Responses[1].Content != replies[i] {
				t.Fatalf("stream %q = %+v", id, stream)
			}
		}
	}
	if chatIDs[0] != requestID || chatIDs[0] == chatIDs[1] || provider.Calls() != 4 {
		t.Fatalf("Chat IDs = %v, provider calls = %d", chatIDs, provider.Calls())
	}
	tools, err := fixture.store.ListToolDisplayProjections(conversationID)
	if err != nil || len(tools) != 2 {
		t.Fatalf("tool projections = %+v, %v", tools, err)
	}
	got := make(map[string]bool)
	for _, projection := range tools {
		got[projection.RequestID] = projection.Complete
	}
	if !got[chatIDs[0]] || !got[chatIDs[1]] {
		t.Fatalf("independent tool cards = %v", got)
	}
	identity, err := fixture.store.FaceIdentityByLabel("chat-second")
	if err != nil || identity == nil {
		t.Fatalf("read legacy Face identity: %v", err)
	}
	legacy := newGatewayTestConnection(8, *identity)
	fixture.gateway.handleChat(legacy, *identity, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: requestID, ConversationID: conversationID, Content: replies[1],
	}))
	if replay := nextPayload[protocol.FaceResult](t, legacy, protocol.TypeFaceResult); replay.ChatID != "" || replay.Content != replies[1] {
		t.Fatalf("legacy replay = %+v", replay)
	}
	fixture.gateway.handleChatStreamGet(legacy, *identity, commandEnvelope(t, protocol.TypeFaceChatStreamGet, protocol.FaceChatStreamGet{
		RequestID: "legacy-stream", ConversationID: conversationID, TargetRequestID: requestID,
	}))
	nextPayload[protocol.FaceAccepted](t, legacy, protocol.TypeFaceAccepted)
	if ambiguous := nextPayload[protocol.FaceResult](t, legacy, protocol.TypeFaceResult); ambiguous.ErrorCode != protocol.FaceErrorInvalidRequest {
		t.Fatalf("ambiguous legacy stream = %+v", ambiguous)
	}
}

func TestChatStreamBroadcastEndRecoveryAndOptIn(t *testing.T) {
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Response: llm.LLMResponse{Content: "你好 world"},
		Deltas:   []string{"你", "好", " ", "world"},
	})
	fixture := newGatewayFixtureWithProvider(t, 32, provider)
	createConversation(t, fixture, "stream-conversation")
	identity := registerTestChatIdentity(t, fixture, "stream-face", protocol.FaceScopeHandsRead)
	origin := newGatewayTestConnection(32, identity)
	observerIdentity := identity
	observerIdentity.ID, observerIdentity.Label = "observer-face", "observer-face"
	observer := newGatewayTestConnection(32, observerIdentity)
	quietIdentity := identity
	quietIdentity.ID, quietIdentity.Label = "quiet-face", "quiet-face"
	quiet := newGatewayTestConnection(32, quietIdentity)
	fixture.gateway.mu.Lock()
	fixture.gateway.connections[origin.peer] = origin
	fixture.gateway.connections[observer.peer] = observer
	fixture.gateway.connections[quiet.peer] = quiet
	fixture.gateway.mu.Unlock()
	subscribeForStream(t, fixture.gateway, origin, identity, "stream-conversation", []protocol.FaceTransientType{protocol.FaceTransientChatDelta})
	subscribeForStream(t, fixture.gateway, observer, observerIdentity, "stream-conversation", []protocol.FaceTransientType{protocol.FaceTransientChatDelta})
	subscribeForStream(t, fixture.gateway, quiet, quietIdentity, "stream-conversation", nil)

	fixture.gateway.handleChat(origin, identity, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "stream-request", ConversationID: "stream-conversation", Content: "hello",
	}))
	_ = nextPayload[protocol.FaceAccepted](t, origin, protocol.TypeFaceAccepted)
	originDelta := nextPayload[protocol.FaceChatDelta](t, origin, protocol.TypeFaceChatDelta)
	observerDelta := nextPayload[protocol.FaceChatDelta](t, observer, protocol.TypeFaceChatDelta)
	if originDelta != observerDelta || originDelta.Delta != "你好 world" || originDelta.Seq != 1 || originDelta.Offset != 0 {
		t.Fatalf("stream deltas = origin %#v observer %#v", originDelta, observerDelta)
	}
	originEnd := nextPayload[protocol.FaceChatStreamEnd](t, origin, protocol.TypeFaceChatStreamEnd)
	observerEnd := nextPayload[protocol.FaceChatStreamEnd](t, observer, protocol.TypeFaceChatStreamEnd)
	if originEnd != observerEnd || !originEnd.Complete || originEnd.LastSeq != 1 || originEnd.ResponseCount != 1 {
		t.Fatalf("stream ends = origin %#v observer %#v", originEnd, observerEnd)
	}
	result := nextPayload[protocol.FaceResult](t, origin, protocol.TypeFaceResult)
	if result.Content != originDelta.Delta || result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("authoritative result = %#v", result)
	}
	assertNoQueuedMessage(t, quiet)

	fixture.gateway.handleChatStreamGet(observer, observerIdentity, commandEnvelope(t, protocol.TypeFaceChatStreamGet, protocol.FaceChatStreamGet{
		RequestID: "recover-request", ConversationID: "stream-conversation", TargetRequestID: "stream-request",
	}))
	_ = nextPayload[protocol.FaceAccepted](t, observer, protocol.TypeFaceAccepted)
	recoveryResult := nextPayload[protocol.FaceResult](t, observer, protocol.TypeFaceResult)
	recovery, err := protocol.StrictDecode[protocol.ChatStreamGetResult](recoveryResult.Data)
	if err != nil || !recovery.Terminal || recovery.Status != protocol.FaceResultSucceeded || recovery.LastSeq != 1 ||
		len(recovery.Responses) != 1 || recovery.Responses[0].Content != result.Content || !recovery.Responses[0].Complete {
		t.Fatalf("stream recovery = %#v, %v", recovery, err)
	}
}

func TestCapabilitiesMessagesAndRunProgress(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	createConversation(t, fixture, "query-conversation")
	if err := fixture.store.AppendMessages("query-conversation", 0, []store.Message{
		{Role: "user", Content: "one", RequestID: "chat-1", Seq: 1},
		{Role: "assistant", Content: "two", RequestID: "chat-1", Seq: 2},
		{Role: "user", Content: "three", RequestID: "chat-2", Seq: 3},
	}); err != nil {
		t.Fatal(err)
	}
	identity := protocol.FaceIdentity{
		ID: "query-face", Label: "query-face", Profile: protocol.FaceProfileOperator,
		Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeRunsOutput, protocol.FaceScopeHandsRead},
	}
	state := newGatewayTestConnection(32, identity)

	fixture.gateway.handleCapabilitiesGet(state, identity, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet,
		protocol.FaceCapabilitiesGet{RequestID: "capabilities"}))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	capResult := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](capResult.Data)
	if err != nil || capabilities.Revision != protocol.FaceProtocolRevision || len(capabilities.Features) != 4 || capabilities.Identity.ID != identity.ID {
		t.Fatalf("capabilities = %#v, %v", capabilities, err)
	}

	fixture.gateway.handleConversationMessages(state, identity, commandEnvelope(t, protocol.TypeFaceConversationMessages,
		protocol.FaceConversationMessages{RequestID: "messages", ConversationID: "query-conversation", Limit: 2}))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	messageResult := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	page, err := protocol.StrictDecode[protocol.ConversationMessagesResult](messageResult.Data)
	if err != nil || !page.HasMore || page.NextBeforeSeq != 2 || len(page.Messages) != 2 ||
		page.Messages[0].RequestID != "chat-1" || page.Messages[1].RequestID != "chat-2" {
		t.Fatalf("message page = %#v, %v", page, err)
	}

	fixture.gateway.mu.Lock()
	fixture.gateway.connections[state.peer] = state
	fixture.gateway.mu.Unlock()
	subscribeForStream(t, fixture.gateway, state, identity, "query-conversation", []protocol.FaceTransientType{protocol.FaceTransientRunProgress})
	fixture.gateway.PublishRunProgress(remoteexec.ProgressObservation{
		Run: remoteexec.Run{
			ID: "legacy-run", SessionID: "query-conversation", Status: protocol.RunRunning,
			Metadata: remoteexec.AuditMetadata{RequestID: "chat-2"},
		},
		Progress: protocol.RPCProgress{RunID: "legacy-run", Seq: 1, Kind: protocol.ProgressStdout, Data: "hidden"},
	})
	assertNoQueuedMessage(t, state)
	fixture.gateway.PublishRunProgress(remoteexec.ProgressObservation{
		Run: remoteexec.Run{
			ID: "run-1", SessionID: "query-conversation", Status: protocol.RunRunning,
			Metadata: remoteexec.AuditMetadata{RequestID: "chat-2", DetailMode: protocol.FaceDetailModeTransparent},
		},
		Progress: protocol.RPCProgress{RunID: "run-1", Seq: 3, Kind: protocol.ProgressStderr, Data: "warning"},
		Gap:      true,
	})
	progress := nextPayload[protocol.FaceRunProgress](t, state, protocol.TypeFaceRunProgress)
	if progress.RequestID != "chat-2" || progress.Seq != 3 || !progress.Gap || progress.Data != "warning" {
		t.Fatalf("run progress = %#v", progress)
	}
	fixture.gateway.PublishRunProgress(remoteexec.ProgressObservation{
		Run:      remoteexec.Run{ID: "task-1", SessionID: "query-conversation", Status: protocol.RunRunning, DurableTask: true},
		Progress: protocol.RPCProgress{RunID: "task-1", Seq: 1, Kind: protocol.ProgressStdout, Data: "task"},
	})
	assertNoQueuedMessage(t, state)

	deniedIdentity := protocol.FaceIdentity{
		ID: "no-output-face", Label: "no-output-face", Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead},
	}
	denied := newGatewayTestConnection(4, deniedIdentity)
	fixture.gateway.handleSubscribe(denied, deniedIdentity, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
		RequestID: "subscribe-denied", ConversationIDs: []string{"query-conversation"},
		TransientTypes: []protocol.FaceTransientType{protocol.FaceTransientRunProgress},
	}))
	if faceErr := nextPayload[protocol.FaceError](t, denied, protocol.TypeFaceError); faceErr.Code != protocol.FaceErrorForbidden {
		t.Fatalf("run progress subscription error = %#v", faceErr)
	}
}

func TestChatStreamFailureAndCancellationEndIncomplete(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status protocol.FaceResultStatus
	}{
		{name: "provider failure", err: errors.New("provider failed"), status: protocol.FaceResultFailed},
		{name: "context cancellation", err: context.Canceled, status: protocol.FaceResultCancelled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := &partialStreamProvider{err: test.err}
			fixture := newGatewayFixtureWithProvider(t, 32, provider)
			conversationID := "incomplete-stream"
			createConversation(t, fixture, conversationID)
			identity := registerTestChatIdentity(t, fixture, "stream-face", protocol.FaceScopeHandsRead)
			state := newGatewayTestConnection(32, identity)
			fixture.gateway.mu.Lock()
			fixture.gateway.connections[state.peer] = state
			fixture.gateway.mu.Unlock()
			subscribeForStream(t, fixture.gateway, state, identity, conversationID,
				[]protocol.FaceTransientType{protocol.FaceTransientChatDelta})

			fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
				RequestID: "incomplete-request", ConversationID: conversationID, Content: "hello",
			}))
			_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
			delta := nextPayload[protocol.FaceChatDelta](t, state, protocol.TypeFaceChatDelta)
			end := nextPayload[protocol.FaceChatStreamEnd](t, state, protocol.TypeFaceChatStreamEnd)
			result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
			if delta.Delta != "partial" || end.Complete || end.Status != test.status || end.LastSeq != delta.Seq ||
				result.Status != test.status || result.Content != "" {
				t.Fatalf("incomplete stream = delta %#v end %#v result %#v", delta, end, result)
			}
		})
	}
}

func TestOutboundSchedulerEvictsTransientForReliable(t *testing.T) {
	queue := newOutboundScheduler(2)
	if !queue.enqueue(protocol.Envelope{Type: protocol.TypeFaceChatDelta, Payload: []byte(`{"delta":"one"}`)}, true) ||
		!queue.enqueue(protocol.Envelope{Type: protocol.TypeFaceRunProgress, Payload: []byte(`{"data":"two"}`)}, true) {
		t.Fatal("transient setup failed")
	}
	if !queue.enqueue(protocol.Envelope{Type: protocol.TypeFaceResult, Payload: []byte(`{"status":"succeeded"}`)}, false) {
		t.Fatal("reliable message did not evict a transient")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	first, ok := queue.pop(ctx)
	if !ok || first.Type != protocol.TypeFaceRunProgress {
		t.Fatalf("first retained item = %#v", first)
	}
	second, ok := queue.pop(ctx)
	if !ok || second.Type != protocol.TypeFaceResult {
		t.Fatalf("reliable item = %#v", second)
	}
}

func TestTransientOverflowDoesNotMarkConnectionSlow(t *testing.T) {
	gateway := &Gateway{}
	state := &connection{outbound: newOutboundScheduler(1)}
	state.mu.Lock()
	if !gateway.enqueueTransientLocked(state, protocol.Envelope{Type: protocol.TypeFaceChatDelta, Payload: []byte(`{"delta":"one"}`)}) {
		t.Fatal("first transient was not queued")
	}
	if gateway.enqueueTransientLocked(state, protocol.Envelope{Type: protocol.TypeFaceChatDelta, Payload: []byte(`{"delta":"two"}`)}) {
		t.Fatal("overflowing transient was queued")
	}
	if state.slow {
		t.Fatal("transient overflow marked connection slow")
	}
	if !gateway.enqueueLocked(state, protocol.Envelope{Type: protocol.TypeFaceResult, Payload: []byte(`{"status":"succeeded"}`)}) {
		t.Fatal("reliable message did not evict queued transient")
	}
	state.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	message, ok := state.outbound.pop(ctx)
	if !ok || message.Type != protocol.TypeFaceResult || state.slow {
		t.Fatalf("retained message = %#v slow=%t", message, state.slow)
	}
}

func subscribeForStream(t *testing.T, gateway *Gateway, state *connection, identity protocol.FaceIdentity, conversationID string, transient []protocol.FaceTransientType) {
	t.Helper()
	gateway.handleSubscribe(state, identity, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
		RequestID: "subscribe-" + identity.ID, ConversationIDs: []string{conversationID},
		EventTypes: []protocol.FaceEventType{protocol.FaceEventHandConnected}, TransientTypes: transient,
	}))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
}

type partialStreamProvider struct {
	err error
}

func (p *partialStreamProvider) Chat(context.Context, *llm.LLMRequest) (*llm.LLMResponse, error) {
	return nil, p.err
}

func (p *partialStreamProvider) ChatStream(_ context.Context, _ *llm.LLMRequest, onDelta llm.TextDeltaFunc) (*llm.LLMResponse, error) {
	if err := onDelta("partial"); err != nil {
		return nil, err
	}
	return nil, p.err
}
