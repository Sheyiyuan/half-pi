package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestActorDelegationAdmissionSurvivesLostParentResult(t *testing.T) {
	const (
		toolName = delegation.ToolName
		handID   = "delegation-test-hand"
		taskID   = "123456789abcdef0"
		brief    = "Inspect the previous build outcome"
	)
	var acceptedID string
	call := llm.ToolCall{ID: "unrelated-provider-call-id", Name: toolName, Args: `{"brief":"` + brief + `"}`}
	hasDelegate := func(request *llm.LLMRequest) bool {
		return slices.ContainsFunc(request.Tools, func(tool llm.ToolDef) bool { return tool.Name == toolName })
	}
	provider := llm.NewScriptedProvider(
		llm.ScriptedStep{
			Check: func(request *llm.LLMRequest) error {
				if !hasDelegate(request) {
					return fmt.Errorf("delegate is absent from the granted Chat's tool definitions")
				}
				return nil
			},
			Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "first-call", Name: "hand", Args: `{"action":"list"}`}, call}},
		},
		llm.ScriptedStep{
			Check: func(request *llm.LLMRequest) error {
				var result struct {
					ID     string `json:"delegation_id"`
					Status string `json:"status"`
				}
				last := request.Messages[len(request.Messages)-1]
				if err := json.Unmarshal([]byte(last.Content), &result); err != nil || last.Role != llm.RoleTool || last.ToolID != call.ID ||
					result.ID == "" || result.Status != string(delegation.StatusQueued) {
					return fmt.Errorf("delegate tool message = %+v (%v)", last, err)
				}
				acceptedID = result.ID
				return nil
			},
			Response: llm.LLMResponse{Content: "The build inspection was queued."},
		},
		llm.ScriptedStep{
			Check: func(request *llm.LLMRequest) error {
				if hasDelegate(request) {
					return fmt.Errorf("an ordinary Chat inherited the previous Chat's delegate definition")
				}
				return nil
			},
			Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{call}},
		},
		llm.ScriptedStep{
			Check: func(request *llm.LLMRequest) error {
				last := request.Messages[len(request.Messages)-1]
				var result struct {
					ID string `json:"delegation_id"`
				}
				_ = json.Unmarshal([]byte(last.Content), &result)
				if last.Role != llm.RoleTool || last.ToolID != call.ID || last.Content == "" || result.ID != "" {
					return fmt.Errorf("a call without a grant should return a tool error, got %+v", last)
				}
				return nil
			},
			Response: llm.LLMResponse{Content: "We can continue the conversation."},
		},
	)
	manager, db, dbPath := newDelegationIntegrationManager(t, provider)
	actor, err := manager.Create("Delegation test")
	if err != nil {
		t.Fatal(err)
	}
	conversationID := actor.Core().SessionID()
	identity := addDelegationIntegrationFace(t, db, "delegation-test-face")
	now := time.Now().UTC()
	if err := db.CreateRemoteTask(remoteexec.Task{
		TaskID: taskID, SessionID: conversationID, HandID: handID, Tool: "build",
		Status: protocol.TaskSucceeded, StartedAt: now, FinishedAt: now, CreatedAt: now, UpdatedAt: now,
		DetailMode: protocol.FaceDetailModeTransparent,
	}); err != nil {
		t.Fatal(err)
	}
	ctx, parent := delegationIntegrationChat(t, db, conversationID, manager.GroupID(), identity, "parent-chat")
	grant := delegation.Grant{HandID: handID, WorkspaceDigest: corelifecycle.HashString("/fixture/build"), TaskIDs: []string{taskID}}
	ctx = delegation.WithGrant(ctx, delegation.NewService(db), grant)
	if reply, err := actor.Chat(ctx, "Inspect the build."); err != nil || reply != "The build inspection was queued." {
		t.Fatalf("granted Chat = %q, %v", reply, err)
	}
	if actor.OperationState() != OperationIdle || acceptedID == "" {
		t.Fatalf("Chat did not release the lease after accepting %q, state = %s", acceptedID, actor.OperationState())
	}
	otherFace := addDelegationIntegrationFace(t, db, "delegation-test-other-face")
	ordinaryCtx, ordinaryParent := delegationIntegrationChat(t, db, conversationID, manager.GroupID(), otherFace, "parent-chat")
	if ordinaryParent.ChatID == parent.ChatID {
		t.Fatal("same client request ID for another Face reused the original association ID")
	}
	if reply, err := actor.Chat(ordinaryCtx, "Continue without a delegation grant."); err != nil || reply != "We can continue the conversation." {
		t.Fatalf("ordinary Chat = %q, %v", reply, err)
	}
	if provider.Calls() != 4 {
		t.Fatalf("parent Chats used %d model requests, want 4", provider.Calls())
	}
	if err := manager.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	// The Actor checkpoint was persisted while the final Face command result was never committed.
	receipt, err := reopened.GetFaceChatReceipt(parent.PrincipalID, parent.RequestID)
	if err != nil || receipt == nil || receipt.HistorySeq == 0 || !receipt.CompletedAt.IsZero() {
		t.Fatalf("parent receipt after reopen = %+v, %v", receipt, err)
	}
	parent.CallSeq = 2
	record, err := reopened.GetDelegationByParent(t.Context(), parent)
	if err != nil || record.ID != acceptedID || record.Parent != parent || record.Status != delegation.StatusQueued ||
		record.Grant.HandID != handID || !slices.Equal(record.Grant.TaskIDs, []string{taskID}) {
		t.Fatalf("delegation after reopening Store = %+v, %v", record, err)
	}
	if record, err := reopened.GetDelegationByParent(t.Context(), ordinaryParent); !errors.Is(err, delegation.ErrNotFound) {
		t.Fatalf("ordinary Chat had an unexpected delegation lookup: %+v, %v", record, err)
	}
}

func newDelegationIntegrationManager(t *testing.T, provider llm.Provider) (*Manager, *store.Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "delegation.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	authority := remoteexec.NewAuthority(hub.New(), remoteexec.NewRegistry(db), nil)
	t.Cleanup(func() { _ = authority.Close() })
	approvals, err := approval.New(approval.Config{Auditor: db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = approvals.Close() })
	manager, err := NewManager(Config{
		GroupID: group.ID, Provider: provider, Store: db, Approvals: approvals,
		Authority: authority, Tasks: remoteexec.NewTaskService(authority, db),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close(context.Background()) })
	return manager, db, dbPath
}

func addDelegationIntegrationFace(t *testing.T, db *store.Store, label string) *protocol.FaceIdentity {
	t.Helper()
	scopes := []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}
	if _, err := db.AddFaceToken(label, scopes); err != nil {
		t.Fatal(err)
	}
	identity, err := db.FaceIdentityByLabel(label)
	if err != nil || identity == nil {
		t.Fatalf("Face identity = %+v, %v", identity, err)
	}
	return identity
}

func delegationIntegrationChat(t *testing.T, db *store.Store, conversationID, groupID string,
	identity *protocol.FaceIdentity, clientRequestID string) (context.Context, delegation.Parent) {
	t.Helper()
	chatID, _, err := db.CreateFaceChatReceiptWithReportWatermark(store.FaceChatReceipt{
		PrincipalID: identity.ID, RequestID: clientRequestID, ConversationID: conversationID, AcceptedAt: time.Now().UTC(),
	})
	if err != nil || chatID == "" {
		t.Fatalf("create parent receipt = %q, %v", chatID, err)
	}
	ctx := requestctx.WithSource(t.Context(), "face")
	ctx = requestctx.WithPrincipalID(ctx, identity.ID)
	ctx = requestctx.WithRequestID(ctx, chatID)
	ctx = requestctx.WithFaceChatCheckpoint(ctx, clientRequestID)
	ctx = requestctx.WithToolDetailMode(ctx, string(protocol.FaceDetailModeTransparent))
	ctx = requestctx.WithAccess(ctx, func(context.Context) (requestctx.Access, error) {
		return requestctx.Access{
			ConversationID: conversationID, GroupID: groupID, PrincipalID: identity.ID,
			FaceScopes: identity.Scopes, ToolDetailMode: protocol.FaceDetailModeTransparent,
		}, nil
	})
	return ctx, delegation.Parent{
		ConversationID: conversationID, GroupID: groupID, ChatID: chatID, RequestID: clientRequestID, PrincipalID: identity.ID,
	}
}
