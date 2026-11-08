package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestCtrlCClearsRestoresAndDoubleExitsOnlyWhenIdle(t *testing.T) {
	model, _ := readyModel(t)
	model.composer.SetValue("draft")
	_, command := model.handleCtrlC()
	if command != nil || model.composer.Value() != "" || !model.clearUndo || model.status != "Input cleared" {
		t.Fatalf("clear state = value=%q undo=%t status=%q", model.composer.Value(), model.clearUndo, model.status)
	}
	model.restoreClearedDraft()
	if model.composer.Value() != "draft" || model.clearUndo {
		t.Fatalf("undo state = value=%q undo=%t", model.composer.Value(), model.clearUndo)
	}
	model.clearComposer()
	_, first := model.handleCtrlC()
	if first == nil || model.exitArmedUntil.IsZero() {
		t.Fatal("first idle Ctrl+C did not arm exit")
	}
	_, second := model.handleCtrlC()
	if second == nil {
		t.Fatal("second idle Ctrl+C did not exit")
	}
	if _, ok := second().(tea.QuitMsg); !ok {
		t.Fatalf("second Ctrl+C command = %T", second())
	}
}

func TestRunningChatCtrlCNeverArmsExitAndEscIsLayered(t *testing.T) {
	model, connection := readyModel(t)
	model.activeID = "conversation-1"
	model.localDraft = nil
	conversation := newConversation(model.activeID)
	conversation.Chats["chat-1"] = &chatState{RequestID: "chat-1"}
	model.conversations[model.activeID] = conversation
	model.idSource = sequenceIDSource(t, "cancel-1")

	_, command := model.handleCtrlC()
	if command != nil || !model.exitArmedUntil.IsZero() || model.status != "Press Esc to interrupt" {
		t.Fatalf("running Ctrl+C state = armed=%v status=%q", model.exitArmedUntil, model.status)
	}
	model.completion = []Completion{{Label: "candidate"}}
	model.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if len(model.completion) != 0 || len(connection.sent) != 0 {
		t.Fatal("Esc did not close completion before cancelling Chat")
	}
	model.focus = focusChat
	model.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if model.focus != focusComposer || len(connection.sent) != 0 {
		t.Fatal("Esc did not leave Timeline before cancelling Chat")
	}
	_, command = model.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	runCommand(t, command)
	if len(connection.sent) != 1 || connection.sent[0].Type != protocol.TypeFaceChatCancel || model.status != "Cancelling..." {
		t.Fatalf("Chat cancel = sent=%#v status=%q", connection.sent, model.status)
	}
}

func TestHandCyclingPreservesState(t *testing.T) {
	model, _ := readyModel(t)
	model.newDraftConversation()
	model.hands["b"] = protocol.HandSummary{HandID: "b", Hostname: "zeta", Connected: true}
	model.hands["a"] = protocol.HandSummary{HandID: "a", Hostname: "alpha", Connected: true}
	if _, err := model.cycleHand(1); err != nil || model.localDraft.Summary.ActiveHand != "a" {
		t.Fatalf("Hand cycle = active=%q err=%v", model.localDraft.Summary.ActiveHand, err)
	}
	model.localDraft.Chats["running"] = &chatState{RequestID: "running"}
	if _, err := model.cycleHand(1); err == nil || !strings.Contains(err.Error(), "running") || model.localDraft.Summary.ActiveHand != "a" {
		t.Fatalf("running Hand cycle = active=%q err=%v", model.localDraft.Summary.ActiveHand, err)
	}
}

func TestCtrlPOpensConversationPicker(t *testing.T) {
	model, _ := readyModel(t)
	model.handleKey(tea.KeyMsg{Type: tea.KeyCtrlP})
	if model.overlay != overlayConversations || model.focus != focusOverlay || model.selectedOverlay != 0 {
		t.Fatalf("conversation picker state = overlay=%v focus=%v selected=%d", model.overlay, model.focus, model.selectedOverlay)
	}
}

func TestTabRoutesToHandCycleWithoutStealingCompletion(t *testing.T) {
	model, _ := readyModel(t)
	model.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if model.status != "No online Hands" {
		t.Fatalf("empty Hand cycle status = %q", model.status)
	}

	model.hands["hand-1"] = protocol.HandSummary{HandID: "hand-1", Hostname: "alpha", Connected: true}

	model.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if model.localDraft.Summary.ActiveHand != "hand-1" {
		t.Fatalf("Tab did not select the online Hand: %q", model.localDraft.Summary.ActiveHand)
	}

	model.composer.SetValue("/")
	model.completion = []Completion{{Kind: completionCommand, Insert: "/help", TokenStart: 0, TokenEnd: 1}}
	model.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if model.composer.Value() != "/help" || len(model.completion) != 0 {
		t.Fatalf("Tab stole completion: value=%q completion=%d", model.composer.Value(), len(model.completion))
	}
}
