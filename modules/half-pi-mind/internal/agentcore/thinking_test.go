package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestThinkingContinuationKeepsFullCurrentTurnAndBoundsHistory(t *testing.T) {
	db, sessionID := newContextTestStore(t)
	tool := executor.Tool{
		Name: "thinking_fixture",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			return &executor.ToolResult{Success: true, Output: "result"}
		},
	}
	full := strings.Repeat("思", protocol.MaxFaceReasoningBytes/3+20)
	step := 0
	provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		step++
		switch step {
		case 1:
			return &llm.LLMResponse{ReasoningContent: full, ReasoningSignature: "signature",
				ToolCalls: []llm.ToolCall{{ID: "thinking-tool", Name: tool.Name, Args: "{}"}}}, nil
		case 2:
			assistant := req.Messages[len(req.Messages)-2]
			if assistant.ReasoningContent != full || assistant.ReasoningSignature != "signature" {
				t.Fatal("same-turn request lost full reasoning or signature")
			}
		case 3:
			for _, msg := range req.Messages {
				if msg.ReasoningContent != "" || msg.ReasoningSignature != "" {
					t.Fatal("provider received reasoning from an older turn")
				}
			}
		default:
			t.Fatalf("unexpected model request %d", step)
		}
		return &llm.LLMResponse{Content: "done"}, nil
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat(t.Context(), "call the tool"); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat(t.Context(), "next turn"); err != nil {
		t.Fatal(err)
	}
	messages, err := db.GetMessages(sessionID)
	if err != nil || len(messages) != 6 {
		t.Fatalf("messages = %d, %v", len(messages), err)
	}
	got := messages[1].ReasoningContent
	if !utf8.ValidString(got) || len(got) != protocol.MaxFaceReasoningBytes/3*3 || !strings.HasPrefix(full, got) {
		t.Fatalf("stored thinking has %d bytes", len(got))
	}
	req, err := core.CompactContextRequest(t.Context(), messages, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range req.Messages {
		if msg.ReasoningContent != "" || msg.ReasoningSignature != "" {
			t.Fatal("Compact received reasoning")
		}
	}
}
