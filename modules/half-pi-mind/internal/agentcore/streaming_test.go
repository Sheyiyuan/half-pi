package agentcore

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestChatStreamsMultipleResponsesAndPersistsCompletedBatches(t *testing.T) {
	provider := llm.NewScriptedProvider(
		llm.ScriptedStep{
			Response: llm.LLMResponse{Content: "checking", ToolCalls: []llm.ToolCall{{ID: "call-1", Name: "read", Args: `{}`}}},
			Deltas:   []string{"check", "ing"},
		},
		llm.ScriptedStep{Response: llm.LLMResponse{Content: "done"}, Deltas: []string{"do", "ne"}},
	)
	db, err := store.New(filepath.Join(t.TempDir(), "stream.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, _ := db.UpsertGroup(t.TempDir())
	if err := db.CreateSession(group.ID, "stream-session"); err != nil {
		t.Fatal(err)
	}
	core, _ := New(provider, &stubExecutor{})
	if err := core.SetStore(db, "stream-session"); err != nil {
		t.Fatal(err)
	}
	var lifecycle []string
	ctx := requestctx.WithRequestID(context.Background(), "request-stream")
	transport := ChatTransport{
		TextDelta: func(delta ChatTextDelta) error {
			lifecycle = append(lifecycle, "delta:"+delta.Delta)
			return nil
		},
		ResponseCompleted: func(response ChatResponse) error {
			lifecycle = append(lifecycle, "response")
			return nil
		},
		ToolCalled:    func(ChatToolCall) { lifecycle = append(lifecycle, "tool-called") },
		ToolCompleted: func(ChatToolResult) { lifecycle = append(lifecycle, "tool-completed") },
	}
	reply, err := core.ChatWithTransport(ctx, "start", transport)
	if err != nil || reply != "done" {
		t.Fatalf("reply = %q, err = %v", reply, err)
	}
	want := []string{"delta:check", "delta:ing", "response", "tool-called", "tool-completed", "delta:do", "delta:ne", "response"}
	if !reflect.DeepEqual(lifecycle, want) {
		t.Fatalf("lifecycle = %#v, want %#v", lifecycle, want)
	}
	messages, err := db.GetMessages("stream-session")
	if err != nil || len(messages) != 4 {
		t.Fatalf("messages = %#v, err = %v", messages, err)
	}
	for _, message := range messages {
		if message.RequestID != "request-stream" {
			t.Fatalf("message request binding = %#v", messages)
		}
	}
	if messages[1].Content != "checking" || messages[2].Role != "tool" || messages[3].Content != "done" {
		t.Fatalf("persisted batches = %#v", messages)
	}
	if messages[2].CompactProjection == "" {
		t.Fatalf("tool result has no compact projection: %#v", messages[2])
	}
}

func TestChatDoesNotCompleteOrPersistPartialProviderResponse(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "provider error", err: errors.New("provider failed")},
		{name: "context cancelled", err: context.Canceled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := &partialFailureProvider{err: test.err}
			db, err := store.New(filepath.Join(t.TempDir(), "partial.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			group, _ := db.UpsertGroup(t.TempDir())
			_ = db.CreateSession(group.ID, "partial-session")
			core, _ := New(provider, &stubExecutor{})
			_ = core.SetStore(db, "partial-session")
			var deltas []string
			completed := false
			ctx := requestctx.WithRequestID(context.Background(), "partial-request")
			transport := ChatTransport{
				TextDelta: func(delta ChatTextDelta) error {
					deltas = append(deltas, delta.Delta)
					return nil
				},
				ResponseCompleted: func(ChatResponse) error {
					completed = true
					return nil
				},
			}
			if _, err := core.ChatWithTransport(ctx, "hello", transport); !errors.Is(err, test.err) {
				t.Fatalf("Chat error = %v, want %v", err, test.err)
			}
			if !reflect.DeepEqual(deltas, []string{"partial"}) || completed {
				t.Fatalf("partial lifecycle = deltas %v completed %t", deltas, completed)
			}
			messages, _ := db.GetMessages("partial-session")
			if errors.Is(test.err, context.Canceled) {
				if len(messages) != 2 || messages[0].Role != "user" || messages[1].Role != "assistant" ||
					messages[1].Content != "partial" || !messages[1].Aborted {
					t.Fatalf("cancelled partial assistant response was not retained properly: %#v", messages)
				}
			} else if len(messages) != 1 || messages[0].Role != "user" {
				t.Fatalf("partial assistant response was persisted on provider error: %#v", messages)
			}
		})
	}
}

type partialFailureProvider struct {
	err error
}

func (p *partialFailureProvider) Chat(context.Context, *llm.LLMRequest) (*llm.LLMResponse, error) {
	return nil, p.err
}

func (p *partialFailureProvider) ChatStream(_ context.Context, _ *llm.LLMRequest, onDelta llm.TextDeltaFunc) (*llm.LLMResponse, error) {
	_ = onDelta("partial")
	return nil, p.err
}

func TestChatFailsOnEmptyLengthTruncatedResponse(t *testing.T) {
	for _, content := range []string{"", "   \n\t "} {
		provider := llm.NewScriptedProvider(llm.ScriptedStep{
			Response: llm.LLMResponse{
				ReasoningContent: "long reasoning that exhausted max_tokens",
				Content:          content,
				FinishReason:     "length",
				Usage:            llm.Usage{InputTokens: 100, OutputTokens: 8192},
			},
		})
		db, err := store.New(filepath.Join(t.TempDir(), "truncated.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		group, _ := db.UpsertGroup(t.TempDir())
		if err := db.CreateSession(group.ID, "trunc-session"); err != nil {
			t.Fatal(err)
		}
		core, _ := New(provider, &stubExecutor{})
		if err := core.SetStore(db, "trunc-session"); err != nil {
			t.Fatal(err)
		}
		completed := false
		reply, err := core.ChatWithTransport(context.Background(), "solve complex problem", ChatTransport{
			ResponseCompleted: func(ChatResponse) error {
				completed = true
				return nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "max_tokens") {
			t.Fatalf("content=%q: reply=%q err=%v, want max_tokens error", content, reply, err)
		}
		if completed {
			t.Fatalf("content=%q: ResponseCompleted called for failed length truncation", content)
		}
		messages, err := db.GetMessages("trunc-session")
		if err != nil || len(messages) != 1 || messages[0].Role != "user" {
			t.Fatalf("content=%q: empty assistant message was persisted: %#v, err=%v", content, messages, err)
		}
	}
}

func TestChatKeepsPartialContentOnLengthTruncation(t *testing.T) {
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Response: llm.LLMResponse{
			Content:      "partial answer",
			FinishReason: "length",
		},
	})
	db, err := store.New(filepath.Join(t.TempDir(), "partial-length.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, _ := db.UpsertGroup(t.TempDir())
	if err := db.CreateSession(group.ID, "partial-length-session"); err != nil {
		t.Fatal(err)
	}
	core, _ := New(provider, &stubExecutor{})
	if err := core.SetStore(db, "partial-length-session"); err != nil {
		t.Fatal(err)
	}
	reply, err := core.Chat(context.Background(), "hello")
	if err != nil || reply != "partial answer" {
		t.Fatalf("reply = %q, err = %v", reply, err)
	}
	messages, err := db.GetMessages("partial-length-session")
	if err != nil || len(messages) != 2 || messages[1].Content != "partial answer" {
		t.Fatalf("messages = %#v, err = %v", messages, err)
	}
}
