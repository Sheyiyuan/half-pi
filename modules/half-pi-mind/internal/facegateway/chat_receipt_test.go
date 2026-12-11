package facegateway

import (
	"database/sql"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestLegacyAbortedCheckpointIsInterrupted(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	const conversationID = "conv-aborted-checkpoint"
	createConversation(t, fixture, conversationID)
	identity := registerTestChatIdentity(t, fixture, "chat-face")
	state := newGatewayTestConnection(16, identity)
	state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureChatReceipts: {}}
	for _, requestID := range []string{"normal", "aborted"} {
		created, err := fixture.store.CreateFaceChatReceipt(store.FaceChatReceipt{
			PrincipalID: identity.ID, RequestID: requestID, ConversationID: conversationID, AcceptedAt: time.Now(),
		})
		if !created || err != nil {
			t.Fatalf("create test receipt = %t, %v", created, err)
		}
	}
	if err := fixture.store.AppendMessagesWithFaceChatReply(conversationID, 0, []store.Message{
		{Role: "assistant", RequestID: "normal", Content: "complete", Seq: 1},
	}, identity.ID, "normal"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.AppendMessages(conversationID, 1, []store.Message{
		{Role: "assistant", RequestID: "aborted", Content: "partial", Aborted: true, Seq: 2},
	}); err != nil {
		t.Fatal(err)
	}
	rawDB, err := sql.Open("sqlite", fixture.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	if _, err := rawDB.Exec(`UPDATE face_chat_receipts SET history_seq = 2 WHERE request_id = 'aborted'`); err != nil {
		t.Fatal(err)
	}
	request := protocol.FaceChatReceiptGet{RequestID: "receipt-normal", ConversationID: conversationID, TargetRequestID: "normal"}
	if got := readTestChatReceipt(t, fixture, state, identity, request); got.State != protocol.FaceChatReceiptHistoryCommitted || got.HistorySeq != 1 {
		t.Fatalf("normal checkpoint = %+v", got)
	}
	request.RequestID, request.TargetRequestID = "receipt-aborted", "aborted"
	if got := readTestChatReceipt(t, fixture, state, identity, request); got.State != protocol.FaceChatReceiptInterrupted || got.HistorySeq != 0 || got.Result != nil {
		t.Fatalf("legacy aborted checkpoint = %+v", got)
	}
}

func TestChatCancelReportsPartialWriteOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failWrite bool
		status    protocol.FaceResultStatus
		code      protocol.FaceErrorCode
		seq       int
	}{
		{name: "partial committed", status: protocol.FaceResultCancelled, code: protocol.FaceErrorCancelled, seq: 2},
		{name: "partial insert failed", failWrite: true, status: protocol.FaceResultFailed, code: protocol.FaceErrorInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &blockingStreamProvider{streamed: make(chan struct{}), text: "received partial"}
			fixture := newGatewayFixtureWithProvider(t, 16, provider)
			const conversationID = "conv-abort-partial-write"
			createConversation(t, fixture, conversationID)
			if tc.failWrite {
				rawDB, err := sql.Open("sqlite", fixture.databasePath)
				if err != nil {
					t.Fatal(err)
				}
				defer rawDB.Close()
				if _, err := rawDB.Exec(`CREATE TRIGGER reject_aborted_message BEFORE INSERT ON messages WHEN NEW.aborted = 1
					BEGIN SELECT RAISE(ABORT, 'injected partial write failure'); END`); err != nil {
					t.Fatal(err)
				}
			}
			identity := registerTestChatIdentity(t, fixture, "chat-face")
			state := newGatewayTestConnection(16, identity)
			state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureChatReceipts: {}}
			request := protocol.FaceChat{RequestID: "chat-cancel-write", ConversationID: conversationID, Content: "hold"}
			fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
			nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
			select {
			case <-provider.streamed:
			case <-time.After(time.Second):
				t.Fatal("Chat did not produce a partial reply")
			}
			fixture.gateway.handleChatCancel(state, identity, commandEnvelope(t, protocol.TypeFaceChatCancel, protocol.FaceChatCancel{
				RequestID: "stop", ConversationID: conversationID, TargetRequestID: request.RequestID,
			}))
			nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
			var terminal protocol.FaceResult
			for range 2 {
				result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
				if result.RequestID == request.RequestID {
					terminal = result
				}
			}
			if terminal.Status != tc.status || terminal.ErrorCode != tc.code {
				t.Fatalf("Chat result = %+v, want %s / %s", terminal, tc.status, tc.code)
			}
			receipt := readTestChatReceipt(t, fixture, state, identity, protocol.FaceChatReceiptGet{
				RequestID: "receipt", ConversationID: conversationID, TargetRequestID: request.RequestID,
			})
			if receipt.State != protocol.FaceChatReceiptTerminal || receipt.HistorySeq != tc.seq || receipt.Result.Status != tc.status {
				t.Fatalf("receipt = %+v, want seq %d / %s", receipt, tc.seq, tc.status)
			}
		})
	}
}

func TestActiveChatReplayRegistersTerminalWaiter(t *testing.T) {
	provider := &controlledChatLLM{started: make(chan string, 1), release: make(chan struct{})}
	fixture := newGatewayFixtureWithProvider(t, 16, provider)
	createConversation(t, fixture, "conv-chat")
	identity := registerTestChatIdentity(t, fixture, "chat-face")
	other := registerTestChatIdentity(t, fixture, "other-face")
	origin := newGatewayTestConnection(16, identity)
	fixture.gateway.mu.Lock()
	fixture.gateway.connections[origin.peer] = origin
	fixture.gateway.mu.Unlock()
	request := protocol.FaceChat{RequestID: "chat-await", ConversationID: "conv-chat", Content: "hold"}
	fixture.gateway.handleChat(origin, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
	nextPayload[protocol.FaceAccepted](t, origin, protocol.TypeFaceAccepted)
	select {
	case <-provider.started:
	case <-time.After(time.Second):
		t.Fatal("Chat did not start")
	}
	fixture.gateway.HandleFaceDisconnect(origin.peer)

	reconnected := newGatewayTestConnection(16, identity)
	reconnected.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureChatReceipts: {}}
	receiptRequest := protocol.FaceChatReceiptGet{RequestID: "receipt", ConversationID: request.ConversationID, TargetRequestID: request.RequestID}
	if receipt := readTestChatReceipt(t, fixture, reconnected, identity, receiptRequest); receipt.State != protocol.FaceChatReceiptActive {
		t.Fatalf("active Chat receipt = %+v", receipt)
	}
	otherConnection := newGatewayTestConnection(16, other)
	otherConnection.features = reconnected.features
	if receipt := readTestChatReceipt(t, fixture, otherConnection, other, receiptRequest); receipt.State != protocol.FaceChatReceiptUnknown {
		t.Fatalf("different principal could query receipt: %+v", receipt)
	}
	for range 2 {
		fixture.gateway.handleChat(reconnected, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
		if accepted := nextPayload[protocol.FaceAccepted](t, reconnected, protocol.TypeFaceAccepted); accepted.RequestID != request.RequestID {
			t.Fatalf("reconnected acceptance = %+v", accepted)
		}
	}
	close(provider.release)
	if result := nextPayload[protocol.FaceResult](t, reconnected, protocol.TypeFaceResult); result.RequestID != request.RequestID || result.Content != "reply:hold" || provider.Calls() != 1 {
		t.Fatalf("terminal delivery = %+v, model calls = %d", result, provider.Calls())
	}
	assertNoQueuedMessage(t, origin)
	assertNoQueuedMessage(t, reconnected)
	if receipt := readTestChatReceipt(t, fixture, reconnected, identity, receiptRequest); receipt.State != protocol.FaceChatReceiptTerminal || receipt.HistorySeq != 2 || receipt.Result.Content != "reply:hold" {
		t.Fatalf("terminal Chat receipt = %+v", receipt)
	}
}

func readTestChatReceipt(t *testing.T, fixture *gatewayFixture, state *connection, identity protocol.FaceIdentity, request protocol.FaceChatReceiptGet) protocol.ChatReceiptGetResult {
	t.Helper()
	fixture.gateway.handleChatReceiptGet(state, identity, commandEnvelope(t, protocol.TypeFaceChatReceiptGet, request))
	nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	if err := protocol.ValidateFaceResultData(protocol.FaceOperationChatReceiptGet, result.Data); err != nil {
		t.Fatalf("receipt payload = %+v, %v", result, err)
	}
	receipt, err := protocol.StrictDecode[protocol.ChatReceiptGetResult](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestExpiredChatReceiptStillPreventsReplay(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	createConversation(t, fixture, "conv-chat")
	identity := registerTestChatIdentity(t, fixture, "chat-face")
	request := protocol.FaceChat{RequestID: "expired", ConversationID: "conv-chat", Content: "do not repeat"}
	digest, err := faceCommandDigest(protocol.FaceOperationChat, request)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * chatRequestRetention)
	created, err := fixture.store.CreateFaceChatReceipt(store.FaceChatReceipt{
		PrincipalID: identity.ID, RequestID: request.RequestID, ConversationID: request.ConversationID, Digest: digest, AcceptedAt: old,
	})
	if err != nil || !created {
		t.Fatalf("create test receipt = %t, %v", created, err)
	}
	err = fixture.store.CompleteFaceChatReceipt(identity.ID, protocol.FaceResult{
		RequestID: request.RequestID, ConversationID: request.ConversationID, Status: protocol.FaceResultFailed,
		ErrorCode: protocol.FaceErrorInternal, Error: "interrupted",
	}, old)
	if err != nil {
		t.Fatal(err)
	}
	state := newGatewayTestConnection(16, identity)
	state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureChatReceipts: {}}
	receipt := readTestChatReceipt(t, fixture, state, identity,
		protocol.FaceChatReceiptGet{RequestID: "receipt", ConversationID: request.ConversationID, TargetRequestID: request.RequestID})
	if receipt.State != protocol.FaceChatReceiptExpired {
		t.Fatalf("receipt = %+v", receipt)
	}
	fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
	if replay := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); replay.Code != protocol.FaceErrorRequestInProgress {
		t.Fatalf("expired Chat replay = %+v", replay)
	}
	request.Content = "different input"
	fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
	if replay := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); replay.Code != protocol.FaceErrorRequestConflict {
		t.Fatalf("expired Chat digest mismatch = %+v", replay)
	}
	if messages, err := fixture.store.GetMessages(request.ConversationID); err != nil || len(messages) != 0 {
		t.Fatalf("expired Chat wrote messages: %+v, %v", messages, err)
	}
}
