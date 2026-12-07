package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestHistoryUsesSeparateCursorsAndDropsDetailsAfterDowngrade(t *testing.T) {
	model, connection := readyModel(t)
	const conversationID = "history-conversation"
	model.activeID, model.localDraft = conversationID, nil
	model.detailMode = protocol.FaceDetailModeTransparent
	model.features[protocol.FaceFeatureHistoryPaging] = struct{}{}
	model.idSource = sequenceIDSource(t, "messages-older", "tools-older")
	recordTime := time.UnixMilli(1)
	withDetails := protocol.ToolHistoryProjection{
		RequestID: "call", Tool: "read_file", Ordinal: 2, DetailMode: protocol.FaceDetailModeTransparent,
		Result: &protocol.ToolOutputView{Stdout: "projected history"}, Complete: true, CreatedAt: recordTime,
	}
	snapshot := validSnapshot(conversationID)
	snapshot.History = &protocol.ConversationHistoryWindow{NextBeforeSeq: 5, ToolNextCursor: "tools-before"}
	snapshot.Messages = []protocol.FaceMessage{{Seq: 5, Role: "tool", Content: "unredacted legacy message", CreatedAt: recordTime}}
	snapshot.ToolHistory = []protocol.ToolHistoryProjection{withDetails}
	model.installSnapshot(snapshot)
	conversation := model.conversations[conversationID]
	runCommand(t, model.maybePageHistory())
	if len(connection.sent) != 2 {
		t.Fatalf("page commands sent = %d", len(connection.sent))
	}
	for _, request := range connection.sent {
		switch request.Type {
		case protocol.TypeFaceConversationMessages:
			page, err := protocol.DecodePayload[protocol.FaceConversationMessages](&request)
			if err != nil || page.BeforeSeq != 5 || page.ConversationID != conversationID {
				t.Fatalf("message page request = %+v, %v", page, err)
			}
		case protocol.TypeFaceConversationToolHistory:
			page, err := protocol.DecodePayload[protocol.FaceConversationToolHistory](&request)
			if err != nil || page.Cursor != "tools-before" || page.ConversationID != conversationID {
				t.Fatalf("tool page request = %+v, %v", page, err)
			}
		default:
			t.Fatalf("unexpected page type %q", request.Type)
		}
	}
	older := withDetails
	older.Ordinal = 1
	model.installToolHistoryPage(conversationID, protocol.ConversationToolHistoryResult{ToolHistory: []protocol.ToolHistoryProjection{older}, NextCursor: "tool-end"})
	model.installSnapshot(snapshot)
	if conversation.ToolNextCursor != "tool-end" || conversation.NextBeforeSeq != 5 || len(conversation.ToolHistory) != 2 {
		t.Fatalf("snapshot did not preserve earlier pages: tool cursor=%q, message cursor=%d, tool count=%d",
			conversation.ToolNextCursor, conversation.NextBeforeSeq, len(conversation.ToolHistory))
	}
	if strings.Contains(conversation.Messages[5].Content, "unredacted") {
		t.Fatal("legacy raw tool output was retained in the timeline")
	}
	if conversation.ToolHistory[historyToolKey(older)].activity.Result == nil {
		t.Fatal("transparent history lost its projected result")
	}
	model.selection = &textSelection{Panel: selectionTimeline, Lines: []string{"projected history"}}
	model.installCapabilities(protocol.FaceCapabilitiesResult{
		Identity: protocol.FaceIdentity{Profile: protocol.FaceProfileObserver, Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead}},
	})
	if model.selection != nil || conversation.ToolNextCursor != "" {
		t.Fatal("permission downgrade left a tool selection or a stale page cursor")
	}
	for _, tool := range conversation.ToolHistory {
		if tool.activity.Args != nil || tool.activity.Result != nil {
			t.Fatalf("tool retained details after downgrade: %+v", tool.activity)
		}
	}
	model.mergeToolHistory(conversation, snapshot.ToolHistory)
	if conversation.ToolHistory[historyToolKey(withDetails)].activity.Result != nil {
		t.Fatal("an old transparent projection restored details in summary mode")
	}
}
