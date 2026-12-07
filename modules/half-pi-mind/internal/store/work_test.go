package store

import (
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func TestWorkAdmissionPersistsOrderedSourcesAndReplaysAtCapacity(t *testing.T) {
	db, input := newWorkFixture(t)
	input.IntentDigest = input.CanonicalDigest()
	first := admitTestWork(t, db, input)
	if first.Status != work.StatusQueued || first.Version != 1 || len(first.Steps) != 2 ||
		first.Steps[0].Ordinal != work.FailedStepOrdinal || first.Steps[0].TaskID != input.FailedTaskID ||
		first.Steps[1].Ordinal != work.BaselineStepOrdinal || first.Steps[1].TaskID != input.BaselineTaskID ||
		first.Steps[0].HandID == first.Steps[1].HandID || first.Steps[0].ContractDigest != lifecycle.HashString("failed-contract") {
		t.Fatalf("unexpected work admission: %+v", first)
	}
	second := input
	second.RequestID = "second-work"
	if record := admitTestWork(t, db, second); record.ID == first.ID {
		t.Fatal("different request reused the original work")
	}
	third := input
	third.RequestID = "third-work"
	if _, err := db.AdmitWork(t.Context(), third); !errors.Is(err, work.ErrCapacity) {
		t.Fatalf("admission beyond principal capacity = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := admitTestWork(t, reopened, input); !reflect.DeepEqual(got, first) {
		t.Fatalf("different work after replay across reopen: %+v vs %+v", got, first)
	}
	changed := input
	changed.FailedTaskID, changed.IntentDigest = "other-failed-task", ""
	if _, err := reopened.AdmitWork(t.Context(), changed); !errors.Is(err, work.ErrConflict) {
		t.Fatalf("different source with same request ID = %v", err)
	}
	var audits int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'work_admission' AND resource_name = ?`, first.ID).
		Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("work admission audits = %d, %v", audits, err)
	}
	if _, err := reopened.GetWork(t.Context(), "other-conversation", first.ID); !errors.Is(err, work.ErrNotFound) {
		t.Fatalf("work lookup crossed conversation boundary: %v", err)
	}
	revoked, err := strconv.ParseInt(input.PrincipalID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.RemoveFaceToken(revoked); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.AdmitWork(t.Context(), input); !errors.Is(err, work.ErrForbidden) {
		t.Fatalf("revoked principal recovered the work through admission: %v", err)
	}
}

func TestWorkAdmissionRejectsInvalidEvidenceAndRollsBackAuditFailure(t *testing.T) {
	for _, test := range []struct {
		name  string
		query string
	}{
		{"wrong state", `UPDATE remote_tasks SET status = 'failed' WHERE task_id = ?`},
		{"non-authoritative state", `UPDATE remote_tasks SET terminal_source = '' WHERE task_id = ?`},
		{"summary evidence", `UPDATE remote_tasks SET detail_mode = 'summary' WHERE task_id = ?`},
		{"legacy contract", `UPDATE remote_tasks SET contract_digest = '' WHERE task_id = ?`},
		{"same device", `UPDATE remote_tasks SET hand_id = 'failed-hand' WHERE task_id = ?`},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, input := newWorkFixture(t)
			if _, err := db.db.Exec(test.query, input.BaselineTaskID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.AdmitWork(t.Context(), input); !errors.Is(err, work.ErrForbidden) {
				t.Fatalf("admission with %s = %v", test.name, err)
			}
		})
	}
	db, input := newWorkFixture(t)
	reader, err := db.AddFaceToken("reader", []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead})
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []work.Admission{
		{ConversationID: input.ConversationID, GroupID: input.GroupID, PrincipalID: strconv.FormatInt(reader.ID, 10),
			RequestID: input.RequestID, FailedTaskID: input.FailedTaskID, BaselineTaskID: input.BaselineTaskID},
		{ConversationID: "another-conversation", GroupID: input.GroupID, PrincipalID: input.PrincipalID,
			RequestID: input.RequestID, FailedTaskID: input.FailedTaskID, BaselineTaskID: input.BaselineTaskID},
	} {
		if _, err := db.AdmitWork(t.Context(), denied); !errors.Is(err, work.ErrForbidden) {
			t.Fatalf("admission outside current principal/scope = %v", err)
		}
	}
	if _, err := db.db.Exec(`CREATE TRIGGER fail_work_admission BEFORE INSERT ON security_decisions
		WHEN NEW.action_kind = 'work_admission' BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdmitWork(t.Context(), input); err == nil {
		t.Fatal("work committed while auditing its admission failed")
	}
	var works, steps, attempts int
	if err := db.db.QueryRow(`SELECT (SELECT COUNT(*) FROM works), (SELECT COUNT(*) FROM work_steps), (SELECT COUNT(*) FROM work_attempts)`).
		Scan(&works, &steps, &attempts); err != nil || works != 0 || steps != 0 || attempts != 0 {
		t.Fatalf("failed work left persistent state: works=%d steps=%d attempts=%d err=%v", works, steps, attempts, err)
	}
}

func TestWorkAttemptRestartsRequireCurrentVersionAndAuthoritativeChildResult(t *testing.T) {
	db, input := newWorkFixture(t)
	queued := admitTestWork(t, db, input)
	if err := bindWorkFixture(t, db, queued, 2); !errors.Is(err, work.ErrStateChanged) {
		t.Fatalf("baseline started ahead of failure diagnosis: %v", err)
	}
	if err := bindWorkFixture(t, db, queued, 1); err != nil {
		t.Fatal(err)
	}
	if err := bindWorkFixture(t, db, queued, 1); !errors.Is(err, work.ErrStateChanged) {
		t.Fatalf("stale version bound another attempt: %v", err)
	}
	active, err := db.ListActiveWorks(t.Context(), 4)
	if err != nil || len(active) != 1 || active[0].Version != 2 || active[0].Steps[0].Attempt == nil || !active[0].Steps[0].Attempt.Queued {
		t.Fatalf("active work after attempted updates: %+v, %v", active, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = New(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	resumed, err := db.GetWork(t.Context(), input.ConversationID, queued.ID)
	if err != nil || !reflect.DeepEqual(resumed, active[0]) {
		t.Fatalf("reopened current attempt = %+v, %v", resumed, err)
	}
	if err := finishWorkFixtureAttempt(t, db, resumed, 1, false); !errors.Is(err, work.ErrStateChanged) {
		t.Fatalf("unconfirmed child completed the Work attempt: %v", err)
	}
	if err := finishWorkFixtureAttempt(t, db, resumed, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := finishWorkFixtureAttempt(t, db, resumed, 1, false); !errors.Is(err, work.ErrStateChanged) {
		t.Fatalf("late result changed the completed attempt: %v", err)
	}
	ready, err := db.GetWork(t.Context(), input.ConversationID, queued.ID)
	if err != nil || ready.Version != 3 || ready.Steps[0].Attempt.ReportID == "" || ready.Steps[0].Attempt.Version != 2 || ready.Steps[0].Attempt.Queued {
		t.Fatalf("restored first step result: %+v, %v", ready, err)
	}
	if err := bindWorkFixture(t, db, ready, 2); err != nil {
		t.Fatal(err)
	}
	baseline, err := db.GetWork(t.Context(), input.ConversationID, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := finishWorkFixtureAttempt(t, db, baseline, 2, true); err != nil {
		t.Fatal(err)
	}
	if err := finishWorkFixture(t, db, queued); !errors.Is(err, work.ErrStateChanged) {
		t.Fatalf("stale terminal update = %v", err)
	}
	finished, err := db.GetWork(t.Context(), input.ConversationID, queued.ID)
	if err != nil || finished.Version != 5 {
		t.Fatalf("work version before termination = %+v, %v", finished, err)
	}
	if err := finishWorkFixture(t, db, finished); err != nil {
		t.Fatal(err)
	}
	if got := admitTestWork(t, db, input); got.Status != work.StatusSucceeded || got.Version != 6 || got.ReportID == "" {
		t.Fatalf("terminal Work replay = %+v", got)
	}
	active, err = db.ListActiveWorks(t.Context(), 4)
	if err != nil || len(active) != 0 {
		t.Fatalf("terminal work appears in the active queue: %+v, %v", active, err)
	}
	var children int
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM delegations`).Scan(&children); err != nil || children != 2 {
		t.Fatalf("rolled back attempt leaked a child: %d, %v", children, err)
	}
}

func newWorkFixture(t *testing.T) (*Store, work.Admission) {
	t.Helper()
	db := newTestStore(t)
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const conversationID = "diagnosis-conversation"
	if err := db.CreateSession(group.ID, conversationID); err != nil {
		t.Fatal(err)
	}
	credential, err := db.AddFaceToken("work-owner", []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := work.Admission{ConversationID: conversationID, GroupID: group.ID, PrincipalID: strconv.FormatInt(credential.ID, 10),
		RequestID: "create-diagnosis", FailedTaskID: "failed-source", BaselineTaskID: "baseline-source"}
	for _, source := range []struct {
		id, binding string
		status      protocol.TaskStatus
	}{
		{input.FailedTaskID, "failed", protocol.TaskFailed},
		{input.BaselineTaskID, "baseline", protocol.TaskSucceeded},
	} {
		createdAt := time.Now().UTC().Add(-time.Minute)
		task := remoteexec.Task{
			TaskID: source.id, SessionID: conversationID, HandID: source.binding + "-hand", Tool: "exec_command",
			WorkspaceDigest: lifecycle.HashString(source.binding + "-workspace"), ContractDigest: lifecycle.HashString(source.binding + "-contract"),
			DetailMode: protocol.FaceDetailModeTransparent, Status: protocol.TaskRunning,
			CreatedAt: createdAt, StartedAt: createdAt, UpdatedAt: createdAt,
		}
		if err := db.CreateRemoteTask(task); err != nil {
			t.Fatal(err)
		}
		task.Status, task.FinishedAt = source.status, createdAt.Add(time.Second)
		task.UpdatedAt = task.FinishedAt
		if _, err := db.CommitRemoteTask(t.Context(), task, remoteexec.TaskObservationHand); err != nil {
			t.Fatal(err)
		}
	}
	return db, input
}

func admitTestWork(t *testing.T, db *Store, input work.Admission) work.Record {
	t.Helper()
	record, err := db.AdmitWork(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func bindWorkFixture(t *testing.T, db *Store, record work.Record, ordinal int) error {
	t.Helper()
	ctx := t.Context()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	step := record.Steps[ordinal-1]
	attemptID, err := protocol.NewMsgID()
	if err != nil {
		return err
	}
	child, err := insertQueuedDelegation(ctx, tx, delegation.Admission{
		Parent: delegation.Parent{ConversationID: record.ConversationID, GroupID: record.GroupID, PrincipalID: record.PrincipalID,
			ChatID: "child-" + attemptID, RequestID: attemptID, CallSeq: 1},
		Grant:      delegation.Grant{HandID: step.HandID, WorkspaceDigest: step.WorkspaceDigest, TaskIDs: []string{step.TaskID}},
		DetailMode: protocol.FaceDetailModeTransparent,
		WorkOrigin: &delegation.WorkOrigin{WorkID: record.ID, AttemptID: attemptID, Step: ordinal},
	}, nil)
	if err != nil {
		return err
	}
	if err := startWorkAttempt(ctx, tx, record, ordinal, attemptID, child.ID, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

func finishWorkFixtureAttempt(t *testing.T, db *Store, record work.Record, ordinal int, completeChild bool) error {
	t.Helper()
	ctx := t.Context()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	attempt := record.Steps[ordinal-1].Attempt
	reportID := "known-only-to-worker"
	if completeChild {
		report, _, err := insertConversationReport(ctx, tx, reports.Report{
			ConversationID: record.ConversationID, SubjectKind: reports.SubjectDelegation, SubjectID: attempt.DelegationID,
			ReportKind: reports.KindDelegationTerminal, Outcome: reports.OutcomeSucceeded, FinishedAt: time.Now(),
		})
		if err != nil {
			return err
		}
		reportID = report.ReportID
		if _, err := tx.ExecContext(ctx, `UPDATE delegations SET status = 'succeeded', report_id = ?, finished_at = ? WHERE delegation_id = ?`,
			reportID, millis(time.Now()), attempt.DelegationID); err != nil {
			return err
		}
	}
	if err := finishWorkAttempt(ctx, tx, record, ordinal, attempt.ID, work.StepSucceeded, reportID, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

func finishWorkFixture(t *testing.T, db *Store, record work.Record) error {
	t.Helper()
	ctx := t.Context()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	report, _, err := insertConversationReport(ctx, tx, reports.Report{
		ConversationID: record.ConversationID, SubjectKind: reports.SubjectWork, SubjectID: record.ID,
		ReportKind: reports.KindWorkTerminal, Outcome: reports.OutcomeSucceeded, CreatedAt: now, FinishedAt: now,
	})
	if err != nil {
		return err
	}
	if err := finishWork(ctx, tx, record, work.StatusSucceeded, report.ReportID, now); err != nil {
		return err
	}
	return tx.Commit()
}
