package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/tooloutput"
)

func TestToolOutputRecallOnlyUsesFreshAuthorizationAndNeverPersistsPageDetails(t *testing.T) {
	for _, test := range []struct {
		name   string
		taskID string
	}{
		{name: "generic"},
		{name: "task", taskID: "task-evidence"},
	} {
		t.Run(test.name, func(t *testing.T) {
			testToolOutputRecallAuthorization(t, test.name, test.taskID)
		})
	}
}

func testToolOutputRecallAuthorization(t *testing.T, name, taskID string) {
	t.Helper()
	db, sessionID := newContextTestStore(t)
	session, err := db.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if taskID != "" {
		now := time.Now()
		if err := db.CreateRemoteTask(remoteexec.Task{
			TaskID: taskID, SessionID: sessionID, HandID: "hand", Tool: "exec_command",
			DetailMode: protocol.FaceDetailModeTransparent, Status: protocol.TaskSucceeded, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	const marker = "retained-evidence-测试-"
	prefix := strings.Repeat("a", toolOutputPreviewSide)
	tool := executor.Tool{
		Name: "recall_output_source_test_" + name,
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			result := &executor.ToolResult{Success: true, Output: prefix + strings.Repeat(marker, 500) + prefix}
			if taskID != "" {
				result.CompactFacts = []executor.CompactFact{{Kind: "task", TaskID: taskID}}
			}
			return result
		},
	}
	executor.Register(tool)
	reader, ok := executor.FindTool("read_tool_output")
	if !ok {
		t.Fatal("read_tool_output was not registered")
	}
	steps := 0
	outputID := ""
	authorized := true
	provider := providerFuncForContext(func(_ context.Context, request *llm.LLMRequest) (*llm.LLMResponse, error) {
		steps++
		message := request.Messages[len(request.Messages)-1]
		switch steps {
		case 1:
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "spill", Name: tool.Name, Args: "{}"}}}, nil
		case 2:
			outputID = testOutputID(message.Content)
			if !protocol.ValidToolOutputID(outputID) || strings.Contains(message.Content, marker) {
				t.Fatalf("reference message=%q", message.Content)
			}
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
				ID: "recall-1", Name: reader.Name, Args: fmt.Sprintf(`{"output_id":%q,"offset":%d,"limit":32}`, outputID, len(prefix)),
			}}}, nil
		case 3:
			if !strings.Contains(message.Content, marker) {
				t.Fatalf("authorized provider recall=%q", message.Content)
			}
			authorized = false
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
				ID: "recall-2", Name: reader.Name, Args: fmt.Sprintf(`{"output_id":%q,"offset":%d,"limit":32}`, outputID, len(prefix)),
			}}}, nil
		case 4, 5:
			for _, history := range request.Messages {
				if strings.Contains(history.Content, marker) {
					t.Fatalf("tool evidence survived authorization loss: %q", history.Content)
				}
			}
			if steps == 4 && !strings.Contains(message.Content, "工具证据不存在") {
				t.Fatalf("revoked recall result=%q", message.Content)
			}
			return &llm.LLMResponse{Content: "done"}, nil
		default:
			t.Fatalf("unexpected model step %d", steps)
			return nil, nil
		}
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool, reader}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithAccess(context.Background(), func(context.Context) (requestctx.Access, error) {
		scopes := []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead}
		if authorized || taskID != "" {
			scopes = append(scopes, protocol.FaceScopeRunsOutput)
		}
		if authorized && taskID != "" {
			scopes = append(scopes, protocol.FaceScopeTasksRead)
		}
		return requestctx.Access{ConversationID: sessionID, GroupID: session.GroupID, PrincipalID: "face-1",
			ToolDetailMode: protocol.FaceDetailModeTransparent, FaceScopes: scopes}, nil
	})
	if _, err := core.Chat(requestctx.WithRequestID(ctx, "first"), "retain and recall"); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat(requestctx.WithRequestID(ctx, "second"), "continue after revocation"); err != nil {
		t.Fatal(err)
	}
	messages, err := db.GetMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range messages {
		if strings.Contains(message.Content, marker) || strings.Contains(message.CompactProjection, marker) {
			t.Fatalf("recalled page details persisted in model history: %#v", message)
		}
	}
}

func TestToolOutputMixedBatchPreservesLaterEvidenceReference(t *testing.T) {
	db, conversationID := newContextTestStore(t)
	session, err := db.GetSession(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithAccess(context.Background(), func(context.Context) (requestctx.Access, error) {
		return requestctx.Access{Local: true, ConversationID: conversationID, GroupID: session.GroupID}, nil
	})
	core := &Core{}
	ctx = tooloutput.WithStore(ctx, db, conversationID, session.GroupID)
	calls := []llm.ToolCall{{ID: "one"}, {ID: "two"}, {ID: "three"}, {ID: "four"}, {ID: "large"}}
	budget, err := core.newToolOutputBudget(ctx, modelPreflight{}, llm.Usage{}, llm.Message{Role: llm.RoleAssistant, ToolCalls: calls}, "")
	if err != nil {
		t.Fatal(err)
	}
	small := strings.Repeat("a", (toolBatchInlineLimit-len(toolOutputReferenceOK))/4)
	for _, call := range calls[:4] {
		content, evidence := budget.project(ctx, call, &executor.ToolResult{Success: true, Output: small})
		if content != small || evidence != nil {
			t.Fatalf("small call %s: forwarded %d bytes, evidence=%v", call.ID, len(content), evidence != nil)
		}
	}
	large := strings.Repeat("b", toolOutputInlineLimit*2)
	content, evidence := budget.project(ctx, calls[4], &executor.ToolResult{Success: true, Output: large})
	if evidence == nil || !strings.Contains(content, "output_id="+evidence.output.ID) || string(evidence.output.Content) != large {
		t.Fatalf("large tool output lost its reference: %q, evidence=%v", content, evidence != nil)
	}
	if total := 4*len(small) + len(content); total > toolBatchInlineLimit {
		t.Fatalf("forwarded %d bytes, exceeds batch budget", total)
	}
}

func TestToolOutputWholeBatchLimitsAndStoreFailureFallback(t *testing.T) {
	budget := &toolOutputBudget{inlineBytes: toolBatchInlineLimit - 5*len(toolOutputFallbackOK), extraTokens: toolBatchInlineLimit, baseline: toolOutputFallbackOK}
	forwarded := 0
	for i := 0; i < 5; i++ {
		content, evidence := budget.project(context.Background(), llm.ToolCall{ID: "inline"},
			&executor.ToolResult{Success: true, Output: strings.Repeat("a", toolOutputInlineLimit)})
		if evidence != nil || (i < 3 && len(content) != toolOutputInlineLimit) || (i >= 3 && content != toolOutputFallbackOK) {
			t.Fatalf("batch inline result length=%d evidence=%v", len(content), evidence != nil)
		}
		forwarded += len(content)
	}
	if forwarded > toolBatchInlineLimit {
		t.Fatalf("batch output bytes=%d", forwarded)
	}

	db, id := newContextTestStore(t)
	core, err := New(&captureProvider{}, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, id); err != nil {
		t.Fatal(err)
	}
	duplicate, err := store.NewToolOutput("data", protocol.FaceDetailModeTransparent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	batch := []llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "call1", Name: "read_file", Args: "{}"}, {ID: "call2", Name: "read_file", Args: "{}"},
		}},
		{Role: llm.RoleTool, Content: duplicate.ID, ToolID: "call1"},
		{Role: llm.RoleTool, Content: duplicate.ID, ToolID: "call2"},
	}
	if err := core.saveToolBatch(context.Background(), batch, map[int]*pendingToolOutput{
		1: {output: duplicate, tool: "read_file", fallback: &executor.ToolResult{Success: true}},
		2: {output: duplicate, tool: "read_file", fallback: &executor.ToolResult{Success: false}},
	}); err != nil {
		t.Fatal(err)
	}
	messages, err := db.GetMessages(id)
	if err != nil || len(messages) != 3 || messages[1].Content != toolOutputFallbackOK || messages[2].Content != toolOutputFallbackErr {
		t.Fatalf("fallback messages=%+v, err=%v", messages, err)
	}
	session, err := db.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	page, err := db.ListToolOutputs(context.Background(), store.ToolOutputAccess{GroupID: session.GroupID, ConversationID: id}, 0, 0)
	if err != nil || len(page.Outputs) != 0 {
		t.Fatalf("failed batch retained uncommitted evidence=%+v, err=%v", page, err)
	}
}

func testOutputID(content string) string {
	_, suffix, _ := strings.Cut(content, "output_id=")
	if len(suffix) < 32 {
		return ""
	}
	return suffix[:32]
}

func TestToolOutputInlineBudget(t *testing.T) {
	for _, size := range []int{5 << 10, 32 << 10} {
		budget := &toolOutputBudget{inlineBytes: toolBatchInlineLimit, extraTokens: toolBatchInlineLimit}
		raw := strings.Repeat("a", size)
		content, evidence := budget.project(t.Context(), llm.ToolCall{Name: "get_hand_info"},
			&executor.ToolResult{Success: true, Output: raw})
		if content != raw || evidence != nil {
			t.Fatalf("inline output of %d bytes projected to %d, evidence=%v", size, len(content), evidence != nil)
		}
	}
}

func TestChatSpillPreservesUTF8PreviewAndFullDisplay(t *testing.T) {
	ctx, db, sessionID, access := newToolOutputChatFixture(t)
	raw := "START\ntoken=example-test-credential\n" + strings.Repeat("界", 5000) +
		"\nonly in the omitted middle\n" + strings.Repeat("漢", 8000) + "\nEND"
	block := executor.ResultBlock{Kind: executor.ResultBlockDiff, Title: "example.txt", Content: "-old\n+new\n"}
	tool := executor.Tool{
		Name: "spill_preview_test",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			return &executor.ToolResult{Success: true, Output: raw, Blocks: []executor.ResultBlock{block}}
		},
	}
	var preview string
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "spill", Name: tool.Name, Args: "{}"}}},
	}, llm.ScriptedStep{
		Check: func(req *llm.LLMRequest) error {
			preview = req.Messages[len(req.Messages)-1].Content
			return nil
		},
		Response: llm.LLMResponse{Content: "done"},
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	var display ChatToolResult
	if _, err := core.ChatWithTransport(ctx, "run tool", ChatTransport{
		ToolCompleted: func(result ChatToolResult) { display = result },
	}); err != nil {
		t.Fatal(err)
	}
	outputID := testOutputID(preview)
	safe := security.RedactSensitiveText(raw).Text
	head, markerAndTail, found := strings.Cut(preview, "\n... [truncated ")
	marker, tail, foundTail := strings.Cut(markerAndTail, "] ...\n")
	if !utf8.ValidString(preview) || len(preview) > toolOutputInlineLimit || !protocol.ValidToolOutputID(outputID) ||
		!found || !foundTail || !strings.HasPrefix(head, "START\ntoken=<redacted>\n") ||
		!strings.HasSuffix(tail, "\nEND") || !strings.HasPrefix(safe, head) || !strings.HasSuffix(safe, tail) ||
		!strings.HasPrefix(marker, fmt.Sprintf("%d bytes", len(safe)-len(head)-len(tail))) ||
		strings.Contains(preview, "only in the omitted middle") {
		t.Fatalf("invalid head and tail preview: %q", preview)
	}
	if display.Stdout != raw || display.Stderr != "" || len(display.Blocks) != 1 ||
		display.Blocks[0].Content != block.Content || display.Blocks[0].Title != block.Title {
		t.Fatalf("display did not receive full tool result: stdout=%d bytes, stderr=%q, blocks=%+v", len(display.Stdout), display.Stderr, display.Blocks)
	}
	var captured strings.Builder
	for offset := 0; ; {
		page, err := db.ReadToolOutput(ctx, access, outputID, offset, protocol.MaxToolOutputPageBytes)
		if err != nil || page.Status != protocol.ToolOutputAvailable || page.NextOffset <= offset {
			t.Fatalf("read stored output at %d: status=%s next=%d err=%v", offset, page.Status, page.NextOffset, err)
		}
		captured.WriteString(page.Details)
		if page.EOF {
			break
		}
		offset = page.NextOffset
	}
	if captured.String() != safe {
		t.Fatalf("stored output differs from full redacted text: got %d bytes, want %d", captured.Len(), len(safe))
	}
}

func TestChatToolOutputRecallRetainsRecentPagesAcrossSteps(t *testing.T) {
	ctx, db, sessionID, _ := newToolOutputChatFixture(t)
	const retainedPages = toolOutputRecallBytes / tooloutput.ModelPageBytes
	const pageCount = retainedPages + 1
	pages := make([]string, pageCount)
	for i := range pages {
		pages[i] = strings.Repeat(string(rune('a'+i)), tooloutput.ModelPageBytes)
	}
	tool := executor.Tool{
		Name: "recall_multiple_pages_source_test",
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			return &executor.ToolResult{Success: true, Output: strings.Join(pages, "")}
		},
	}
	reader, ok := executor.FindTool(tooloutput.ReadToolName)
	if !ok {
		t.Fatal("read_tool_output was not registered")
	}
	step := 0
	var outputID string
	provider := providerFuncForContext(func(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		step++
		if step == 1 {
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "spill", Name: tool.Name, Args: "{}"}}}, nil
		}
		if step == 2 {
			outputID = testOutputID(req.Messages[len(req.Messages)-1].Content)
			if !protocol.ValidToolOutputID(outputID) {
				t.Fatalf("missing output ID: %q", outputID)
			}
		}
		pageIndex := 0
		for _, msg := range req.Messages {
			if msg.Role != llm.RoleTool || msg.ToolID != "page" {
				continue
			}
			page := decodeModelOutputPage(t, msg.Content)
			wantDetails, wantNote := pages[pageIndex], ""
			if step == pageCount+3 {
				wantDetails = ""
			} else if step == pageCount+2 && pageIndex == 0 {
				wantDetails, wantNote = "", toolOutputEvictionNote
			}
			if page.Details != wantDetails || page.Note != wantNote || page.Offset != pageIndex*tooloutput.ModelPageBytes ||
				page.NextOffset != (pageIndex+1)*tooloutput.ModelPageBytes || page.EOF != (pageIndex == pageCount-1) {
				t.Fatalf("step %d page %d: details=%d bytes, note=%q, offsets=%d:%d EOF=%t",
					step, pageIndex, len(page.Details), page.Note, page.Offset, page.NextOffset, page.EOF)
			}
			pageIndex++
		}
		if pageIndex != min(step-2, pageCount) {
			t.Fatalf("step %d has %d page messages", step, pageIndex)
		}
		if pageIndex == pageCount {
			return &llm.LLMResponse{Content: "done"}, nil
		}
		return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
			ID: "page", Name: reader.Name, Args: fmt.Sprintf(`{"output_id":%q,"offset":%d}`, outputID, pageIndex*tooloutput.ModelPageBytes),
		}}}, nil
	})
	core, err := New(provider, fixedToolCatalog{tools: []executor.Tool{tool, reader}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat(ctx, "read all pages"); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat(ctx, "next turn"); err != nil {
		t.Fatal(err)
	}
	messages, err := db.GetMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range messages {
		if msg.Role == "tool" && msg.ToolID == "page" {
			page := decodeModelOutputPage(t, msg.Content)
			if page.Details != "" || page.Note != "" {
				t.Fatal("page details or eviction notice were persisted")
			}
		}
	}
}

func TestToolOutputPageKeepsOffsetsWhenDetailsWouldExceedBudget(t *testing.T) {
	ctx, db, sessionID, _ := newToolOutputChatFixture(t)
	full, err := store.NewToolOutput(strings.Repeat("<", tooloutput.ModelPageBytes), protocol.FaceDetailModeTransparent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AppendMessages(sessionID, 0, []store.Message{{
		Role: "tool", ToolID: "source", Content: "source result", Seq: 1, ToolOutput: full,
	}}); err != nil {
		t.Fatal(err)
	}
	core, err := New(&captureProvider{}, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	ctx = core.withToolOutputState(ctx)
	toolOutputState(ctx).callSeq = 1
	current, err := tooloutput.Read(ctx, full.ID, 0, tooloutput.ModelPageBytes)
	if err != nil {
		t.Fatal(err)
	}
	metadata := current.ToolOutputPage
	metadata.Details = ""
	budget := &toolOutputBudget{inlineBytes: toolBatchInlineLimit, extraTokens: toolBatchInlineLimit}
	call := llm.ToolCall{ID: "page", Name: tooloutput.ReadToolName}
	content, evidence := budget.project(ctx, call, &executor.ToolResult{
		Success: true, Output: encodeToolOutputPage(metadata), Data: metadata,
	})
	if evidence != nil || content != encodeToolOutputPage(metadata) {
		t.Fatalf("persisted content = %q, evidence = %v", content, evidence != nil)
	}
	messages := core.recallOutputPages(ctx, []llm.Message{{Role: llm.RoleTool, ToolID: call.ID, Content: content}})
	page := decodeModelOutputPage(t, messages[0].Content)
	if page.ToolOutputPage != metadata || page.Note != toolOutputPageTooLarge {
		t.Fatalf("model output page = %+v", page)
	}
}

type modelOutputPage struct {
	protocol.ToolOutputPage
	Note string `json:"note"`
}

func decodeModelOutputPage(t *testing.T, content string) modelOutputPage {
	t.Helper()
	var page modelOutputPage
	if err := json.Unmarshal([]byte(content), &page); err != nil {
		t.Fatalf("invalid page projection: %q: %v", content, err)
	}
	return page
}

func newToolOutputChatFixture(t *testing.T) (context.Context, *store.Store, string, store.ToolOutputAccess) {
	t.Helper()
	db, sessionID := newContextTestStore(t)
	session, err := db.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithAccess(t.Context(), func(context.Context) (requestctx.Access, error) {
		return requestctx.Access{Local: true, ConversationID: sessionID, GroupID: session.GroupID}, nil
	})
	return ctx, db, sessionID, store.ToolOutputAccess{GroupID: session.GroupID, ConversationID: sessionID}
}
