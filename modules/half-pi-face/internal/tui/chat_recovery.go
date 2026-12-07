package tui

import (
	"fmt"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const chatOutcomeUnconfirmed = "Chat outcome is unconfirmed. Review the conversation before sending again."

func (chat *chatState) active() bool {
	return !chat.Terminal && !chat.Unconfirmed
}

func markChatUnconfirmed(conversation *conversationState, requestID, message string) {
	if conversation == nil {
		return
	}
	chat := ensureChat(conversation, requestID)
	chat.Unconfirmed, chat.Sending, chat.Recovering = true, false, false
	chat.Error = message
}

func (m *Model) installPendingChats(conversation *conversationState, pending []protocol.ChatSummary) {
	active := make(map[string]struct{}, len(pending))
	for _, summary := range pending {
		active[summary.RequestID] = struct{}{}
		chat := ensureChat(conversation, summary.RequestID)
		chat.Accepted, chat.Sending = true, false
	}
	for id, chat := range conversation.Chats {
		if _, ok := active[id]; !ok && chat.active() && m.outgoingChats[id] == nil {
			delete(conversation.Chats, id)
		}
	}
	conversation.ChatOrder = slices.DeleteFunc(conversation.ChatOrder, func(id string) bool {
		return conversation.Chats[id] == nil
	})
}

func (m *Model) queryOutgoingChatReceipts(conversationID string) []tea.Cmd {
	conversation := m.conversations[conversationID]
	var commands []tea.Cmd
	for id, flow := range m.outgoingChats {
		if flow.ConversationID != conversationID || m.chatReceiptRequestPending(conversationID, id) {
			continue
		}
		chat := ensureChat(conversation, id)
		chat.UserText = flow.Text
		if !m.hasFeature(protocol.FaceFeatureChatReceipts) || !m.hasScope(protocol.FaceScopeChat) {
			markChatUnconfirmed(conversation, id, chatOutcomeUnconfirmed)
			continue
		}
		requestID, err := m.nextRequestID()
		if err == nil {
			var cmd tea.Cmd
			cmd, err = m.sendRequest(requestID, protocol.TypeFaceChatReceiptGet, protocol.FaceChatReceiptGet{
				RequestID: requestID, ConversationID: conversationID, TargetRequestID: id,
			}, pendingRequest{Operation: protocol.FaceOperationChatReceiptGet, ConversationID: conversationID, TargetID: id})
			if err == nil {
				commands = append(commands, cmd)
			}
		}
		if err != nil {
			markChatUnconfirmed(conversation, id, chatOutcomeUnconfirmed)
		}
	}
	return commands
}

func (m *Model) chatReceiptRequestPending(conversationID, targetID string) bool {
	if pending, ok := m.pending[targetID]; ok && pending.Operation == protocol.FaceOperationChat {
		return true
	}
	for _, pending := range m.pending {
		if pending.Operation == protocol.FaceOperationChatReceiptGet && pending.ConversationID == conversationID && pending.TargetID == targetID {
			return true
		}
	}
	return false
}

func (m *Model) applyChatReceipt(pending pendingRequest, receipt protocol.ChatReceiptGetResult) tea.Cmd {
	if receipt.TargetRequestID != pending.TargetID || receipt.Result != nil && receipt.Result.ConversationID != pending.ConversationID {
		return m.disconnect(fmt.Errorf("Mind sent an uncorrelated Chat receipt"))
	}
	flow := m.outgoingChats[pending.TargetID]
	conversation := m.conversations[pending.ConversationID]
	if flow == nil || conversation == nil {
		return nil
	}
	switch receipt.State {
	case protocol.FaceChatReceiptActive:
		cmd, err := m.sendChat(flow)
		if err == nil {
			chat := ensureChat(conversation, pending.TargetID)
			chat.Accepted, chat.Unconfirmed, chat.Error = true, false, ""
			m.refreshViewport(false)
			return cmd
		}
	case protocol.FaceChatReceiptTerminal:
		return m.finishChat(pending.ConversationID, *receipt.Result)
	case protocol.FaceChatReceiptHistoryCommitted:
		markChatUnconfirmed(conversation, pending.TargetID,
			fmt.Sprintf("Chat wrote message %d. The command outcome is unconfirmed.", receipt.HistorySeq))
		m.refreshViewport(false)
		return nil
	case protocol.FaceChatReceiptExpired:
		markChatUnconfirmed(conversation, pending.TargetID, "Chat receipt expired. Review the conversation before sending again.")
		m.refreshViewport(false)
		return nil
	}
	markChatUnconfirmed(conversation, pending.TargetID, chatOutcomeUnconfirmed)
	m.refreshViewport(false)
	return nil
}
