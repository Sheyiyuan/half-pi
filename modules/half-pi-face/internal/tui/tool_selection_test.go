package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestToolRenderingIsSortedCollapsedAndUsesTypedBlocks(t *testing.T) {
	conversation := newConversation("conversation-1")
	tool := &toolActivity{Tool: "edit_file", Complete: true, Success: true, Args: &protocol.ToolArgsView{Fields: map[string]protocol.ToolFieldView{
		"d": {State: protocol.ToolDisplayHide},
		"c": {State: protocol.ToolDisplayPreview, Preview: "preview"},
		"b": {State: protocol.ToolDisplayMask},
		"a": {State: protocol.ToolDisplayShow, Value: map[string]any{"key": "value"}},
	}}}
	model, _ := readyModel(t)
	collapsed := ansi.Strip(model.renderTool(conversation, tool, "chat:1"))
	if !strings.Contains(collapsed, "a: {key=value}") || !strings.Contains(collapsed, "b: masked") || !strings.Contains(collapsed, "+2 fields") || strings.Contains(collapsed, `{"key":"value"}`) {
		t.Fatalf("collapsed tool = %q", collapsed)
	}
	conversation.ExpandedTool = "chat:1"
	fileList := `[{"path":"src/app.go","name":"app.go","size":42}]`
	tool.Result = &protocol.ToolOutputView{Blocks: []protocol.ToolResultBlock{
		{Kind: protocol.ToolResultBlockDiff, Title: "app.go", Content: "--- app.go\n+++ app.go\n-old\n+new\n"},
		{Kind: protocol.ToolResultBlockFileList, Content: fileList},
	}}
	expanded := ansi.Strip(model.renderTool(conversation, tool, "chat:1"))
	for _, fragment := range []string{"-old", "+new", "src/app.go  42 B", "c: preview: preview", "d: hidden"} {
		if !strings.Contains(expanded, fragment) {
			t.Errorf("expanded tool omitted %q: %q", fragment, expanded)
		}
	}
	if strings.Contains(expanded, `{"path"`) {
		t.Fatalf("expanded tool exposed file-list JSON: %q", expanded)
	}
}

func TestSelectionCopiesExactTextAndKeepsSelectionOnFailure(t *testing.T) {
	model, _ := readyModel(t)
	selection := &textSelection{
		Panel: selectionTimeline, Anchor: selectionPoint{X: 1, Y: 0}, Cursor: selectionPoint{X: 2, Y: 1},
		Lines: []string{"abcd", "efgh"},
	}
	model.selection = selection
	var copied string
	model.clipboardWrite = func(value string) error { copied = value; return nil }
	model.copySelection()
	if copied != "bcd\nefg" || model.selection != selection {
		t.Fatalf("copied = %q selection=%p", copied, model.selection)
	}
	model.clipboardWrite = func(string) error { return errors.New("clipboard unavailable") }
	model.copySelection()
	if !strings.Contains(model.status, "Clipboard copy failed") || model.selection != selection {
		t.Fatalf("copy failure = status=%q selection=%p", model.status, model.selection)
	}

	model.selection = &textSelection{
		Panel: selectionTimeline, Anchor: selectionPoint{}, Cursor: selectionPoint{X: maxClipboardBytes, Y: 0},
		Lines: []string{strings.Repeat("x", maxClipboardBytes+1)},
	}
	called := false
	model.clipboardWrite = func(string) error { called = true; return nil }
	model.copySelection()
	if called || !strings.Contains(model.status, "1 MiB") || model.selection == nil {
		t.Fatalf("oversized copy = called=%t status=%q", called, model.status)
	}
}

func TestCompletionsAreVisibleInEveryResponsiveMode(t *testing.T) {
	model, _ := readyModel(t)
	model.completion = []Completion{{Label: "visible-candidate", Description: "directory"}}
	for _, size := range [][2]int{{160, 45}, {120, 30}, {80, 24}, {50, 16}} {
		model.resize(size[0], size[1])
		view := ansi.Strip(model.View())
		if !strings.Contains(view, "visible-candidate") {
			t.Errorf("completion missing at %dx%d", size[0], size[1])
		}
	}
}
