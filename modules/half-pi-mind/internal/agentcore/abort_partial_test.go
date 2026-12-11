package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type callbackStreamProvider struct {
	fn func(context.Context, *llm.LLMRequest, llm.StreamCallbacks) (*llm.LLMResponse, error)
}

func (p callbackStreamProvider) Chat(ctx context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
	return p.fn(ctx, req, llm.StreamCallbacks{})
}

func (p callbackStreamProvider) ChatStreamWithCallbacks(ctx context.Context, req *llm.LLMRequest, cb llm.StreamCallbacks) (*llm.LLMResponse, error) {
	return p.fn(ctx, req, cb)
}

func TestChatAbortRetainsPartialTextAndIgnoresLateChunks(t *testing.T) {
	db, err := store.New(filepath.Join(t.TempDir(), "abort-partial.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "abort-partial-session"
	if err := db.CreateSession(group.ID, sessionID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = requestctx.WithRequestID(ctx, "req-abort-1")

	var delivered strings.Builder
	provider := callbackStreamProvider{
		fn: func(callCtx context.Context, _ *llm.LLMRequest, cb llm.StreamCallbacks) (*llm.LLMResponse, error) {
			if err := cb.OnThinking("checking files"); err != nil {
				return nil, err
			}
			if err := cb.OnText("Hello, "); err != nil {
				return nil, err
			}
			if err := cb.OnText("partial answer"); err != nil {
				return nil, err
			}
			cancel()
			// 模拟取消后 provider 仍试图推送的迟到分片，必须被丢弃。
			_ = cb.OnText(" LATE_CHUNK_MUST_BE_IGNORED")
			_ = cb.OnThinking(" LATE_THINKING")
			return nil, callCtx.Err()
		},
	}

	core, err := New(provider, fixedToolCatalog{})
	if err != nil {
		t.Fatal(err)
	}
	core.SetStore(db, sessionID)

	_, err = core.ChatWithTransport(ctx, "explain this", ChatTransport{
		TextDelta: func(d ChatTextDelta) error {
			delivered.WriteString(d.Delta)
			return nil
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if delivered.String() != "Hello, partial answer" {
		t.Fatalf("delivered = %q, want %q", delivered.String(), "Hello, partial answer")
	}

	// 验证持久化和内存历史均保留了半截 assistant 正文和思考内容，并带 Aborted=true 且无 ToolCalls。
	msgs, err := db.GetMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("stored message count = %d, want 2 (user + partial assistant)", len(msgs))
	}
	assistant := msgs[1]
	if assistant.Role != "assistant" || assistant.Content != "Hello, partial answer" ||
		assistant.ReasoningContent != "checking files" || !assistant.Aborted || assistant.RequestID != "req-abort-1" {
		t.Fatalf("unexpected persisted partial assistant message: %+v", assistant)
	}
	if assistant.ToolCalls != "" && assistant.ToolCalls != "null" && assistant.ToolCalls != "[]" {
		t.Fatalf("aborted partial message must not carry dangling tool_calls, got %q", assistant.ToolCalls)
	}
}

func TestChatAbortEmptyOutputDoesNotSaveMessage(t *testing.T) {
	db, err := store.New(filepath.Join(t.TempDir(), "abort-empty.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "abort-empty-session"
	if err := db.CreateSession(group.ID, sessionID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	provider := callbackStreamProvider{
		fn: func(callCtx context.Context, _ *llm.LLMRequest, _ llm.StreamCallbacks) (*llm.LLMResponse, error) {
			cancel()
			return nil, callCtx.Err()
		},
	}

	core, err := New(provider, fixedToolCatalog{})
	if err != nil {
		t.Fatal(err)
	}
	core.SetStore(db, sessionID)

	_, err = core.Chat(ctx, "hello")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	msgs, err := db.GetMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("expected only user message when aborted before output, got %+v", msgs)
	}
}

func TestChatAbortPersistsCompletedAndUnstartedToolResults(t *testing.T) {
	const toolName = "abort_batch_tool"
	var calls int
	tool := executor.Tool{Name: toolName, Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
		calls++
		return &executor.ToolResult{Success: true, Output: "completed side effect"}
	}}
	toolCalls := []llm.ToolCall{
		{ID: "executed", Name: toolName, Args: "{}"},
		{ID: "skip-1", Name: toolName, Args: "{}"},
		{ID: "skip-2", Name: toolName, Args: "{}"},
	}
	provider := llm.NewScriptedProvider(llm.ScriptedStep{Response: llm.LLMResponse{Content: "starting", ToolCalls: toolCalls}})
	fixture, db := newLifecycleChatCore(t, provider)
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	session := fixture.SessionID()
	if err := core.SetStore(db, session); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = bindAbortTestReceipt(t, db, ctx, session)
	_, err = core.ChatWithTransport(ctx, "perform the batch", ChatTransport{
		ToolCompleted: func(ChatToolResult) { cancel() },
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("Chat = %v, tool calls = %d", err, calls)
	}
	messages, err := db.GetMessages(session)
	if err != nil || len(messages) != 5 || messages[1].Content != "starting" || !messages[1].Aborted {
		t.Fatalf("aborted tool batch = %+v, %v", messages, err)
	}
	var storedCalls []llm.ToolCall
	if err := json.Unmarshal([]byte(messages[1].ToolCalls), &storedCalls); err != nil || len(storedCalls) != len(toolCalls) {
		t.Fatalf("stored tool calls = %+v, %v", storedCalls, err)
	}
	for i, message := range messages[2:] {
		if message.ToolID != storedCalls[i].ID || message.Role != "tool" {
			t.Fatalf("unpaired tool result = %+v", message)
		}
		if i == 0 && message.Content != "completed side effect" || i > 0 && !strings.Contains(message.Content, "cancelled before execution") {
			t.Fatalf("tool result %d = %+v", i, message)
		}
	}
	assertAbortTestReceipt(t, db, messages[1].Seq)
}

func TestChatAbortAfterGuardDeliversOnlyAdmittedPartial(t *testing.T) {
	provider := llm.NewScriptedProvider(llm.ScriptedStep{Response: llm.LLMResponse{
		Content: "unreviewed text", ReasoningContent: "unreviewed reasoning",
		ToolCalls: []llm.ToolCall{{ID: "skipped", Name: "unused", Args: "{}"}},
	}})
	core, db := newLifecycleChatCore(t, provider)
	registry := corelifecycle.NewRegistry()
	phase := []corelifecycle.Phase{corelifecycle.PhaseAssistantBeforeDeliver}
	if err := registry.RegisterTransformer(corelifecycle.Registration{
		ID: "redact-partial", Kind: corelifecycle.KindTransformer, Phases: phase,
		Capabilities: []corelifecycle.Capability{corelifecycle.CapabilityTransform},
	}, lifecycleTransformer{transform: func(action corelifecycle.MutableAction) corelifecycle.MutableAction {
		action.Fields["content"], action.Fields["reasoning_content"] = "admitted text", "admitted reasoning"
		return action
	}}); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterGuard(corelifecycle.Registration{
		ID: "allow-partial", Kind: corelifecycle.KindGuard, Phases: phase,
	}, lifecycleGuard{verdict: corelifecycle.VerdictAllow}); err != nil {
		t.Fatal(err)
	}
	core.SetLifecycleRegistry(registry)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = bindAbortTestReceipt(t, db, ctx, core.SessionID())
	var delivered string
	_, err := core.ChatWithTransport(ctx, "stop after review", ChatTransport{
		TextDelta: func(delta ChatTextDelta) error {
			delivered = delta.Delta
			cancel()
			return nil
		},
		ResponseCompleted: func(ChatResponse) error { return ctx.Err() },
		ToolCalled:        func(ChatToolCall) { t.Fatal("a tool was started after cancellation") },
	})
	if !errors.Is(err, context.Canceled) || delivered != "admitted text" {
		t.Fatalf("Chat = %v, delivered = %q", err, delivered)
	}
	messages, err := db.GetMessages(core.SessionID())
	if err != nil || len(messages) != 2 || !messages[1].Aborted || messages[1].Content != delivered || messages[1].ReasoningContent != "admitted reasoning" || messages[1].ToolCalls != "null" {
		t.Fatalf("saved partial = %+v, %v", messages, err)
	}
	assertAbortTestReceipt(t, db, messages[1].Seq)
}

func TestChatAbortPropagatesHistoryWriteFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	provider := callbackStreamProvider{fn: func(ctx context.Context, _ *llm.LLMRequest, cb llm.StreamCallbacks) (*llm.LLMResponse, error) {
		if err := cb.OnText("partial reply"); err != nil {
			return nil, err
		}
		cancel()
		return nil, ctx.Err()
	}}
	core, db := newLifecycleChatCore(t, provider)
	ctx = bindAbortTestReceipt(t, db, ctx, core.SessionID())
	ctx = requestctx.WithRequestID(ctx, "different-chat-id")
	if _, err := core.Chat(ctx, "verify write rollback"); !errors.Is(err, ErrAbortedHistoryWrite) || errors.Is(err, context.Canceled) {
		t.Fatalf("Chat error = %v, want interrupted history write failure", err)
	}
	messages, err := db.GetMessages(core.SessionID())
	if err != nil || len(messages) != 1 {
		t.Fatalf("failed abort transaction left partial history = %+v, %v", messages, err)
	}
	receipt, err := db.GetFaceChatReceipt("abort-principal", "abort-request")
	if err != nil || receipt == nil || receipt.HistorySeq != 0 || !receipt.CompletedAt.IsZero() {
		t.Fatalf("failed abort transaction changed receipt = %+v, %v", receipt, err)
	}
}

func bindAbortTestReceipt(t *testing.T, db *store.Store, ctx context.Context, session string) context.Context {
	t.Helper()
	chatID, _, err := db.CreateFaceChatReceiptWithReportWatermark(store.FaceChatReceipt{
		PrincipalID: "abort-principal", RequestID: "abort-request", ConversationID: session, AcceptedAt: time.Now(),
	})
	if err != nil || chatID == "" {
		t.Fatalf("create receipt = %q, %v", chatID, err)
	}
	ctx = requestctx.WithRequestID(ctx, chatID)
	ctx = requestctx.WithPrincipalID(ctx, "abort-principal")
	return requestctx.WithFaceChatCheckpoint(ctx, "abort-request")
}

func assertAbortTestReceipt(t *testing.T, db *store.Store, seq int) {
	t.Helper()
	receipt, err := db.GetFaceChatReceipt("abort-principal", "abort-request")
	if err != nil || receipt == nil || receipt.HistorySeq != seq || !receipt.HistoryAborted || receipt.CompletedAt.IsZero() ||
		receipt.ResultStatus != protocol.FaceResultCancelled || receipt.ResultCode != protocol.FaceErrorCancelled {
		t.Fatalf("abort transaction receipt = %+v, %v", receipt, err)
	}
}
