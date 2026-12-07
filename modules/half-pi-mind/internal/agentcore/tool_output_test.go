package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/tooloutput"
)

func TestToolOutputRecallOnlyUsesFreshAuthorizationAndNeverPersistsText(t *testing.T) {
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
	tool := executor.Tool{
		Name: "recall_output_source_test_" + name,
		Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
			result := &executor.ToolResult{Success: true, Output: strings.Repeat(marker, 500)}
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
			_, suffix, _ := strings.Cut(message.Content, "output_id=")
			outputID, _, _ = strings.Cut(suffix, " ")
			if !protocol.ValidToolOutputID(outputID) || strings.Contains(message.Content, marker) {
				t.Fatalf("reference message=%q", message.Content)
			}
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
				ID: "recall-1", Name: reader.Name, Args: `{"output_id":"` + outputID + `","limit":32}`,
			}}}, nil
		case 3:
			if !strings.Contains(message.Content, marker) {
				t.Fatalf("authorized provider recall=%q", message.Content)
			}
			authorized = false
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{
				ID: "recall-2", Name: reader.Name, Args: `{"output_id":"` + outputID + `","limit":32}`,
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
			t.Fatalf("raw evidence persisted in model history: %#v", message)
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
	budget, err := core.newToolOutputBudget(ctx, modelPreflight{}, llm.Usage{}, llm.Message{Role: llm.RoleAssistant, ToolCalls: calls})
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
	budget := &toolOutputBudget{inlineBytes: toolBatchInlineLimit - 5*len(toolOutputFallbackOK), extraTokens: 8000, baseline: toolOutputFallbackOK}
	forwarded := 0
	for i := 0; i < 5; i++ {
		content, evidence := budget.project(context.Background(), llm.ToolCall{ID: "inline"},
			&executor.ToolResult{Success: true, Output: strings.Repeat("a", toolOutputInlineLimit)})
		if evidence != nil || len(content) > toolOutputInlineLimit {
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
