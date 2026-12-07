package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

type delegationRepositoryStub struct {
	admissions []delegation.Admission
}

func (r *delegationRepositoryStub) AdmitDelegation(_ context.Context, input delegation.Admission) (delegation.Record, error) {
	r.admissions = append(r.admissions, input)
	return delegation.Record{ID: "0011223344556677", Status: delegation.StatusQueued}, nil
}

func TestChatDelegationHidesToolAndRejectsUnboundCalls(t *testing.T) {
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Check: func(request *llm.LLMRequest) error {
			if slices.ContainsFunc(request.Tools, isDelegationModelTool) {
				return fmt.Errorf("unbound Chat advertised delegation")
			}
			return nil
		},
		Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{
			{ID: "unbound", Name: delegation.ToolName, Args: `{"brief":"review the build"}`},
		}},
	}, llm.ScriptedStep{Response: llm.LLMResponse{Content: "denied"}})
	core, err := New(provider, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.CloseLifecycle(context.Background()) })
	if err := core.lifecycle.RegisterTransformer(corelifecycle.Registration{
		ID: "add-delegation-definition", Kind: corelifecycle.KindTransformer,
		Phases:       []corelifecycle.Phase{corelifecycle.PhaseModelBeforeRequest},
		Capabilities: []corelifecycle.Capability{corelifecycle.CapabilityTransform},
	}, lifecycleTransformer{transform: func(action corelifecycle.MutableAction) corelifecycle.MutableAction {
		tools := action.Fields["tools"].([]llm.ToolDef)
		if slices.ContainsFunc(tools, isDelegationModelTool) {
			t.Error("delegation was exposed before model request transformation")
		}
		tool, _ := core.Catalog().Find(delegation.ToolName)
		action.Fields["tools"] = append(tools, toolsToDefs([]executor.Tool{tool})...)
		return action
	}}); err != nil {
		t.Fatal(err)
	}
	var completed ChatToolResult
	reply, err := core.ChatWithTransport(t.Context(), "inspect the build", ChatTransport{
		ToolCompleted: func(result ChatToolResult) { completed = result },
	})
	if err != nil || reply != "denied" || completed.Success || !strings.Contains(completed.Stderr, "explicit authorization") {
		t.Fatalf("unbound Chat reply=%q, tool=%+v, err=%v", reply, completed, err)
	}
}

func TestChatDelegationPassesHostGrantAndCallSequence(t *testing.T) {
	const readTool = "delegation_test_read"
	catalog := executor.DefaultCatalog().Derive(nil)
	catalog.MustRegister(executor.Tool{Name: readTool, Execute: func(context.Context, json.RawMessage) *executor.ToolResult {
		return &executor.ToolResult{Success: true, Output: "previous tool result"}
	}})
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Check: func(request *llm.LLMRequest) error {
			index := slices.IndexFunc(request.Tools, isDelegationModelTool)
			if index < 0 {
				return fmt.Errorf("authorized Chat did not advertise delegation")
			}
			props := request.Tools[index].Parameters.(map[string]any)["properties"].(map[string]any)
			if len(props) != 2 || props["brief"] == nil || props["budget"] == nil {
				return fmt.Errorf("delegation advertised properties beyond brief and budget: %v", props)
			}
			return nil
		},
		Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{
			{ID: "provider-read", Name: readTool, Args: `{}`},
			{ID: "provider-tamper", Name: delegation.ToolName, Args: `{"brief":"review the build","hand_id":"different-hand"}`},
		}},
	}, llm.ScriptedStep{
		Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{
			{ID: "provider-submission", Name: delegation.ToolName, Args: `{"brief":"review the build","budget":{"model_requests":2},"confirm":true}`},
		}},
	}, llm.ScriptedStep{Response: llm.LLMResponse{Content: "queued"}})
	core, err := NewWithCatalog(provider, nil, catalog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.CloseLifecycle(context.Background()) })
	core.sessionID, core.groupID = "conversation", "group"
	approver := &recordingToolApprover{}
	core.SetApprover(approver)
	parent := delegation.Parent{ConversationID: "conversation", GroupID: "group", ChatID: "parent-chat", RequestID: "client-request", PrincipalID: "principal", CallSeq: 3}
	ctx := requestctx.WithRequestID(t.Context(), parent.ChatID)
	ctx = requestctx.WithPrincipalID(ctx, parent.PrincipalID)
	ctx = requestctx.WithFaceChatCheckpoint(ctx, parent.RequestID)
	ctx = requestctx.WithSource(ctx, "face")
	ctx = requestctx.WithAccess(ctx, func(context.Context) (requestctx.Access, error) {
		return requestctx.Access{ConversationID: parent.ConversationID, GroupID: parent.GroupID, PrincipalID: parent.PrincipalID,
			FaceScopes:     []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead},
			ToolDetailMode: protocol.FaceDetailModeTransparent}, nil
	})
	grant := delegation.Grant{HandID: "user-selected-hand", WorkspaceDigest: corelifecycle.HashString("registered-workspace"), TaskIDs: []string{"0123456789abcdef"}}
	repo := &delegationRepositoryStub{}
	ctx = delegation.WithGrant(ctx, delegation.NewService(repo), grant)
	if direct := core.ExecuteTool(ctx, delegation.ToolName, json.RawMessage(`{"brief":"bypass Chat dispatch"}`)); direct.Success {
		t.Fatal("ordinary ExecuteTool bypassed the host call sequence")
	}
	var results []ChatToolResult
	reply, err := core.ChatWithTransport(ctx, "inspect the build", ChatTransport{
		ToolCompleted: func(result ChatToolResult) { results = append(results, result) },
	})
	if err != nil || reply != "queued" || approver.calls != 1 || len(repo.admissions) != 1 {
		t.Fatalf("reply=%q, approvals=%d, admissions=%d, err=%v", reply, approver.calls, len(repo.admissions), err)
	}
	if len(results) != 3 || !results[0].Success || results[1].Success || !results[2].Success || !strings.Contains(results[2].Stdout, `"delegation_id":"0011223344556677"`) {
		t.Fatalf("unexpected tool results: %+v", results)
	}
	input := repo.admissions[0]
	if input.Parent != parent || input.Grant.HandID != grant.HandID || input.Grant.WorkspaceDigest != grant.WorkspaceDigest ||
		!slices.Equal(input.Grant.TaskIDs, grant.TaskIDs) || input.CatalogVersion != catalog.Version() ||
		input.Request.Brief != "review the build" || input.Request.Budget.ModelRequests != 2 {
		t.Fatalf("delegation did not receive frozen host context: %+v", input)
	}
}

func isDelegationModelTool(def llm.ToolDef) bool { return def.Name == delegation.ToolName }
