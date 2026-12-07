package store

import (
	"errors"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func createReportConversation(t *testing.T, s *Store, id string) {
	t.Helper()
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(group.ID, id); err != nil {
		t.Fatal(err)
	}
}

func TestConversationReportsFilterBeforePaginationAndValidateAnchor(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	createReportConversation(t, s, "report-session")
	createReportConversation(t, s, "other-session")
	query := reports.Query{ConversationID: "report-session", VisibleKinds: []reports.SubjectKind{reports.SubjectTask}, Limit: 1}
	if empty, err := s.ListConversationReports(ctx, query); err != nil || empty.Reports == nil || len(empty.Reports) != 0 || empty.HasMore {
		t.Fatalf("empty page = %+v, %v", empty, err)
	}
	now := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	insert := func(session, id string, kind reports.SubjectKind) reports.Report {
		t.Helper()
		draft := reports.Report{
			ConversationID: session, SubjectKind: kind, SubjectID: id,
			ReportKind: reports.KindTaskTerminal, Outcome: reports.OutcomeSucceeded, CreatedAt: now, FinishedAt: now,
		}
		if kind == reports.SubjectApproval {
			draft.ReportKind, draft.Outcome, draft.NeedsAction = reports.KindApprovalActionRequired, reports.OutcomeExpired, true
		}
		report, created, err := insertConversationReport(ctx, tx, draft)
		if err != nil || !created {
			t.Fatalf("insert report = %+v, %t, %v", report, created, err)
		}
		duplicate, created, err := insertConversationReport(ctx, tx, draft)
		if err != nil || created || duplicate.ReportID != report.ReportID || duplicate.Sequence != report.Sequence {
			t.Fatalf("duplicate report = %+v, %t, %v", duplicate, created, err)
		}
		return report
	}
	old := insert("report-session", "task-old", reports.SubjectTask)
	hidden := insert("report-session", "approval-hidden", reports.SubjectApproval)
	newer := insert("report-session", "task-new", reports.SubjectTask)
	other := insert("other-session", "task-other-session", reports.SubjectTask)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	assertPage := func(query reports.Query, id string, hasMore bool) {
		t.Helper()
		page, err := s.ListConversationReports(ctx, query)
		if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != id || page.HasMore != hasMore {
			t.Fatalf("query %+v = %+v, %v", query, page, err)
		}
	}
	assertPage(query, newer.ReportID, true)
	query.Before = newer.ReportID
	assertPage(query, old.ReportID, false)
	query.Before, query.After = "", old.ReportID
	assertPage(query, newer.ReportID, false)
	for _, report := range []reports.Report{hidden, other} {
		query.After = report.ReportID
		if _, err := s.ListConversationReports(ctx, query); !errors.Is(err, reports.ErrInvalidCursor) {
			t.Fatalf("expected invalid cursor for %q, got %v", report.SubjectID, err)
		}
	}
}

func TestRemoteTaskTerminalReportAtomicAndCorrectsProvisionalSnapshot(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	const session = "remote-report-session"
	createReportConversation(t, s, session)
	now := time.Now().Truncate(time.Millisecond)
	task := remoteexec.Task{
		TaskID: "task-to-reconcile", SessionID: session, HandID: "hand", Tool: "exec_command", ArgsDigest: "digest",
		DetailMode: protocol.FaceDetailModeTransparent, Status: protocol.TaskSucceeded,
		CreatedAt: now, UpdatedAt: now, Stale: true,
	}
	if err := s.CreateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_report BEFORE INSERT ON conversation_reports BEGIN SELECT RAISE(ABORT, 'injected write failure'); END`); err != nil {
		t.Fatal(err)
	}
	expected := task
	expected.Status, expected.Stale, expected.Error = protocol.TaskFailed, false, "sensitive internal error"
	expected.StartedAt, expected.FinishedAt, expected.UpdatedAt = now, now.Add(time.Second), now.Add(time.Second)
	if _, err := s.CommitRemoteTask(ctx, expected, remoteexec.TaskObservationHand); err == nil {
		t.Fatal("terminal snapshot committed despite report write failure")
	}
	current, err := s.GetRemoteTask(task.TaskID)
	if err != nil || current.Status != task.Status || current.ConfirmedTerminal() || !current.Stale {
		t.Fatalf("rolled-back snapshot = %+v, %v", current, err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER fail_report`); err != nil {
		t.Fatal(err)
	}
	hints := make(chan reports.Report, 1)
	release := s.SubscribeConversationReports(func(report reports.Report) { hints <- report })
	defer release()
	terminal, err := s.CommitRemoteTask(ctx, expected, remoteexec.TaskObservationHand)
	if err != nil || terminal.Status != protocol.TaskFailed || terminal.Stale || terminal.TerminalSource != remoteexec.TaskObservationHand {
		t.Fatalf("terminal snapshot = %+v, %v", terminal, err)
	}
	var hint reports.Report
	select {
	case hint = <-hints:
	case <-time.After(time.Second):
		t.Fatal("expected report change after commit")
	}
	if _, err := s.CommitRemoteTask(ctx, expected, remoteexec.TaskObservationHand); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CommitRemoteTask(ctx, task, remoteexec.TaskObservationLocal); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListConversationReports(ctx, reports.Query{ConversationID: session, VisibleKinds: []reports.SubjectKind{reports.SubjectTask}, Limit: 10})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != hint.ReportID ||
		hint.Outcome != reports.OutcomeFailed || !hint.NeedsAction || len(hint.Evidence) != 2 {
		t.Fatalf("committed page = %+v, hint = %+v, err = %v", page, hint, err)
	}
}

func TestLegacyTerminalTaskDoesNotGenerateReportOnRefresh(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	const session = "legacy-session"
	createReportConversation(t, s, session)
	now := time.Now().Truncate(time.Millisecond)
	legacy := remoteexec.Task{
		TaskID: "legacy-final", SessionID: session, HandID: "hand", Tool: "exec_command", ArgsDigest: "digest",
		Status: protocol.TaskSucceeded, CreatedAt: now, FinishedAt: now, UpdatedAt: now, Stale: true,
	}
	if err := s.CreateRemoteTask(legacy); err != nil {
		t.Fatal(err)
	}
	dbPath := s.path
	for _, sql := range []string{
		`DROP INDEX idx_remote_tasks_reconcile`, `ALTER TABLE remote_tasks DROP COLUMN reconcile_failures`,
		`ALTER TABLE remote_tasks DROP COLUMN reconcile_at`, `ALTER TABLE remote_tasks DROP COLUMN terminal_source`,
		`DROP TABLE conversation_reports`,
	} {
		if _, err := s.db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	legacy.Stale = false
	refreshed, err := reopened.CommitRemoteTask(ctx, legacy, remoteexec.TaskObservationHand)
	if err != nil || !refreshed.ConfirmedTerminal() || refreshed.Stale {
		t.Fatalf("refreshed legacy task = %+v, %v", refreshed, err)
	}
	page, err := reopened.ListConversationReports(ctx, reports.Query{ConversationID: session, VisibleKinds: []reports.SubjectKind{reports.SubjectTask}, Limit: 1})
	if err != nil || len(page.Reports) != 0 {
		t.Fatalf("migrated reports = %+v, %v", page, err)
	}
}
