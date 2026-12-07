package tui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestChatCorrelationKeepsRemoteAndLocalChatSeparate(t *testing.T) {
	model, _ := readyModel(t)
	model.activeID = "conversation-1"
	conversation := newConversation(model.activeID)
	model.conversations[model.activeID] = conversation
	model.features[protocol.FaceFeatureChatCorrelation] = struct{}{}
	model.idSource = sequenceIDSource(t, "shared-request", "refresh")
	remote := ensureChat(conversation, "shared-request")
	remote.Terminal, remote.Confirmed = true, true
	remote.Responses[1] = &responseState{Index: 1, Content: "remote reply", Complete: true}
	model.composer.SetValue("local prompt")
	if _, err := model.submitComposer(); err != nil {
		t.Fatal(err)
	}
	model.applyAccepted(protocol.FaceAccepted{RequestID: "shared-request", ChatID: "local-alias", ConversationID: model.activeID, Operation: protocol.FaceOperationChat})
	model.applyDelta(protocol.FaceChatDelta{RequestID: "local-alias", ConversationID: model.activeID, ResponseIndex: 1, Seq: 1, Delta: "local reply"})
	model.applyResult(protocol.FaceResult{RequestID: "shared-request", ChatID: "local-alias", ConversationID: model.activeID,
		Status: protocol.FaceResultSucceeded, Content: "local reply"})
	local := conversation.Chats["local-alias"]
	if len(conversation.ChatOrder) != 2 || local == nil || !local.Confirmed || local.UserText != "local prompt" ||
		local.Responses[1].Content != "local reply" || remote.Responses[1].Content != "remote reply" || model.outgoingChats["shared-request"] != nil {
		t.Fatalf("local and remote Chat states merged: local=%+v remote=%+v order=%v", local, remote, conversation.ChatOrder)
	}
}

func TestChatReconnectQueriesReceiptBeforeAttaching(t *testing.T) {
	model, connection, flow := disconnectedChatModel(t)
	model.features[protocol.FaceFeatureChatReceipts] = struct{}{}
	model.idSource = sequenceIDSource(t, "stream", "receipt", "refresh")
	snapshot := validSnapshot(flow.ConversationID)
	snapshot.PendingChats = []protocol.ChatSummary{{RequestID: flow.ChatRequestID, StartedAt: time.Now()}}
	runCommand(t, model.applySnapshotResponse(protocol.FaceSnapshot{RequestID: "reconnect-snapshot", Snapshot: snapshot}))
	if got := connection.sent; len(got) != 2 || got[0].Type != protocol.TypeFaceChatStreamGet || got[1].Type != protocol.TypeFaceChatReceiptGet {
		t.Fatalf("reconnect requests = %+v", got)
	}
	query, err := protocol.DecodePayload[protocol.FaceChatReceiptGet](&connection.sent[1])
	if err != nil || query.TargetRequestID != flow.ChatRequestID || query.ConversationID != flow.ConversationID {
		t.Fatalf("receipt query = %+v, %v", query, err)
	}
	runCommand(t, model.applyResult(chatReceiptResponse(t, flow, protocol.FaceChatReceiptActive, 0, nil)))
	if got := connection.sent; len(got) != 3 || got[2].Type != protocol.TypeFaceChat {
		t.Fatalf("active receipt did not attach = %+v", got)
	}
	replay, err := protocol.DecodePayload[protocol.FaceChat](&connection.sent[2])
	want := protocol.FaceChat{RequestID: flow.ChatRequestID, ConversationID: flow.ConversationID,
		Content: flow.Text, SkillReferences: flow.SkillReferences}
	if err != nil || !reflect.DeepEqual(replay, want) {
		t.Fatalf("reattachment changed the original request: %+v, %v", replay, err)
	}
	model.applyAccepted(protocol.FaceAccepted{RequestID: flow.ChatRequestID, ConversationID: flow.ConversationID, Operation: protocol.FaceOperationChat})
	model.applyResult(protocol.FaceResult{
		RequestID: flow.ChatRequestID, ConversationID: flow.ConversationID, Status: protocol.FaceResultSucceeded, Content: "durable reply",
	})
	// 迟到的流查询不能把已确认的命令终态改回进行中。
	model.applyResult(protocol.FaceResult{
		RequestID: "stream", ConversationID: flow.ConversationID, Status: protocol.FaceResultSucceeded,
		Data: resultData(t, protocol.ChatStreamGetResult{TargetRequestID: flow.ChatRequestID,
			Responses: []protocol.ChatStreamResponse{{ResponseIndex: 1, Content: "old stream"}}}),
	})
	chat := model.activeConversation().Chats[flow.ChatRequestID]
	if !chat.Confirmed || chat.Responses[1].Content != "durable reply" || model.outgoingChats[flow.ChatRequestID] != nil || model.hasActiveChat() {
		t.Fatalf("terminal delivery did not settle local state: %+v", chat)
	}
}

func TestChatReconnectTerminalReceiptAfterStreamEnd(t *testing.T) {
	model, connection, flow := disconnectedChatModel(t)
	model.features[protocol.FaceFeatureChatReceipts] = struct{}{}
	model.idSource = sequenceIDSource(t, "receipt", "refresh")
	model.applyStreamEnd(protocol.FaceChatStreamEnd{
		ConversationID: flow.ConversationID, RequestID: flow.ChatRequestID, Status: protocol.FaceResultSucceeded,
	})
	runCommand(t, model.applySnapshotResponse(protocol.FaceSnapshot{RequestID: "reconnect-snapshot", Snapshot: validSnapshot(flow.ConversationID)}))
	result := protocol.FaceResult{ConversationID: flow.ConversationID, RequestID: flow.ChatRequestID, Status: protocol.FaceResultSucceeded, Content: "receipt reply"}
	runCommand(t, model.applyResult(chatReceiptResponse(t, flow, protocol.FaceChatReceiptTerminal, 2, &result)))
	if got := connection.sent; len(got) != 2 || got[0].Type != protocol.TypeFaceChatReceiptGet || got[1].Type != protocol.TypeFaceConversationSnapshot {
		t.Fatalf("terminal receipt reissued Chat: %+v", got)
	}
	chat := model.activeConversation().Chats[flow.ChatRequestID]
	if !chat.Confirmed || chat.Responses[1].Content != "receipt reply" || model.outgoingChats[flow.ChatRequestID] != nil {
		t.Fatalf("receipt did not confirm the original command: %+v", chat)
	}
}

func TestChatReconnectUnconfirmedPreservesInputWithoutReplay(t *testing.T) {
	for _, state := range []protocol.FaceChatReceiptState{"legacy", protocol.FaceChatReceiptUnknown, protocol.FaceChatReceiptInterrupted, protocol.FaceChatReceiptHistoryCommitted, protocol.FaceChatReceiptExpired} {
		t.Run(string(state), func(t *testing.T) {
			model, connection, flow := disconnectedChatModel(t)
			model.idSource = sequenceIDSource(t, "receipt")
			if state != "legacy" {
				model.features[protocol.FaceFeatureChatReceipts] = struct{}{}
			}
			runCommand(t, model.applySnapshotResponse(protocol.FaceSnapshot{RequestID: "reconnect-snapshot", Snapshot: validSnapshot(flow.ConversationID)}))
			if state == "legacy" {
				if len(connection.sent) != 0 {
					t.Fatalf("legacy reconnect issued a request: %+v", connection.sent)
				}
			} else {
				seq := 0
				if state == protocol.FaceChatReceiptHistoryCommitted {
					seq = 2
				}
				runCommand(t, model.applyResult(chatReceiptResponse(t, flow, state, seq, nil)))
				if got := connection.sent; len(got) != 1 || got[0].Type != protocol.TypeFaceChatReceiptGet {
					t.Fatalf("unconfirmed Chat was replayed: %+v", got)
				}
			}
			chat := model.activeConversation().Chats[flow.ChatRequestID]
			if !chat.Unconfirmed || chat.Error == "" || chat.UserText != flow.Text || model.hasActiveChat() {
				t.Fatalf("unconfirmed Chat state = %+v", chat)
			}
			if rendered := model.renderChatContent(model.activeConversation(), 100); !strings.Contains(rendered, chat.Error) || !strings.Contains(rendered, flow.Text) {
				t.Fatalf("unconfirmed Chat or input is hidden: %q", rendered)
			}
		})
	}
}

func TestChatReconnectFailedReceiptKeepsCorrelatedOutgoingChat(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		chatID   string
		accepted bool
	}{
		{name: "before acceptance", chatID: "\x00original-chat"},
		{name: "after acceptance with alias", chatID: "server-chat-id", accepted: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			model, connection, flow := disconnectedChatModel(t)
			model.features[protocol.FaceFeatureChatCorrelation] = struct{}{}
			model.features[protocol.FaceFeatureChatReceipts] = struct{}{}
			model.idSource = sequenceIDSource(t, "receipt", "next-chat")
			conversation := model.activeConversation()
			chat := model.bindOutgoingChat(conversation, flow.ChatRequestID, scenario.chatID)
			chat.Accepted, chat.Sending = scenario.accepted, !scenario.accepted
			runCommand(t, model.applySnapshotResponse(protocol.FaceSnapshot{
				RequestID: "reconnect-snapshot", Snapshot: validSnapshot(flow.ConversationID),
			}))
			runCommand(t, model.applyResult(protocol.FaceResult{
				RequestID: "receipt", ConversationID: flow.ConversationID,
				Status: protocol.FaceResultFailed, ErrorCode: protocol.FaceErrorInternal, Error: "Chat receipt lookup failed",
			}))

			if !chat.Unconfirmed || chat.Error != chatOutcomeUnconfirmed || chat.UserText != flow.Text || model.hasActiveChat() {
				t.Fatalf("the original Chat remained unsettled: %+v", chat)
			}
			if conversation.Chats[flow.ChatRequestID] != nil || model.outgoingChats[flow.ChatRequestID] != flow {
				t.Fatalf("outgoing Chat changed after receipt failure: %+v", conversation.Chats)
			}
			if got := connection.sent; len(got) != 1 || got[0].Type != protocol.TypeFaceChatReceiptGet {
				t.Fatalf("failed receipt unexpectedly reissued the original Chat: %+v", got)
			}
			cmd, err := model.submitChat("send a new message", nil)
			if err != nil {
				t.Fatal(err)
			}
			runCommand(t, cmd)
			if got := connection.sent; len(got) != 2 || got[1].Type != protocol.TypeFaceChat {
				t.Fatalf("could not send a new Chat after receipt failure: %+v", got)
			}
		})
	}
}

func TestChatReconnectClearsRemoteChatThatFinishedOffline(t *testing.T) {
	model, _ := readyModel(t)
	model.activeID = "conversation-1"
	conversation := newConversation(model.activeID)
	model.conversations[model.activeID] = conversation
	ensureChat(conversation, "remote-chat").Accepted = true
	model.pending["reconnect-snapshot"] = pendingRequest{
		Operation: protocol.FaceOperationConversationSnapshot, ConversationID: model.activeID, TargetID: "sync",
	}
	model.applySnapshotResponse(protocol.FaceSnapshot{RequestID: "reconnect-snapshot", Snapshot: validSnapshot(model.activeID)})
	if model.hasActiveChat() || len(conversation.ChatOrder) != 0 {
		t.Fatalf("snapshot left stale remote Chat state: %+v", conversation.Chats)
	}
}

func TestChatCommitUncertaintyRequestsSnapshotForObservers(t *testing.T) {
	model, connection := readyModel(t)
	model.activeID = "conversation-1"
	conversation := newConversation(model.activeID)
	model.conversations[model.activeID] = conversation
	ensureChat(conversation, "remote-chat").Accepted = true
	model.idSource = sequenceIDSource(t, "chat-reconcile")
	runCommand(t, model.applyEvent(protocol.FaceEvent{
		ConversationID: model.activeID, Type: protocol.FaceEventConversationChanged, Source: "chat",
	}))
	if got := connection.sent; len(got) != 1 || got[0].Type != protocol.TypeFaceConversationSnapshot {
		t.Fatalf("Chat reconciliation requests = %+v", got)
	}
	model.applySnapshotResponse(protocol.FaceSnapshot{RequestID: "chat-reconcile", Snapshot: validSnapshot(model.activeID)})
	if model.hasActiveChat() {
		t.Fatal("unconfirmed remote Chat still blocks the composer")
	}
}

func disconnectedChatModel(t *testing.T) (*Model, *fakeConnection, *sendFlow) {
	t.Helper()
	model, connection := readyModel(t)
	model.activeID = "conversation-1"
	conversation := newConversation(model.activeID)
	model.conversations[model.activeID] = conversation
	flow := &sendFlow{ChatRequestID: "original-chat", ConversationID: model.activeID, Text: "keep the original prompt",
		SkillReferences: []protocol.FaceSkillReference{{Name: "example"}}}
	model.outgoingChats[flow.ChatRequestID] = flow
	ensureChat(conversation, flow.ChatRequestID).UserText = flow.Text
	model.pending["reconnect-snapshot"] = pendingRequest{
		Operation: protocol.FaceOperationConversationSnapshot, ConversationID: model.activeID, TargetID: "sync",
	}
	return model, connection, flow
}

func chatReceiptResponse(t *testing.T, flow *sendFlow, state protocol.FaceChatReceiptState, seq int, result *protocol.FaceResult) protocol.FaceResult {
	t.Helper()
	return protocol.FaceResult{
		RequestID: "receipt", ConversationID: flow.ConversationID, Status: protocol.FaceResultSucceeded,
		Data: resultData(t, protocol.ChatReceiptGetResult{TargetRequestID: flow.ChatRequestID, State: state, HistorySeq: seq, Result: result}),
	}
}
