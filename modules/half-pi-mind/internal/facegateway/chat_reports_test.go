package facegateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestChatReportContextStaysOnAcceptedWatermarkAndLosesRevokedScope(t *testing.T) {
	const toolName = "facegateway_chat_report_scope_test"
	executor.Register(executor.Tool{Name: toolName, Execute: reportContextTestTool})
	firstRequest := make(chan string, 1)
	secondRequest := make(chan string, 1)
	thirdRequest := make(chan string, 1)
	resume := make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(resume) }) })
	provider := llm.NewScriptedProvider(
		llm.ScriptedStep{Check: func(req *llm.LLMRequest) error {
			firstRequest <- req.System
			<-resume
			return nil
		}, Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "report-tool", Name: toolName, Args: `{}`}}}},
		llm.ScriptedStep{Check: func(req *llm.LLMRequest) error {
			secondRequest <- req.System
			return nil
		}, Response: llm.LLMResponse{Content: "first answer"}},
		llm.ScriptedStep{Check: func(req *llm.LLMRequest) error {
			thirdRequest <- req.System
			return nil
		}, Response: llm.LLMResponse{Content: "second answer"}},
	)
	fixture := newGatewayFixtureWithProvider(t, 16, provider)
	const conversation, other = "report-model-conversation", "other-model-conversation"
	createConversation(t, fixture, conversation)
	createConversation(t, fixture, other)
	commitReportTestTask(t, fixture.store, conversation, "original-model-task")
	commitReportTestApproval(t, fixture.store, conversation, "original-model-approval")
	commitReportTestTask(t, fixture.store, other, "hidden-model-task")
	before := chatReportIDs(t, fixture.store, conversation)
	otherReport := chatReportIDs(t, fixture.store, other)[reports.SubjectTask]
	if provider.Calls() != 0 {
		t.Fatal("committing reports invoked the model")
	}
	identity := registerTestChatIdentity(t, fixture, "report-model-face", protocol.FaceScopeTasksRead, protocol.FaceScopeApprove)
	state := newGatewayTestConnection(16, identity)
	request := protocol.FaceChat{RequestID: "report-launch", ConversationID: conversation, Content: "continue"}
	fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	first := nextReportModelRequest(t, firstRequest)
	if !strings.Contains(first, before[reports.SubjectTask]) || !strings.Contains(first, before[reports.SubjectApproval]) ||
		strings.Contains(first, otherReport) || strings.Contains(first, "source-chat") {
		t.Fatalf("first provider system did not match conversation/evidence authorization: %q", first)
	}
	if strings.Index(first, before[reports.SubjectApproval]) > strings.Index(first, before[reports.SubjectTask]) {
		t.Fatalf("needs-action report did not precede the ordinary terminal report: %q", first)
	}
	newScopes := []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}
	if _, err := fixture.store.UpdateFaceTokenAudited("label", identity.Label, newScopes, store.ManagementAudit{
		RequestID: "revoke-report-scope", Source: "ipc", Actor: "tester", Operation: "face.update", TargetType: "face", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	commitReportTestTask(t, fixture.store, conversation, "late-model-task")
	lateReport := chatReportIDs(t, fixture.store, conversation)[reports.SubjectTask]
	release.Do(func() { close(resume) })
	second := nextReportModelRequest(t, secondRequest)
	if !strings.Contains(second, before[reports.SubjectTask]) || strings.Contains(second, before[reports.SubjectApproval]) || strings.Contains(second, lateReport) {
		t.Fatalf("continuation ignored scope/watermark: %q", second)
	}
	if result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("first Chat = %+v", result)
	}
	fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, request))
	if replay := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult); replay.Status != protocol.FaceResultSucceeded || provider.Calls() != 2 {
		t.Fatalf("Chat replay = %+v, calls = %d", replay, provider.Calls())
	}
	newIdentity, err := fixture.store.FaceIdentityByLabel(identity.Label)
	if err != nil || newIdentity == nil {
		t.Fatalf("reload identity: %v", err)
	}
	request.RequestID = "report-follow-up"
	fixture.gateway.handleChat(state, *newIdentity, commandEnvelope(t, protocol.TypeFaceChat, request))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	third := nextReportModelRequest(t, thirdRequest)
	if !strings.Contains(third, lateReport) || strings.Contains(third, before[reports.SubjectApproval]) {
		t.Fatalf("new Chat did not use the next report set: %q", third)
	}
	if result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("next Chat = %+v", result)
	}
	messages, err := fixture.store.GetMessages(conversation)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range messages {
		if strings.Contains(message.Content, before[reports.SubjectTask]) || strings.Contains(message.Content, lateReport) {
			t.Fatalf("model context was appended to history: %+v", message)
		}
	}
	assertChatReportAudits(t, fixture.store, first, second, third)
}

func TestDisablingChatReportContextPreservesFaceReportList(t *testing.T) {
	var reportID string
	provider := llm.NewScriptedProvider(llm.ScriptedStep{
		Check: func(req *llm.LLMRequest) error {
			if strings.Contains(req.System, reportID) {
				return fmt.Errorf("disabled report was sent to model")
			}
			return nil
		}, Response: llm.LLMResponse{Content: "done"},
	})
	fixture := newGatewayFixtureWithProvider(t, 8, provider)
	const conversation = "report-optional-conversation"
	createConversation(t, fixture, conversation)
	commitReportTestTask(t, fixture.store, conversation, "optional-task")
	reportID = chatReportIDs(t, fixture.store, conversation)[reports.SubjectTask]
	actor, err := fixture.conversations.Get(conversation)
	if err != nil {
		t.Fatal(err)
	}
	actor.Core().SetContextEvidenceControls(false, true)
	identity := registerTestChatIdentity(t, fixture, "disabled-report-model-face", protocol.FaceScopeTasksRead)
	state := newGatewayTestConnection(8, identity)
	state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureReports: {}}
	fixture.gateway.handleChat(state, identity, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "chat-without-reports", ConversationID: conversation, Content: "continue",
	}))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	if result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("disabled report Chat = %+v", result)
	}
	fixture.gateway.handleReportList(state, identity, commandEnvelope(t, protocol.TypeFaceReportList, protocol.FaceReportList{
		RequestID: "list-recorded-reports", ConversationID: conversation,
	}))
	_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	page, err := protocol.StrictDecode[protocol.FaceReportListResult](result.Data)
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != reportID {
		t.Fatalf("disabled injection affected Face report list = %+v, %v", page, err)
	}
}

func reportContextTestTool(_ context.Context, _ json.RawMessage) *executor.ToolResult {
	return &executor.ToolResult{Success: true, Output: "done"}
}

func nextReportModelRequest(t *testing.T, requests <-chan string) string {
	t.Helper()
	select {
	case request := <-requests:
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("model request was not sent")
		return ""
	}
}

func chatReportIDs(t *testing.T, db *store.Store, conversation string) map[reports.SubjectKind]string {
	t.Helper()
	page, err := db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: conversation, VisibleKinds: []reports.SubjectKind{reports.SubjectTask, reports.SubjectApproval}, Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[reports.SubjectKind]string)
	for _, report := range page.Reports {
		ids[report.SubjectKind] = report.ReportID
	}
	return ids
}

func assertChatReportAudits(t *testing.T, db *store.Store, systems ...string) {
	t.Helper()
	rows, err := db.DueOutbox(t.Context(), time.Now().Add(time.Minute), 256)
	if err != nil {
		t.Fatal(err)
	}
	audits := make(map[string]reports.ContextAudit)
	for _, row := range rows {
		var audit struct {
			Kind    string `json:"action_kind"`
			Digest  string `json:"input_digest"`
			Details struct {
				Reports reports.ContextAudit `json:"model_report_context"`
			} `json:"details"`
		}
		if err := json.Unmarshal(row.Payload, &audit); err != nil {
			t.Fatal(err)
		}
		if audit.Kind == "model_request" {
			audits[audit.Digest] = audit.Details.Reports
			if strings.Contains(string(row.Payload), "original-model-task") || strings.Contains(string(row.Payload), "task_log") {
				t.Fatalf("report evidence appeared in model admission audit: %s", row.Payload)
			}
		}
	}
	if len(audits) != len(systems) {
		t.Fatalf("distinct model audits = %d, want %d", len(audits), len(systems))
	}
	for _, system := range systems {
		if audit := audits[corelifecycle.HashString(system)]; !audit.Valid() {
			t.Fatalf("no valid audit for provider system hash, got %+v", audit)
		}
	}
}
