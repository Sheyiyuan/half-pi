package store

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

func TestRuleAnalysisGrantRequiresCurrentOwnerAndIsIdempotent(t *testing.T) {
	s, rule, request, _ := newRuleAnalysisTest(t, 1)
	ctx := t.Context()
	other, err := s.AddFaceToken("other-rules-manager", analysisScopes())
	if err != nil {
		t.Fatal(err)
	}
	wrong := request
	wrong.PrincipalID = strconv.FormatInt(other.ID, 10)
	if _, err := s.SetRuleAnalysis(ctx, wrong); !errors.Is(err, rules.ErrAnalysisForbidden) {
		t.Fatalf("unrelated principal = %v", err)
	}
	wrong = request
	wrong.HandID = "other-hand"
	if _, err := s.SetRuleAnalysis(ctx, wrong); !errors.Is(err, rules.ErrAnalysisInvalid) {
		t.Fatalf("incorrect Hand = %v", err)
	}
	grant, err := s.SetRuleAnalysis(ctx, request)
	if err != nil || !grant.Enabled || grant.Revision != 1 || grant.RuleID != rule.ID {
		t.Fatalf("grant = %+v, %v", grant, err)
	}
	repeated, err := s.SetRuleAnalysis(ctx, request)
	if err != nil || repeated != grant {
		t.Fatalf("grant replay = %+v, %v", repeated, err)
	}
	wrong = request
	wrong.AllowResult = !request.AllowResult
	if _, err := s.SetRuleAnalysis(ctx, wrong); !errors.Is(err, rules.ErrAnalysisConflict) {
		t.Fatalf("reused request with changed grant = %v", err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER inject_disable_failure BEFORE UPDATE OF enabled ON rule_configs
		BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableRule(ctx, time.Now()); err == nil {
		t.Fatal("expected a failure while disabling the rule")
	}
	assertAnalysisEnabled(t, s, rule.ID, true)
	if _, err := s.db.Exec(`DROP TRIGGER inject_disable_failure`); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableRule(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureRule(ctx, rule, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertAnalysisEnabled(t, s, rule.ID, false)
	var audits int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'rule_analysis_authorization'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("expected one authorization audit, got %d, %v", audits, err)
	}
}

func TestRuleAnalysisConcurrentAdmissionAndRestart(t *testing.T) {
	s, rule, request, tasks := newRuleAnalysisTest(t, 3)
	ctx := t.Context()
	createAnalysisSources(t, s, tasks[:1])
	request.AllowResult = true
	if _, err := s.SetRuleAnalysis(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE remote_tasks SET detail_mode = ?, workspace_digest = ?, contract_digest = ? WHERE task_id = ?`,
		protocol.FaceDetailModeTransparent, request.WorkspaceDigest, lifecycle.HashString("test contract"), tasks[1].TaskID); err != nil {
		t.Fatal(err)
	}
	createAnalysisSources(t, s, tasks[1:])
	for _, statement := range []string{
		`BEFORE INSERT ON security_decisions WHEN NEW.action_kind = 'rule_analysis_admission'`,
		`BEFORE INSERT ON rule_analysis_runs`,
		`BEFORE UPDATE OF cursor ON rule_analysis_grants`,
	} {
		if _, err := s.db.Exec(`CREATE TRIGGER inject_analysis_failure ` + statement + ` BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
			t.Fatal(err)
		}
		if processed, err := s.EvaluateRuleAnalysis(ctx, time.Now(), rules.EvaluationBatch); err == nil || processed != 0 {
			t.Fatalf("admit with failure at %s: %d, %v", statement, processed, err)
		}
		assertAnalysisCounts(t, s, rule.ID, 1, 0, 0)
		if _, err := s.db.Exec(`DROP TRIGGER inject_analysis_failure`); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		processed int
		err       error
	}
	done := make(chan result, 4)
	for range cap(done) {
		go func() {
			processed, err := s.EvaluateRuleAnalysis(ctx, time.Now(), rules.EvaluationBatch)
			done <- result{processed: processed, err: err}
		}()
	}
	processed := 0
	for range cap(done) {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		processed += r.processed
	}
	if processed != 2 {
		t.Fatalf("expected both new sources consumed once, got %d", processed)
	}
	assertAnalysisCounts(t, s, rule.ID, 3, 2, 1)
	assertAnalysisDispositions(t, s, "queued", "rule_active")
	queued, err := s.ListQueuedDelegations(ctx)
	if err != nil || len(queued) != 1 {
		t.Fatalf("queued work = %+v, %v", queued, err)
	}
	origin := queued[0].RuleOrigin
	if origin == nil || origin.RuleID != rule.ID || origin.RuleRevision != rule.Revision || origin.GrantRevision != 1 ||
		!origin.AllowResult || !slices.Equal(queued[0].Grant.TaskIDs, []string{tasks[1].TaskID}) || queued[0].Parent.ChatID != "" {
		t.Fatalf("queued source = %+v, record = %+v", origin, queued[0])
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.ConfigureRule(ctx, rule, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.db.Exec(`UPDATE rule_analysis_grants SET cursor = 1 WHERE rule_id = ?`, rule.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.EvaluateRuleAnalysis(ctx, time.Now(), rules.EvaluationBatch); err != nil || got != 0 {
		t.Fatalf("restart replay = %d, %v", got, err)
	}
	claimed, err := reopened.ClaimDelegation(ctx, queued[0].ID, queued[0].Version, time.Now())
	if err != nil || claimed.Status != delegation.StatusRunning || claimed.RuleOrigin == nil || *claimed.RuleOrigin != *origin {
		t.Fatalf("claim persisted rule worker = %+v, %v", claimed, err)
	}
	interrupted, err := reopened.FinishDelegation(ctx, claimed.ID, delegation.StatusRunning,
		delegation.Outcome{Status: delegation.StatusInterrupted, Reason: delegation.ReasonInterrupted}, time.Now())
	if err != nil || interrupted.ReportID == "" {
		t.Fatalf("interrupt persisted claim = %+v, %v", interrupted, err)
	}
	if got, err := reopened.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || got != 0 {
		t.Fatalf("E1 scanned rule/Worker reports as new sources: %d, %v", got, err)
	}
	query := reports.Query{ConversationID: rule.ConversationID, DelegationGroupID: rule.GroupID, VisibleKinds: []reports.SubjectKind{reports.SubjectDelegation}, Limit: 1}
	withoutCapability, err := reopened.ListConversationReports(ctx, query)
	if err != nil || len(withoutCapability.Reports) != 0 || withoutCapability.HasMore {
		t.Fatalf("unnegotiated delegation reports = %+v, %v", withoutCapability, err)
	}
	query.IncludeRuleDelegations = true
	withCapability, err := reopened.ListConversationReports(ctx, query)
	if err != nil || len(withCapability.Reports) != 1 || withCapability.Reports[0].ReportID != interrupted.ReportID {
		t.Fatalf("negotiated delegation reports = %+v, %v", withCapability, err)
	}
}

func TestRuleAnalysisBudgetAndRevocation(t *testing.T) {
	s, rule, request, tasks := newRuleAnalysisTest(t, 9)
	ctx := t.Context()
	if _, err := s.SetRuleAnalysis(ctx, request); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(25 * time.Hour)
	for i, task := range tasks[:7] {
		scanAt := start.Add(time.Duration(max(0, i-1)) * time.Hour)
		if i == 1 {
			scanAt = start.Add(time.Minute)
		}
		createAnalysisSources(t, s, []remoteexec.Task{task})
		if got, err := s.EvaluateRuleAnalysis(ctx, scanAt, rules.EvaluationBatch); err != nil || got != 1 {
			t.Fatalf("source %d: processed %d, %v", i, got, err)
		}
		queued, err := s.ListQueuedDelegations(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range queued {
			if _, err := s.FinishDelegation(ctx, record.ID, delegation.StatusQueued,
				delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonWorkerFailed}, scanAt); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertAnalysisDispositions(t, s, "queued", "rate_limit", "queued", "queued", "queued", "daily_budget", "daily_budget")
	createAnalysisSources(t, s, tasks[7:8])
	if got, err := s.EvaluateRuleAnalysis(ctx, start.Add(24*time.Hour), rules.EvaluationBatch); err != nil || got != 1 {
		t.Fatalf("admission after daily reset = %d, %v", got, err)
	}
	assertAnalysisDispositions(t, s, "queued", "rate_limit", "queued", "queued", "queued", "daily_budget", "daily_budget", "queued")
	before, err := s.ListRevokedRuleDelegations(ctx, time.Now(), true)
	if err != nil || len(before) != 0 {
		t.Fatalf("active grant appears revoked: %+v, %v", before, err)
	}
	expired, err := s.ListRevokedRuleDelegations(ctx, request.ExpiresAt.Add(time.Second), true)
	if err != nil || len(expired) != 1 {
		t.Fatalf("expired grant did not revoke the queued worker: %+v, %v", expired, err)
	}
	createAnalysisSources(t, s, tasks[8:])
	principal, err := strconv.ParseInt(rule.PrincipalID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveFaceToken(principal); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddFaceToken("analysis-owner", analysisScopes()); err != nil {
		t.Fatal(err)
	}
	revoked, err := s.ListRevokedRuleDelegations(ctx, time.Now(), true)
	if err != nil || len(revoked) != 1 || revoked[0].Status != delegation.StatusQueued {
		t.Fatalf("revoked queued worker = %+v, %v", revoked, err)
	}
	if _, err := s.ClaimDelegation(ctx, revoked[0].ID, revoked[0].Version, time.Now()); !errors.Is(err, delegation.ErrForbidden) {
		t.Fatalf("claim after same-label replacement = %v", err)
	}
	if got, err := s.EvaluateRuleAnalysis(ctx, start.Add(24*time.Hour), rules.EvaluationBatch); err != nil || got != 1 {
		t.Fatalf("check pending trigger after grant revocation = %d, %v", got, err)
	}
	assertAnalysisDispositions(t, s, "queued", "rate_limit", "queued", "queued", "queued", "daily_budget", "daily_budget", "queued", "permission_revoked")
	if _, err := s.RequestDelegationCancel(ctx, rule.ConversationID, revoked[0].ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if page := listRuleReports(t, s, rule); len(page.Reports) != 9 {
		t.Fatalf("basic rule reports after losing the grant = %+v", page)
	}
}

func analysisScopes() []protocol.FaceScope {
	return []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeChat, protocol.FaceScopeRulesManage}
}

func newRuleAnalysisTest(t *testing.T, count int) (*Store, rules.Rule, rules.AnalysisRequest, []remoteexec.Task) {
	t.Helper()
	s, rule, now := newRuleTest(t)
	principal, err := s.AddFaceToken("analysis-owner", analysisScopes())
	if err != nil {
		t.Fatal(err)
	}
	rule.PrincipalID, rule.ExpiresAt = strconv.FormatInt(principal.ID, 10), now.Add(72*time.Hour)
	var tasks []remoteexec.Task
	for i := range count {
		task := createRuleTask(t, s, rule, fmt.Sprintf("analysis-%d", i))
		tasks = append(tasks, task)
		rule.TaskIDs = append(rule.TaskIDs, task.TaskID)
	}
	if err := s.ConfigureRule(t.Context(), rule, now); err != nil {
		t.Fatal(err)
	}
	return s, rule, rules.AnalysisRequest{RuleID: rule.ID, PrincipalID: rule.PrincipalID, ConversationID: rule.ConversationID,
		GroupID: rule.GroupID, HandID: rule.HandID, RequestID: "authorize-analysis", Enabled: true,
		WorkspaceDigest: lifecycle.HashString("test workspace"), ExpiresAt: now.Add(60 * time.Hour)}, tasks
}

func createAnalysisSources(t *testing.T, s *Store, tasks []remoteexec.Task) {
	t.Helper()
	for _, task := range tasks {
		commitRuleTask(t, s, task, protocol.TaskFailed, time.Now())
	}
	if n, err := s.EvaluateRule(t.Context(), time.Now(), rules.EvaluationBatch); err != nil || n != len(tasks) {
		t.Fatalf("commit analysis sources = %d, expected %d, err=%v", n, len(tasks), err)
	}
}

func assertAnalysisEnabled(t *testing.T, s *Store, ruleID string, want bool) {
	t.Helper()
	var enabled bool
	if err := s.db.QueryRow(`SELECT enabled FROM rule_analysis_grants WHERE rule_id = ?`, ruleID).Scan(&enabled); err != nil || enabled != want {
		t.Fatalf("grant enabled = %t, expected %t, err = %v", enabled, want, err)
	}
}

func assertAnalysisCounts(t *testing.T, s *Store, ruleID string, wantCursor, wantRuns, wantDelegations int) {
	t.Helper()
	var cursor, runs, delegations, audits int
	if err := s.db.QueryRow(`SELECT cursor, (SELECT COUNT(*) FROM rule_analysis_runs),
		(SELECT COUNT(*) FROM delegations), (SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'rule_analysis_admission')
		FROM rule_analysis_grants WHERE rule_id = ?`, ruleID).Scan(&cursor, &runs, &delegations, &audits); err != nil ||
		cursor != wantCursor || runs != wantRuns || delegations != wantDelegations || audits != wantDelegations {
		t.Fatalf("analysis cursor=%d rows=%d delegations=%d audits=%d expected %d/%d/%d/%d, err=%v",
			cursor, runs, delegations, audits, wantCursor, wantRuns, wantDelegations, wantDelegations, err)
	}
}

func assertAnalysisDispositions(t *testing.T, s *Store, want ...string) {
	t.Helper()
	rows, err := s.db.Query(`SELECT a.disposition FROM rule_analysis_runs a JOIN rule_triggers r ON a.trigger_id = r.id ORDER BY r.sequence`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var dispositions []string
	for rows.Next() {
		var disposition string
		if err := rows.Scan(&disposition); err != nil {
			t.Fatal(err)
		}
		dispositions = append(dispositions, disposition)
	}
	if err := rows.Err(); err != nil || !slices.Equal(dispositions, want) {
		t.Fatalf("dispositions = %v, expected %v, err=%v", dispositions, want, err)
	}
}
