package store

import (
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

func TestExplicitRuleAnalysisReportWatermarkAndActualEvidence(t *testing.T) {
	s, rule, request, tasks := newRuleAnalysisTest(t, 1)
	ctx := t.Context()
	request.AllowResult = true
	grant, err := s.SetRuleAnalysis(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	task := tasks[0]
	contract := lifecycle.HashString("rule context contract")
	if _, err := s.db.Exec(`UPDATE remote_tasks SET detail_mode = ?, workspace_digest = ?, contract_digest = ? WHERE task_id = ?`,
		protocol.FaceDetailModeTransparent, request.WorkspaceDigest, contract, task.TaskID); err != nil {
		t.Fatal(err)
	}
	createAnalysisSources(t, s, tasks)
	if count, err := s.EvaluateRuleAnalysis(ctx, time.Now(), rules.EvaluationBatch); err != nil || count != 1 {
		t.Fatalf("evaluate analysis = %d, %v", count, err)
	}
	queued, err := s.ListQueuedDelegations(ctx)
	if err != nil || len(queued) != 1 {
		t.Fatalf("queued = %v, %v", queued, err)
	}
	claimed, err := s.ClaimDelegation(ctx, queued[0].ID, queued[0].Version, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.ConversationReportWatermark(ctx, rule.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	status := delegation.EvidenceRef{TaskID: task.TaskID, Kind: delegation.EvidenceStatus}
	result := delegation.EvidenceRef{TaskID: task.TaskID, Kind: delegation.EvidenceResult}
	finished, err := s.FinishDelegation(ctx, claimed.ID, delegation.StatusRunning, delegation.Outcome{
		Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted, Result: &delegation.Result{
			Summary: "Observed a failure", NeedsUser: true,
			Evidence: []delegation.EvidenceRef{status}, ReadEvidence: []delegation.EvidenceRef{status, result},
		},
	}, time.Now())
	if err != nil || finished.Result == nil || finished.ReportID == "" {
		t.Fatalf("finish = %+v, %v", finished, err)
	}
	after, err := s.ConversationReportWatermark(ctx, rule.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []struct {
		group     string
		watermark int64
		id        string
	}{
		{rule.GroupID, before, finished.ReportID},
		{"other-group", after, finished.ReportID},
		{rule.GroupID, after, finished.ID},
	} {
		got, err := s.ExplicitRuleAnalysisReports(ctx, rule.ConversationID, query.group, query.watermark, []string{query.id})
		if err != nil || len(got) != 0 {
			t.Fatalf("unexpected model report for %+v: %+v, %v", query, got, err)
		}
	}
	reports, err := s.ExplicitRuleAnalysisReports(ctx, rule.ConversationID, rule.GroupID, after, []string{finished.ReportID})
	if err != nil || len(reports) != 1 || reports[0].ReportID != finished.ReportID {
		t.Fatalf("explicit records = %+v, %v", reports, err)
	}
	if evidence, err := s.ReadRuleAnalysisConclusion(ctx, reports[0], rule.GroupID, false, time.Now()); err != nil || evidence != nil {
		t.Fatalf("a status-only viewer saw a result-based conclusion: %+v, %v", evidence, err)
	}
	evidence, err := s.ReadRuleAnalysisConclusion(ctx, reports[0], rule.GroupID, true, time.Now())
	if err != nil || evidence == nil || evidence.WorkspaceDigest != request.WorkspaceDigest ||
		evidence.ContractDigest != contract || evidence.Tool != task.Tool || evidence.HandID != task.HandID ||
		evidence.Summary != finished.Result.Summary || !evidence.NeedsAction {
		t.Fatalf("authorized conclusion = %+v, %v", evidence, err)
	}
	request.RequestID, request.ExpectedRevision = "revoke-analysis", grant.Revision
	request.Enabled, request.AllowResult, request.ExpiresAt = false, false, time.Time{}
	if _, err := s.SetRuleAnalysis(ctx, request); err != nil {
		t.Fatal(err)
	}
	if evidence, err = s.ReadRuleAnalysisConclusion(ctx, reports[0], rule.GroupID, true, time.Now()); err != nil || evidence != nil {
		t.Fatalf("a revoked grant retained its conclusion: %+v, %v", evidence, err)
	}
}
