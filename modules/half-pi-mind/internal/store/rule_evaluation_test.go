package store

import (
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

var ruleReadScopes = []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}

func TestRuleEvaluatesOnlyCommittedSelectedHandFailures(t *testing.T) {
	s, rule, now := newRuleTest(t)
	ctx := t.Context()
	old := createRuleTask(t, s, rule, "existing-failure")
	first := createRuleTask(t, s, rule, "matched-first")
	second := createRuleTask(t, s, rule, "matched-second")
	cancelled := createRuleTask(t, s, rule, "cancelled")
	legacy := createRuleTask(t, s, rule, "legacy")
	unselected := createRuleTask(t, s, rule, "unselected")
	otherHand := rule
	otherHand.HandID = "other-hand"
	otherDevice := createRuleTask(t, s, otherHand, "other-device")
	otherConversation := rule
	otherConversation.ConversationID = "rule-other-conversation"
	if err := s.CreateSession(rule.GroupID, otherConversation.ConversationID); err != nil {
		t.Fatal(err)
	}
	otherSession := createRuleTask(t, s, otherConversation, "other-session")
	for _, outsider := range []remoteexec.Task{otherDevice, otherSession} {
		invalid := rule
		invalid.TaskIDs = []string{outsider.TaskID}
		if err := s.ConfigureRule(ctx, invalid, now); !errors.Is(err, rules.ErrForbidden) {
			t.Fatalf("configure outsider %q = %v", outsider.TaskID, err)
		}
	}
	commitRuleTask(t, s, old, protocol.TaskFailed, now.Add(-time.Minute))
	rule.TaskIDs = []string{old.TaskID, first.TaskID, second.TaskID, cancelled.TaskID, legacy.TaskID}
	if err := s.ConfigureRule(ctx, rule, now); err != nil {
		t.Fatal(err)
	}
	firstFinished := now.Add(-time.Minute).Truncate(time.Millisecond)
	secondFinished := now.Add(-2 * time.Minute).Truncate(time.Millisecond)
	commitRuleTask(t, s, first, protocol.TaskFailed, firstFinished)
	commitRuleTask(t, s, otherDevice, protocol.TaskFailed, now)
	commitRuleTask(t, s, otherSession, protocol.TaskFailed, now)
	commitRuleTask(t, s, second, protocol.TaskFailed, secondFinished)
	commitRuleTask(t, s, cancelled, protocol.TaskCancelled, now)
	commitRuleTask(t, s, legacy, protocol.TaskFailed, now)
	commitRuleTask(t, s, unselected, protocol.TaskFailed, now)
	if _, err := s.db.Exec(`UPDATE remote_tasks SET terminal_source = '' WHERE task_id = ?`, legacy.TaskID); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{2, 2, 2, 0} {
		if processed, err := s.EvaluateRule(ctx, time.Now(), 2); err != nil || processed != want {
			t.Fatalf("scan processed %d, want %d, err = %v", processed, want, err)
		}
	}
	page := listRuleReports(t, s, rule)
	if len(page.Reports) != 2 {
		t.Fatalf("matches = %+v", page)
	}
	for i, want := range []struct {
		task     remoteexec.Task
		finished time.Time
	}{{first, firstFinished}, {second, secondFinished}} {
		report := page.Reports[i]
		if report.ReportKind != reports.KindRuleMatch || report.Outcome != reports.OutcomeFailed || !report.NeedsAction ||
			!report.FinishedAt.Equal(want.finished) || !slices.Equal(report.Evidence, []reports.EvidenceRef{{Kind: reports.EvidenceTaskStatus, ID: want.task.TaskID}}) {
			t.Fatalf("match %d = %+v", i, report)
		}
		trigger, err := s.GetRuleTrigger(ctx, report.SubjectID)
		if err != nil || trigger.RuleID != rule.ID || trigger.RuleRevision != rule.Revision || trigger.SourceReportID == "" ||
			trigger.TaskID != want.task.TaskID || trigger.HandID != rule.HandID || trigger.GroupID != rule.GroupID {
			t.Fatalf("trigger %d = %+v, %v", i, trigger, err)
		}
	}
	query := reports.Query{ConversationID: rule.ConversationID, RuleGroupID: rule.GroupID, VisibleKinds: []reports.SubjectKind{reports.SubjectRuleTrigger}, Limit: 1}
	pageWithMore, err := s.ListConversationReports(ctx, query)
	if err != nil || !pageWithMore.HasMore || len(pageWithMore.Reports) != 1 || pageWithMore.Reports[0].ReportID != page.Reports[1].ReportID {
		t.Fatalf("latest page = %+v, %v", pageWithMore, err)
	}
	query.Before = page.Reports[1].ReportID
	older, err := s.ListConversationReports(ctx, query)
	if err != nil || older.HasMore || len(older.Reports) != 1 || older.Reports[0].ReportID != page.Reports[0].ReportID {
		t.Fatalf("older page = %+v, %v", older, err)
	}
	query.RuleGroupID = "other-group"
	if _, err := s.ListConversationReports(ctx, query); !errors.Is(err, reports.ErrInvalidCursor) {
		t.Fatalf("accept rule cursor with unrelated group: %v", err)
	}
	query.RuleGroupID, query.VisibleKinds = rule.GroupID, []reports.SubjectKind{reports.SubjectTask}
	if _, err := s.ListConversationReports(ctx, query); !errors.Is(err, reports.ErrInvalidCursor) {
		t.Fatalf("accept rule cursor without matching subject permission: %v", err)
	}
	if err := s.DeleteRemoteTask(second.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRuleTrigger(ctx, page.Reports[1].SubjectID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("read trigger with removed task: %v", err)
	}
	if visible := listRuleReports(t, s, rule); len(visible.Reports) != 1 || visible.Reports[0].ReportID != page.Reports[0].ReportID {
		t.Fatalf("visible reports after source task deletion = %+v", visible)
	}
}

func TestRuleMatchTriggerReportAndCursorRollbackAndRestart(t *testing.T) {
	s, rule, now := newRuleTest(t)
	ctx := t.Context()
	one := createRuleTask(t, s, rule, "first-task")
	two := createRuleTask(t, s, rule, "second-task")
	rule.TaskIDs = []string{one.TaskID, two.TaskID}
	if err := s.ConfigureRule(ctx, rule, now); err != nil {
		t.Fatal(err)
	}
	commitRuleTask(t, s, one, protocol.TaskFailed, now)
	for _, statement := range []string{
		`BEFORE INSERT ON rule_triggers`,
		`BEFORE INSERT ON conversation_reports WHEN NEW.subject_kind = 'rule_trigger'`,
		`BEFORE UPDATE OF cursor ON rule_configs`,
	} {
		if _, err := s.db.Exec(`CREATE TRIGGER injected_rule_failure ` + statement + ` BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
			t.Fatal(err)
		}
		if processed, err := s.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err == nil || processed != 0 {
			t.Fatalf("scan with %q = %d, %v", statement, processed, err)
		}
		var cursor, triggers, derived int
		if err := s.db.QueryRow(`SELECT cursor, (SELECT COUNT(*) FROM rule_triggers),
			(SELECT COUNT(*) FROM conversation_reports WHERE subject_kind = 'rule_trigger') FROM rule_configs WHERE id = ?`, rule.ID).
			Scan(&cursor, &triggers, &derived); err != nil || cursor != 0 || triggers != 0 || derived != 0 {
			t.Fatalf("partial commit after %q: %d triggers, %d reports, cursor %d, err=%v", statement, triggers, derived, cursor, err)
		}
		if _, err := s.db.Exec(`DROP TRIGGER injected_rule_failure`); err != nil {
			t.Fatal(err)
		}
	}
	if processed, err := s.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || processed != 1 {
		t.Fatalf("retry = %d, %v", processed, err)
	}
	before := listRuleReports(t, s, rule)
	if len(before.Reports) != 1 {
		t.Fatalf("before restart = %+v", before)
	}
	commitRuleTask(t, s, one, protocol.TaskFailed, now)
	commitRuleTask(t, s, two, protocol.TaskFailed, now)
	// 回放已提交来源并丢弃未扫描的唤醒事件。
	if _, err := s.db.Exec(`UPDATE rule_configs SET cursor = 0 WHERE id = ?`, rule.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	slices.Reverse(rule.TaskIDs)
	if err := reopened.ConfigureRule(ctx, rule, time.Now()); err != nil {
		t.Fatal(err)
	}
	if processed, err := reopened.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || processed != 2 {
		t.Fatalf("replay = %d, %v", processed, err)
	}
	page := listRuleReports(t, reopened, rule)
	if len(page.Reports) != 2 || page.Reports[0].ReportID != before.Reports[0].ReportID || page.Reports[1].Evidence[0].ID != two.TaskID {
		t.Fatalf("after restart = %+v", page)
	}
	if processed, err := reopened.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || processed != 0 {
		t.Fatalf("empty scan = %d, %v", processed, err)
	}
}

func TestRuleActivationRevisionAndRevocation(t *testing.T) {
	s, rule, now := newRuleTest(t)
	ctx := t.Context()
	revoked := createRuleTask(t, s, rule, "revoked")
	newScope := createRuleTask(t, s, rule, "later")
	rule.TaskIDs = []string{revoked.TaskID}
	withoutTaskRead, err := s.AddFaceToken("no-task-rule-owner", []protocol.FaceScope{protocol.FaceScopeSessionsRead})
	if err != nil {
		t.Fatal(err)
	}
	invalid := rule
	invalid.PrincipalID = strconv.FormatInt(withoutTaskRead.ID, 10)
	if err := s.ConfigureRule(ctx, invalid, now); !errors.Is(err, rules.ErrForbidden) {
		t.Fatalf("configure with missing scope = %v", err)
	}
	if err := s.ConfigureRule(ctx, rule, now); err != nil {
		t.Fatal(err)
	}
	boundID, err := strconv.ParseInt(rule.PrincipalID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveFaceToken(boundID); err != nil {
		t.Fatal(err)
	}
	replacement, err := s.AddFaceToken("rule-owner", ruleReadScopes)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.ID == boundID {
		t.Fatal("replacement inherited ID")
	}
	commitRuleTask(t, s, revoked, protocol.TaskFailed, now)
	if processed, err := s.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || processed != 1 {
		t.Fatalf("revoked scan = %d, %v", processed, err)
	}
	if page := listRuleReports(t, s, rule); len(page.Reports) != 0 {
		t.Fatalf("revoked owner generated reports: %+v", page)
	}
	updated := rule
	updated.PrincipalID = strconv.FormatInt(replacement.ID, 10)
	updated.TaskIDs = []string{revoked.TaskID, newScope.TaskID}
	if err := s.ConfigureRule(ctx, updated, time.Now()); !errors.Is(err, rules.ErrRevisionConflict) {
		t.Fatalf("changed scope at the same revision: %v", err)
	}
	updated.Revision++
	if err := s.ConfigureRule(ctx, updated, time.Now()); err != nil {
		t.Fatal(err)
	}
	if processed, err := s.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || processed != 0 {
		t.Fatalf("new revision replayed existing reports: %d, %v", processed, err)
	}
	commitRuleTask(t, s, newScope, protocol.TaskFailed, now)
	if processed, err := s.EvaluateRule(ctx, updated.ExpiresAt, rules.EvaluationBatch); err != nil || processed != 0 {
		t.Fatalf("expired rule scan = %d, %v", processed, err)
	}
	if err := s.DisableRule(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRule(ctx, updated.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("get disabled rule = %v", err)
	}
	if err := s.ConfigureRule(ctx, updated, time.Now()); err != nil {
		t.Fatal(err)
	}
	if processed, err := s.EvaluateRule(ctx, time.Now(), rules.EvaluationBatch); err != nil || processed != 0 {
		t.Fatalf("re-enabled rule replayed existing reports: %d, %v", processed, err)
	}
}

func newRuleTest(t *testing.T) (*Store, rules.Rule, time.Time) {
	t.Helper()
	s := newTestStore(t)
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const conversation = "rule-conversation"
	if err := s.CreateSession(group.ID, conversation); err != nil {
		t.Fatal(err)
	}
	principal, err := s.AddFaceToken("rule-owner", ruleReadScopes)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	return s, rules.Rule{ID: "test-rule", Revision: 1, ConversationID: conversation, GroupID: group.ID,
		HandID: "rule-hand", PrincipalID: strconv.FormatInt(principal.ID, 10), ExpiresAt: now.Add(time.Hour)}, now
}

func createRuleTask(t *testing.T, s *Store, rule rules.Rule, id string) remoteexec.Task {
	t.Helper()
	created := time.Now().Add(-time.Hour)
	task := remoteexec.Task{TaskID: id, SessionID: rule.ConversationID, HandID: rule.HandID,
		Tool: "exec_command", CreatedAt: created, UpdatedAt: created, StartedAt: created, Status: protocol.TaskRunning}
	if err := s.CreateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	return task
}

func commitRuleTask(t *testing.T, s *Store, task remoteexec.Task, status protocol.TaskStatus, finished time.Time) {
	t.Helper()
	task.Status, task.FinishedAt, task.UpdatedAt = status, finished, finished
	if _, err := s.CommitRemoteTask(t.Context(), task, remoteexec.TaskObservationHand); err != nil {
		t.Fatal(err)
	}
}

func listRuleReports(t *testing.T, s *Store, rule rules.Rule) reports.Page {
	t.Helper()
	page, err := s.ListConversationReports(t.Context(), reports.Query{ConversationID: rule.ConversationID,
		RuleGroupID: rule.GroupID, VisibleKinds: []reports.SubjectKind{reports.SubjectRuleTrigger}, Limit: 10})
	if err != nil {
		t.Fatalf("list rule reports: %v", err)
	}
	return page
}
