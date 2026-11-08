package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func renderTimelineModel(t *testing.T, expanded bool) (*Model, *conversationState, string) {
	t.Helper()
	model, _ := readyModel(t)
	conversation := newConversation("conversation-1")
	conversation.Chats["chat-1"] = &chatState{
		RequestID: "chat-1", UserText: "do it", Accepted: true, Terminal: true,
		Responses: map[int]*responseState{}, Tools: []toolActivity{{
			Tool: "edit_file", Complete: true, Success: true,
			Args: &protocol.ToolArgsView{Fields: map[string]protocol.ToolFieldView{
				"path": {State: protocol.ToolDisplayShow, Value: "a.go"},
			}},
		}},
	}
	conversation.ChatOrder = []string{"chat-1"}
	if expanded {
		conversation.ExpandedTool = "chat-1:1"
	}
	model.activeID = "conversation-1"
	model.localDraft = nil
	model.conversations[model.activeID] = conversation
	return model, conversation, model.renderChatContent(conversation, 60)
}

func TestToolRowLinesMatchRenderedTimeline(t *testing.T) {
	model, conversation, content := renderTimelineModel(t, true)
	if len(model.toolRows) != 1 {
		t.Fatalf("tool rows = %+v", model.toolRows)
	}
	line := model.toolRows[0].Line
	lines := strings.Split(content, "\n")
	if line < 0 || line >= len(lines) || !strings.Contains(ansi.Strip(lines[line]), "edit_file") {
		t.Fatalf("tool row line %d does not point at the tool header: %q", line, ansi.Strip(strings.Join(lines, "\n")))
	}
	if conversation.ExpandedTool != "chat-1:1" {
		t.Fatalf("expanded tool = %q", conversation.ExpandedTool)
	}
	if model.toolRows[0].ArgsStart < 0 || model.toolRows[0].ArgsStart >= len(lines) ||
		!strings.Contains(ansi.Strip(lines[model.toolRows[0].ArgsStart]), "[arguments ") {
		t.Fatalf("args viewport line %d does not point at the arguments header", model.toolRows[0].ArgsStart)
	}
}

func TestConversationSwitchInvalidatesTransientInteractionState(t *testing.T) {
	model, _ := readyModel(t)
	model.conversations["a"] = newConversation("a")
	model.conversations["b"] = newConversation("b")
	model.conversationOrder = []string{"a", "b"}
	model.activeID = "a"
	model.localDraft = nil
	model.clearedDraft = "previous draft"
	model.clearUndo = true
	model.selection = &textSelection{Panel: selectionTimeline}
	model.exitArmedUntil = time.Now().Add(time.Second)
	model.modal = &approvalModal{}

	if _, err := model.openConversation("b"); err != nil {
		t.Fatal(err)
	}
	if model.activeID != "b" {
		t.Fatalf("active conversation = %q", model.activeID)
	}
	if model.clearUndo || model.clearedDraft != "" {
		t.Fatal("Ctrl+Z undo survived a conversation switch")
	}
	if model.selection != nil || model.modal != nil {
		t.Fatal("selection or approval modal survived a conversation switch")
	}
	if !model.exitArmedUntil.IsZero() {
		t.Fatal("exit arm survived a conversation switch")
	}
}

func TestUnsafePathCandidatesAreNotInstalled(t *testing.T) {
	model, _ := readyModel(t)
	query := completionQuery{Kind: completionPath, Serial: 1, TokenStart: 0, TokenEnd: 1}
	model.completionQuery = query
	model.installPathCompletionResult(query, protocol.PathCompleteResult{
		HandID: "hand-1",
		Candidates: []protocol.PathCandidate{
			{Path: "safe.txt", Name: "safe.txt"},
			{Path: "evil\x1b[31m", Name: "evil\x1b[31m"},
			{Path: "break\nline", Name: "break\nline"},
		},
	})
	if len(model.completion) != 1 || model.completion[0].Label != "safe.txt" {
		t.Fatalf("installed completions = %+v", model.completion)
	}
}

func TestDraftSkillListUsesDraftID(t *testing.T) {
	model, connection := readyModel(t)
	model.newDraftConversation()
	model.idSource = sequenceIDSource(t, "skill-request")
	cmd, err := model.requestSkillList(completionQuery{Kind: completionSkill, Prefix: "go"})
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, cmd)
	if len(connection.sent) != 1 || connection.sent[0].Type != protocol.TypeFaceSkillList {
		t.Fatalf("sent envelopes = %#v", connection.sent)
	}
	request, err := protocol.DecodePayload[protocol.FaceSkillList](&connection.sent[0])
	if err != nil {
		t.Fatal(err)
	}
	if request.ConversationID != "" || request.DraftID != model.draftID || request.Prefix != "go" {
		t.Fatalf("draft Skill list request = %+v", request)
	}
}

func TestManualSkillReferenceIsResolvedByMind(t *testing.T) {
	model, _ := readyModel(t)
	model.activeID = "conversation-1"
	model.localDraft = nil
	model.conversations[model.activeID] = newConversation(model.activeID)

	_, skills, err := model.collectChatReferences("use $manual-skill")
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 1 || skills[0].Name != "manual-skill" || skills[0].Revision != 0 || skills[0].Digest != "" {
		t.Fatalf("manual Skill reference = %+v", skills)
	}
}
