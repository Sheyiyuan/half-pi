package agentcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestChatContinuesAfterToolResponseDeliveryFailure(t *testing.T) {
	for _, storage := range []string{"memory", "sqlite"} {
		t.Run(storage, func(t *testing.T) {
			providerCalls := 0
			provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
				providerCalls++
				if providerCalls == 1 {
					return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "read-first", Name: "read", Args: `{}`}}}, nil
				}
				if len(req.Messages) != 2 || req.Messages[0].Role != llm.RoleUser || req.Messages[1].Role != llm.RoleUser {
					t.Fatalf("next request contains an incomplete response: %#v", req.Messages)
				}
				return &llm.LLMResponse{Content: "continued"}, nil
			})
			core, err := New(provider, &stubExecutor{})
			if err != nil {
				t.Fatal(err)
			}
			if storage == "sqlite" {
				db, sessionID := newContextTestStore(t)
				if err := core.SetStore(db, sessionID); err != nil {
					t.Fatal(err)
				}
			}
			streamErr := errors.New("stream stalled")
			transport := ChatTransport{
				ResponseCompleted: func(response ChatResponse) error {
					if !response.HasToolCalls {
						t.Fatal("expected a response with tools")
					}
					return streamErr
				},
				ToolCalled: func(ChatToolCall) { t.Fatal("tool ran after the response could not be delivered") },
			}
			if _, err := core.ChatWithTransport(context.Background(), "first request", transport); !errors.Is(err, streamErr) {
				t.Fatalf("first Chat error = %v, want %v", err, streamErr)
			}
			if reply, err := core.Chat(context.Background(), "continue"); err != nil || reply != "continued" {
				t.Fatalf("second Chat = %q, %v", reply, err)
			}
		})
	}
}

func TestChatContinuesAfterToolEvidenceBatchRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	db, err := store.New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "recover-chat"
	if err := db.CreateSession(group.ID, sessionID); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	// 在证据已写入事务后阻塞工具批次，保留第一条用户消息。
	if _, err := raw.Exec(`CREATE TRIGGER fail_tool_batch BEFORE UPDATE OF history_generation ON session_runtime
		WHEN NEW.history_generation = 3 AND EXISTS (SELECT 1 FROM tool_outputs WHERE conversation_id = NEW.session_id)
		BEGIN SELECT RAISE(ABORT, 'injected tool batch failure'); END`); err != nil {
		t.Fatal(err)
	}

	runs := 0
	tool := executor.Tool{
		Name: "read_large_output",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			runs++
			return &executor.ToolResult{Success: true, Output: strings.Repeat("tool evidence ", toolOutputInlineLimit)}
		},
	}
	providerCalls := 0
	provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		providerCalls++
		if providerCalls == 1 {
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "large", Name: tool.Name, Args: `{}`}}}, nil
		}
		if len(req.Messages) != 2 || req.Messages[0].Role != llm.RoleUser || req.Messages[1].Role != llm.RoleUser {
			t.Fatalf("next request includes the rolled-back tool batch: %#v", req.Messages)
		}
		return &llm.LLMResponse{Content: "continued"}, nil
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithAccess(context.Background(), func(context.Context) (requestctx.Access, error) {
		return requestctx.Access{Local: true, ConversationID: sessionID, GroupID: group.ID}, nil
	})
	if _, err := core.Chat(requestctx.WithRequestID(ctx, "first"), "retain output"); err == nil || !strings.Contains(err.Error(), "injected tool batch failure") {
		t.Fatalf("expected tool batch write to fail after inserting evidence, got %v", err)
	}
	if _, err := raw.Exec(`DROP TRIGGER fail_tool_batch`); err != nil {
		t.Fatal(err)
	}
	if reply, err := core.Chat(requestctx.WithRequestID(ctx, "second"), "continue"); err != nil || reply != "continued" {
		t.Fatalf("second Chat = %q, %v", reply, err)
	}
	if runs != 1 {
		t.Fatalf("tool ran %d times", runs)
	}
	messages, err := db.GetMessages(sessionID)
	if err != nil || len(messages) != 3 || messages[0].Seq != 1 || messages[1].Seq != 2 || messages[2].Seq != 3 ||
		messages[0].RequestID != "first" || messages[0].Role != "user" || messages[1].Role != "user" || messages[2].Content != "continued" {
		t.Fatalf("persisted messages after recovery = %#v, %v", messages, err)
	}
	page, err := db.ListToolOutputs(ctx, store.ToolOutputAccess{GroupID: group.ID, ConversationID: sessionID}, 0, 0)
	if err != nil || len(page.Outputs) != 0 {
		t.Fatalf("rolled-back evidence = %#v, %v", page.Outputs, err)
	}
}
