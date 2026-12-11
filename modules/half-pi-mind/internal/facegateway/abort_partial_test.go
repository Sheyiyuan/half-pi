package facegateway

import (
	"context"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type blockingStreamProvider struct {
	streamed chan struct{}
	text     string
	thinking string
}

func (p *blockingStreamProvider) Chat(ctx context.Context, _ *llm.LLMRequest) (*llm.LLMResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *blockingStreamProvider) ChatStreamWithCallbacks(ctx context.Context, _ *llm.LLMRequest, cb llm.StreamCallbacks) (*llm.LLMResponse, error) {
	if p.thinking != "" {
		if err := cb.OnThinking(p.thinking); err != nil {
			return nil, err
		}
	}
	if p.text != "" {
		if err := cb.OnText(p.text); err != nil {
			return nil, err
		}
	}
	close(p.streamed)
	<-ctx.Done()
	// 尝试在取消后发送迟到增量，必须被忽略。
	_ = cb.OnText(" LATE_AFTER_CANCEL")
	return nil, ctx.Err()
}

func TestAbortedHistoryFieldRequiresNegotiation(t *testing.T) {
	const conversationID = "aborted-history"
	fixture := newGatewayFixture(t, 16)
	createConversation(t, fixture, conversationID)
	if err := fixture.store.AppendMessages(conversationID, 0, []store.Message{
		{Role: "assistant", Content: "retained text", RequestID: "chat", Aborted: true, Seq: 1},
	}); err != nil {
		t.Fatal(err)
	}
	identity := registerTestChatIdentity(t, fixture, "reader", protocol.FaceScopeSessionsRead)
	face := newGatewayTestConnection(16, identity)
	dispatch := func(kind string, payload any) {
		fixture.gateway.handleCommand(face, identity, commandEnvelope(t, kind, payload))
	}

	check := func(negotiated bool) {
		t.Helper()
		dispatch(protocol.TypeFaceConversationSnapshot, protocol.FaceConversationSnapshot{RequestID: "snapshot", ConversationID: conversationID})
		_ = nextPayload[protocol.FaceAccepted](t, face, protocol.TypeFaceAccepted)
		select {
		case envelope := <-face.queue:
			payload := string(envelope.Payload)
			if envelope.Type != protocol.TypeFaceSnapshot || !strings.Contains(payload, "retained text") ||
				strings.Contains(payload, `"aborted":true`) != negotiated {
				t.Fatalf("snapshot (negotiated=%t): %s", negotiated, payload)
			}
		default:
			t.Fatal("missing snapshot")
		}
		dispatch(protocol.TypeFaceConversationMessages, protocol.FaceConversationMessages{RequestID: "page", ConversationID: conversationID})
		_ = nextPayload[protocol.FaceAccepted](t, face, protocol.TypeFaceAccepted)
		page := nextPayload[protocol.FaceResult](t, face, protocol.TypeFaceResult)
		data := string(page.Data)
		if page.Status != protocol.FaceResultSucceeded || !strings.Contains(data, "retained text") ||
			strings.Contains(data, `"aborted":true`) != negotiated {
			t.Fatalf("history (negotiated=%t): %s", negotiated, data)
		}
	}
	check(false)
	negotiateModelFeatures(t, fixture, face, identity, protocol.FaceFeatureChatAbortRetention)
	check(true)
}

func TestFaceChatCancelRetainsPartialReplyInSnapshotAndHistory(t *testing.T) {
	const (
		conversationID = "abort-partial-conv"
		chatRequestID  = "req-abort-stream"
	)
	provider := &blockingStreamProvider{
		streamed: make(chan struct{}),
		thinking: "analyzing request",
		text:     "Partial streamed response before stop",
	}
	fixture := newGatewayFixtureWithProvider(t, 32, provider)
	createConversation(t, fixture, conversationID)
	url := startGatewayWireServer(t, fixture)

	credential, err := fixture.store.AddFaceToken("abort-face", []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	face := connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)
	_ = historyCommand[protocol.FaceCapabilitiesResult](t, face, protocol.TypeFaceCapabilitiesGet,
		protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesGet{
			RequestID: "cap-1",
			AcceptFeatures: []string{
				string(protocol.FaceFeatureHistoryPaging),
				string(protocol.FaceFeatureChatThinking),
				string(protocol.FaceFeatureChatReceipts),
			},
		})

	if err := face.SendPayload(chatRequestID, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: chatRequestID, ConversationID: conversationID, Content: "write a long answer",
	}); err != nil {
		t.Fatal(err)
	}
	_, accepted, err := wss.ReadPayload[protocol.FaceAccepted](face)
	if err != nil || accepted.RequestID != chatRequestID {
		t.Fatalf("accepted = %+v, err = %v", accepted, err)
	}

	// 等待半截文本已经流式产出后发送取消。
	<-provider.streamed
	if err := face.SendPayload("cancel-1", protocol.TypeFaceChatCancel, protocol.FaceChatCancel{
		RequestID: "cancel-1", ConversationID: conversationID, TargetRequestID: chatRequestID,
	}); err != nil {
		t.Fatal(err)
	}

	// 读到原 Chat 的 cancelled 终态结果。
	sawCancelled := false
	for !sawCancelled {
		env, err := face.Read()
		if err != nil {
			t.Fatal(err)
		}
		if env.Type == protocol.TypeFaceResult {
			res, err := protocol.DecodePayload[protocol.FaceResult](&env)
			if err != nil {
				t.Fatal(err)
			}
			if res.RequestID == chatRequestID {
				if res.Status != protocol.FaceResultCancelled {
					t.Fatalf("chat result status = %q, want cancelled", res.Status)
				}
				sawCancelled = true
			}
		}
	}

	// 模拟 Face 重连（新设备或重连会话）并拉取 snapshot 与 history，确认半截 assistant 回复被持久化且带 aborted=true。
	credential2, err := fixture.store.AddFaceToken("abort-face-reconnect", []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	face2 := connectWireFace(t, url, credential2.Label, credential2.Token, credential2.ApplicationKey)
	_ = historyCommand[protocol.FaceCapabilitiesResult](t, face2, protocol.TypeFaceCapabilitiesGet,
		protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesGet{
			RequestID: "cap-2",
			AcceptFeatures: []string{
				string(protocol.FaceFeatureHistoryPaging),
				string(protocol.FaceFeatureChatThinking),
				string(protocol.FaceFeatureChatAbortRetention),
			},
		})
	historyAccept(t, face2, protocol.TypeFaceConversationSnapshot, protocol.FaceOperationConversationSnapshot,
		protocol.FaceConversationSnapshot{RequestID: "snap-1", ConversationID: conversationID})
	_, snap, err := wss.ReadPayload[protocol.FaceSnapshot](face2)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Snapshot.Messages) != 2 {
		t.Fatalf("snapshot messages = %+v, want 2 (user + partial assistant)", snap.Snapshot.Messages)
	}
	partial := snap.Snapshot.Messages[1]
	if partial.Role != "assistant" || partial.Content != provider.text ||
		partial.ReasoningContent != provider.thinking || !partial.Aborted || partial.RequestID != chatRequestID {
		t.Fatalf("unexpected retained partial message in snapshot: %+v", partial)
	}

	// 同时校验历史分页接口返回一致结果。
	historyRes := historyCommand[protocol.ConversationMessagesResult](t, face2, protocol.TypeFaceConversationMessages,
		protocol.FaceOperationConversationMessages, protocol.FaceConversationMessages{
			RequestID: "hist-1", ConversationID: conversationID, Limit: protocol.DefaultFaceMessageListLimit,
		})
	if len(historyRes.Messages) != 2 || historyRes.Messages[1].Content != provider.text || !historyRes.Messages[1].Aborted {
		t.Fatalf("unexpected retained partial message in history: %+v", historyRes.Messages)
	}

	legacyCredential, err := fixture.store.AddFaceToken("abort-face-legacy", []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyFace := connectWireFace(t, url, legacyCredential.Label, legacyCredential.Token, legacyCredential.ApplicationKey)
	historyAccept(t, legacyFace, protocol.TypeFaceConversationSnapshot, protocol.FaceOperationConversationSnapshot,
		protocol.FaceConversationSnapshot{RequestID: "snap-legacy", ConversationID: conversationID})
	legacyEnvelope, legacySnapshot, err := wss.ReadPayload[protocol.FaceSnapshot](legacyFace)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacySnapshot.Snapshot.Messages) != 2 || legacySnapshot.Snapshot.Messages[1].Content != provider.text ||
		strings.Contains(string(legacyEnvelope.Payload), `"aborted"`) {
		t.Fatalf("legacy snapshot = %s", legacyEnvelope.Payload)
	}
	legacyHistory := historyCommand[protocol.ConversationMessagesResult](t, legacyFace, protocol.TypeFaceConversationMessages,
		protocol.FaceOperationConversationMessages, protocol.FaceConversationMessages{
			RequestID: "hist-legacy", ConversationID: conversationID, Limit: protocol.DefaultFaceMessageListLimit,
		})
	if len(legacyHistory.Messages) != 2 || legacyHistory.Messages[1].Content != provider.text || legacyHistory.Messages[1].Aborted {
		t.Fatalf("legacy history = %+v", legacyHistory)
	}
}

func TestFaceChatCancelBeforeOutputDoesNotPersistEmptyAssistantMessage(t *testing.T) {
	const (
		conversationID = "abort-empty-conv"
		chatRequestID  = "req-abort-empty"
	)
	provider := &blockingStreamProvider{
		streamed: make(chan struct{}),
		text:     "",
	}
	fixture := newGatewayFixtureWithProvider(t, 32, provider)
	createConversation(t, fixture, conversationID)
	url := startGatewayWireServer(t, fixture)

	credential, err := fixture.store.AddFaceToken("abort-empty-face", []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	face := connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)

	if err := face.SendPayload(chatRequestID, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: chatRequestID, ConversationID: conversationID, Content: "hello",
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err = wss.ReadPayload[protocol.FaceAccepted](face)
	if err != nil {
		t.Fatal(err)
	}

	<-provider.streamed
	if err := face.SendPayload("cancel-empty", protocol.TypeFaceChatCancel, protocol.FaceChatCancel{
		RequestID: "cancel-empty", ConversationID: conversationID, TargetRequestID: chatRequestID,
	}); err != nil {
		t.Fatal(err)
	}
	for {
		env, err := face.Read()
		if err != nil {
			t.Fatal(err)
		}
		if env.Type == protocol.TypeFaceResult {
			res, err := protocol.DecodePayload[protocol.FaceResult](&env)
			if err != nil {
				t.Fatal(err)
			}
			if res.RequestID == chatRequestID {
				break
			}
		}
	}

	msgs, err := fixture.store.GetMessages(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("expected only user message on empty abort, got %+v", msgs)
	}
}
