package tui

import (
	"sort"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type historicalTool struct {
	requestID string
	createdAt time.Time
	activity  toolActivity
}

func (m *Model) installSnapshotHistory(conversation *conversationState, snapshot protocol.ConversationSnapshot) {
	reset := conversation.HistoryGeneration != m.generation || conversation.HistoryDetailMode != m.detailMode
	conversation.HistoryGeneration = m.generation
	conversation.HistoryDetailMode = m.detailMode
	firstSeq := 0
	messageOverlap := false
	if len(snapshot.Messages) != 0 {
		firstSeq = snapshot.Messages[0].Seq
		_, messageOverlap = conversation.Messages[firstSeq]
	}
	if reset || !messageOverlap {
		clear(conversation.Messages)
		clear(conversation.RenderedMessages)
	}
	keepMessageCursor := false
	if !reset && messageOverlap {
		for seq := range conversation.Messages {
			if seq < firstSeq {
				keepMessageCursor = true
				break
			}
		}
	}
	for _, message := range snapshot.Messages {
		conversation.mergeHistoryMessage(message)
		if message.RequestID != "" && message.Role == "assistant" {
			if chat := conversation.Chats[message.RequestID]; chat != nil && chat.Terminal && !chat.Unconfirmed && !m.hasOutgoingChat(conversation.Summary.ConversationID, message.RequestID) {
				delete(conversation.Chats, message.RequestID)
			}
		}
	}
	if !keepMessageCursor {
		conversation.NextBeforeSeq = firstSeq
		conversation.HasMore = firstSeq > 1
		if snapshot.History != nil {
			conversation.NextBeforeSeq = snapshot.History.NextBeforeSeq
			conversation.HasMore = conversation.NextBeforeSeq != 0
		}
	}
	m.refreshInputHistory(conversation)

	keepToolCursor := false
	if !reset && len(snapshot.ToolHistory) != 0 {
		first := snapshot.ToolHistory[0]
		if _, overlap := conversation.ToolHistory[historyToolKey(first)]; overlap {
			for _, tool := range conversation.ToolHistory {
				if historyToolBefore(tool, first.CreatedAt, first.Ordinal, first.RequestID) {
					keepToolCursor = true
					break
				}
			}
		} else {
			clear(conversation.ToolHistory)
		}
	} else {
		clear(conversation.ToolHistory)
	}
	m.mergeToolHistory(conversation, snapshot.ToolHistory)
	if !keepToolCursor {
		conversation.ToolNextCursor = ""
		if snapshot.History != nil {
			conversation.ToolNextCursor = snapshot.History.ToolNextCursor
		}
	}
}

func (c *conversationState) mergeHistoryMessage(message protocol.FaceMessage) {
	if message.Role == "tool" {
		message.Content = protocol.FaceToolHistorySummary
	}
	message.Content = sanitizeRemoteText(message.Content)
	c.Messages[message.Seq] = message
}

func (m *Model) refreshInputHistory(conversation *conversationState) {
	var entries []string
	for _, message := range conversation.sortedMessages() {
		if message.Role == "user" {
			entries = append(entries, message.Content)
		}
	}
	conversation.History.replace(entries)
	for _, flow := range m.outgoingChats {
		if flow.ConversationID == conversation.Summary.ConversationID {
			conversation.History.add(flow.Text)
		}
	}
}

func (m *Model) installMessagePage(conversationID string, data protocol.ConversationMessagesResult) {
	conversation := m.conversations[conversationID]
	if conversation == nil {
		return
	}
	for _, message := range data.Messages {
		conversation.mergeHistoryMessage(message)
	}
	conversation.HasMore = data.HasMore
	conversation.NextBeforeSeq = data.NextBeforeSeq
	conversation.Paging = false
	m.refreshInputHistory(conversation)
}

func (m *Model) installToolHistoryPage(conversationID string, data protocol.ConversationToolHistoryResult) {
	conversation := m.conversations[conversationID]
	if conversation == nil {
		return
	}
	m.mergeToolHistory(conversation, data.ToolHistory)
	conversation.ToolNextCursor = data.NextCursor
	conversation.ToolPaging = false
}

func (m *Model) mergeToolHistory(conversation *conversationState, records []protocol.ToolHistoryProjection) {
	for _, record := range records {
		key := historyToolKey(record)
		args, result := record.Args, record.Result
		if m.detailMode != protocol.FaceDetailModeTransparent || record.DetailMode != protocol.FaceDetailModeTransparent {
			args, result = nil, nil
		}
		conversation.ToolHistory[key] = historicalTool{
			requestID: record.RequestID, createdAt: record.CreatedAt,
			activity: toolActivity{
				Key: key, Ordinal: record.Ordinal, Tool: sanitizeRemoteText(record.Tool), ArgsDigest: record.ArgsDigest,
				Args: args, Result: result, Success: record.Success, Complete: record.Complete,
			},
		}
	}
}

func historyToolKey(record protocol.ToolHistoryProjection) string {
	return record.RequestID + ":" + protocolInt64(record.Ordinal)
}

func historyToolBefore(a historicalTool, createdAt time.Time, ordinal int64, requestID string) bool {
	if !a.createdAt.Equal(createdAt) {
		return a.createdAt.Before(createdAt)
	}
	if a.activity.Ordinal != ordinal {
		return a.activity.Ordinal < ordinal
	}
	return a.requestID < requestID
}

func (c *conversationState) sortedToolHistory() []historicalTool {
	tools := make([]historicalTool, 0, len(c.ToolHistory))
	for _, tool := range c.ToolHistory {
		tools = append(tools, tool)
	}
	sort.Slice(tools, func(i, j int) bool {
		return historyToolBefore(tools[i], tools[j].createdAt, tools[j].activity.Ordinal, tools[j].requestID)
	})
	return tools
}

func (m *Model) clearHistoryDetails() {
	if m.selection != nil && m.selection.Panel == selectionTimeline {
		m.selection = nil
	}
	for _, conversation := range m.conversations {
		for key, tool := range conversation.ToolHistory {
			tool.activity.Args, tool.activity.Result = nil, nil
			conversation.ToolHistory[key] = tool
		}
		for _, chat := range conversation.Chats {
			for index := range chat.Tools {
				tool := &chat.Tools[index]
				tool.Args, tool.Result, tool.Progress = nil, nil, ""
			}
		}
		conversation.ToolNextCursor = ""
		conversation.ToolPaging = false
	}
}

func (m *Model) stopHistoryPaging(pending pendingRequest) {
	if conversation := m.conversations[pending.ConversationID]; conversation != nil {
		switch pending.Operation {
		case protocol.FaceOperationConversationMessages:
			conversation.Paging = false
		case protocol.FaceOperationConversationToolHistory:
			conversation.ToolPaging = false
		}
	}
}
