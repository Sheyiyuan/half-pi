package agentcore

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

func TestModelRuleAnalysisUsesExplicitOriginalInputAndAuditsActualDetails(t *testing.T) {
	db, conversationID := newContextTestStore(t)
	ctx := t.Context()
	session, err := db.GetSession(conversationID)
	if err != nil || session == nil {
		t.Fatalf("read session: %v", err)
	}
	scopes := []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeRulesManage}
	token, err := db.AddFaceToken("context-face", scopes)
	if err != nil {
		t.Fatal(err)
	}
	principalID := strconv.FormatInt(token.ID, 10)
	now := time.Now()
	workspace := lifecycle.HashString("workspace")
	task := remoteexec.Task{
		TaskID: "source-task", SessionID: conversationID, HandID: "context-hand", Tool: "exec_command",
		Status: protocol.TaskRunning, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	}
	if err := db.CreateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	rule := rules.Rule{ID: "context-rule", Revision: 1, ConversationID: conversationID, GroupID: session.GroupID,
		HandID: task.HandID, PrincipalID: principalID, TaskIDs: []string{task.TaskID}, ExpiresAt: now.Add(time.Hour)}
	if err := db.ConfigureRule(ctx, rule, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetRuleAnalysis(ctx, rules.AnalysisRequest{
		RuleID: rule.ID, PrincipalID: principalID, ConversationID: conversationID, GroupID: session.GroupID,
		RequestID: "authorization", Enabled: true, HandID: task.HandID, WorkspaceDigest: workspace, ExpiresAt: now.Add(time.Hour / 2),
	}); err != nil {
		t.Fatal(err)
	}
	task.Status, task.FinishedAt, task.UpdatedAt = protocol.TaskFailed, time.Now(), time.Now()
	if _, err := db.CommitRemoteTask(ctx, task, remoteexec.TaskObservationHand); err != nil {
		t.Fatal(err)
	}
	if n, err := db.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || n != 1 {
		t.Fatalf("evaluate rule = %d, %v", n, err)
	}
	if n, err := db.EvaluateRuleAnalysis(ctx, time.Now(), rules.EvaluationBatch); err != nil || n != 1 {
		t.Fatalf("evaluate rule analysis = %d, %v", n, err)
	}
	queue, err := db.ListQueuedDelegations(ctx)
	if err != nil || len(queue) != 1 {
		t.Fatalf("queued records = %v, %v", queue, err)
	}
	record, err := db.ClaimDelegation(ctx, queue[0].ID, queue[0].Version, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const conclusion = "The selected task failed"
	ref := delegation.EvidenceRef{Kind: delegation.EvidenceStatus, TaskID: task.TaskID}
	record, err = db.FinishDelegation(ctx, record.ID, delegation.StatusRunning, delegation.Outcome{
		Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted, Result: &delegation.Result{
			Summary: conclusion, NeedsUser: true, ReadEvidence: []delegation.EvidenceRef{ref}, Evidence: []delegation.EvidenceRef{ref},
		},
	}, time.Now())
	if err != nil || record.Result == nil {
		t.Fatalf("finish rule analysis = %+v, %v", record, err)
	}
	watermark, err := db.ConversationReportWatermark(ctx, conversationID)
	if err != nil {
		t.Fatal(err)
	}
	core, err := New(&captureProvider{}, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, conversationID); err != nil {
		t.Fatal(err)
	}
	deviceCurrent := true
	access := requestctx.Access{ConversationID: conversationID, GroupID: session.GroupID, PrincipalID: principalID,
		FaceScopes: scopes, RuleAnalysis: true, ToolDetailMode: protocol.FaceDetailModeSummary,
		CheckRuleAnalysisDevice: func(_ context.Context, hand, tool, workspaceDigest, contractDigest string) bool {
			if hand != task.HandID || tool != task.Tool || workspaceDigest != workspace || contractDigest != "" {
				t.Fatalf("check bound to wrong device/task: %s %s %s %s", hand, tool, workspaceDigest, contractDigest)
			}
			return deviceCurrent
		},
	}
	ctx = WithChatReportWatermark(requestctx.WithAccess(ctx, func(context.Context) (requestctx.Access, error) {
		return access, nil
	}), watermark)
	original := "检查报告 " + record.ReportID + "."
	transformed := "检查会话状态"
	prepare := func(ctx context.Context, selected, raw string) modelPreflight {
		t.Helper()
		frozen, err := core.freezeChatReports(ctx, selected, raw)
		if err != nil {
			t.Fatal(err)
		}
		preflight, err := core.preflightModelRequest(frozen, core.newChatMeta(frozen))
		if err != nil {
			t.Fatal(err)
		}
		return preflight
	}
	findAudit := func(preflight modelPreflight) (reports.ContextReportRef, bool) {
		for _, item := range preflight.reports.audit.Reports {
			if item.ID == record.ReportID {
				return item, true
			}
		}
		return reports.ContextReportRef{}, false
	}
	for _, preflight := range []modelPreflight{
		prepare(ctx, original, transformed),
		prepare(WithChatReportWatermark(ctx, watermark-1), transformed, original),
	} {
		if _, exists := findAudit(preflight); exists || strings.Contains(reportUserContent(preflight.request), conclusion) {
			t.Fatalf("unexpected explicit rule report in audit: %+v", preflight.reports.audit)
		}
	}
	access.RuleAnalysis = false
	if _, exists := findAudit(prepare(ctx, transformed, original)); exists {
		t.Fatal("unnegotiated Face gained model report access")
	}
	access.RuleAnalysis = true
	full := prepare(ctx, transformed, original)
	fullAudit, exists := findAudit(full)
	if !exists || !strings.Contains(reportUserContent(full.request), conclusion) || strings.Contains(full.request.System, conclusion) || strings.Contains(full.request.System, record.ReportID) {
		t.Fatalf("matching raw user input did not include verified conclusion: %+v", full.reports.audit)
	}
	deviceCurrent = false
	narrowed := prepare(ctx, transformed, original)
	shallowAudit, exists := findAudit(narrowed)
	if !exists || shallowAudit.Digest == fullAudit.Digest || strings.Contains(reportUserContent(narrowed.request), conclusion) || !strings.Contains(reportUserContent(narrowed.request), record.ReportID) || narrowed.fingerprint.SystemDigest != full.fingerprint.SystemDigest {
		t.Fatalf("changed contract did not fall back to the auditable status summary: %+v", narrowed.reports.audit)
	}
}
