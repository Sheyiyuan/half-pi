package store

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func TestWorkControlTakeoverAndResumeAfterReopen(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	first := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	completeWorkFixtureChild(t, db, first, delegation.EvidenceLog)
	old := queueWorkFixtureStep(t, db, input, record.ID, input.BaselineTaskID, allowed)
	active := readControlWork(t, db, record)

	takeover := workControlRequest(active, "take-over", work.ControlTakeover)
	paused, err := db.ControlWork(t.Context(), takeover)
	if err != nil || paused.ControlState != work.ControlPaused || paused.Status != work.StatusRunning || paused.ReportID != "" ||
		paused.Steps[0].Attempt.ID != first.WorkOrigin.AttemptID || paused.Steps[0].Status != work.StepSucceeded ||
		paused.Steps[1].Attempt.ID != old.WorkOrigin.AttemptID || paused.Steps[1].Status != work.StepInterrupted {
		t.Fatalf("takeover did not preserve completed A and confirm B stopped: %+v, %v", paused, err)
	}
	if _, err := db.ClaimDelegation(t.Context(), old.ID, old.Version, time.Now()); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("a stopped child could still be claimed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = New(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	if replay, err := db.ControlWork(t.Context(), takeover); err != nil || !reflect.DeepEqual(replay, paused) {
		t.Fatalf("replay advanced paused work after restart: %+v, %v", replay, err)
	}
	changed := takeover
	changed.ExpectedVersion++
	if _, err := db.ControlWork(t.Context(), changed); !errors.Is(err, work.ErrConflict) {
		t.Fatalf("takeover key accepted a different intent: %v", err)
	}

	resume := workControlRequest(paused, "resume", work.ControlResume)
	resumed, err := db.ControlWork(t.Context(), resume)
	if err != nil || resumed.ControlState != "" || resumed.Steps[0].Attempt.ID != first.WorkOrigin.AttemptID ||
		resumed.Steps[1].Attempt.Number != 2 || resumed.Steps[1].Attempt.ID == old.WorkOrigin.AttemptID ||
		resumed.Steps[1].TaskID != old.Grant.TaskIDs[0] || resumed.Steps[1].HandID != old.Grant.HandID {
		t.Fatalf("resume changed source or reused its attempt: %+v, %v", resumed, err)
	}
	if replay, err := db.ControlWork(t.Context(), resume); err != nil || !reflect.DeepEqual(replay, resumed) {
		t.Fatalf("resume replay created another child: %+v, %v", replay, err)
	}
	retry, err := db.GetDelegation(t.Context(), resumed.Steps[1].Attempt.DelegationID)
	if err != nil {
		t.Fatal(err)
	}
	completeWorkFixtureChild(t, db, retry, delegation.EvidenceLog)
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	finished := readControlWork(t, db, record)
	if finished.Status != work.StatusSucceeded || finished.ReportID == "" {
		t.Fatalf("resumed work did not finish: %+v", finished)
	}
	var attempts, cancelled, controlAudits int
	err = db.db.QueryRow(`SELECT (SELECT COUNT(*) FROM work_attempts),
		(SELECT COUNT(*) FROM work_attempts WHERE attempt_id = ? AND status = 'interrupted'),
		(SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'work_control')`, old.WorkOrigin.AttemptID).
		Scan(&attempts, &cancelled, &controlAudits)
	if err != nil || attempts != 3 || cancelled != 1 || controlAudits != 2 {
		t.Fatalf("duplicate control or lost attempt history: attempts=%d, stopped=%d, audits=%d, %v",
			attempts, cancelled, controlAudits, err)
	}
}

func TestWorkControlRunningChildAuthority(t *testing.T) {
	for _, test := range []struct {
		name    string
		outcome delegation.Outcome
		want    work.Status
		control work.ControlState
	}{
		{"confirmed", delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, work.StatusRunning, work.ControlPaused},
		{"uncertain", delegation.Outcome{Status: delegation.StatusInterrupted, Reason: delegation.ReasonCancellationUnconfirmed}, work.StatusInterrupted, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, input := newWorkFixture(t)
			record := admitTestWork(t, db, input)
			allowed := func(context.Context, string, string) bool { return true }
			queued := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
			claimed, err := db.ClaimDelegation(t.Context(), queued.ID, queued.Version, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			stopping, err := db.ControlWork(t.Context(), workControlRequest(readControlWork(t, db, record), "stop", work.ControlTakeover))
			if err != nil || stopping.ControlState != work.ControlStopping || stopping.ReportID != "" {
				t.Fatalf("takeover reported an unconfirmed stop: %+v, %v", stopping, err)
			}
			if err := db.CheckDelegationEvidence(t.Context(), claimed); !errors.Is(err, context.Canceled) {
				t.Fatalf("takeover allowed a new evidence read: %v", err)
			}
			if _, err := db.ControlWork(t.Context(), workControlRequest(stopping, "too-early", work.ControlResume)); !errors.Is(err, work.ErrStateChanged) {
				t.Fatalf("resume before authoritative stop: %v", err)
			}
			if _, err := db.FinishDelegation(t.Context(), claimed.ID, delegation.StatusRunning, test.outcome, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
				t.Fatal(err)
			}
			final := readControlWork(t, db, record)
			if final.Status != test.want || final.ControlState != test.control || final.Status.Terminal() != (final.ReportID != "") {
				t.Fatalf("unexpected control state after child authority: %+v", final)
			}
			if test.name == "uncertain" {
				if _, err := db.ControlWork(t.Context(), workControlRequest(final, "never-resume", work.ControlResume)); !errors.Is(err, work.ErrStateChanged) {
					t.Fatalf("resumed unconfirmed interrupted child: %v", err)
				}
			}
		})
	}
}

func TestWorkControlPreservesSuccessfulBCompletionRace(t *testing.T) {
	for _, action := range []work.ControlAction{work.ControlTakeover, work.ControlCancel} {
		t.Run(string(action), func(t *testing.T) { testWorkControlCompletionRace(t, action) })
	}
}

func testWorkControlCompletionRace(t *testing.T, action work.ControlAction) {
	t.Helper()
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	first := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	completeWorkFixtureChild(t, db, first, delegation.EvidenceLog)
	second := queueWorkFixtureStep(t, db, input, record.ID, input.BaselineTaskID, allowed)
	child, err := db.ClaimDelegation(t.Context(), second.ID, second.Version, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	request := workControlRequest(readControlWork(t, db, record), "work-completion-race", action)
	ref := delegation.EvidenceRef{TaskID: input.BaselineTaskID, Kind: delegation.EvidenceLog, Limit: 256}
	errs := make(chan error, 2)
	start := make(chan struct{})
	go func() {
		<-start
		_, err := db.ControlWork(t.Context(), request)
		errs <- err
	}()
	go func() {
		<-start
		_, err := db.FinishDelegation(t.Context(), child.ID, delegation.StatusRunning, delegation.Outcome{
			Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted, Result: &delegation.Result{
				Summary: "authorized success", Evidence: []delegation.EvidenceRef{ref}, ReadEvidence: []delegation.EvidenceRef{ref},
			},
		}, time.Now())
		errs <- err
	}()
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	finished := readControlWork(t, db, record)
	if finished.Status != work.StatusSucceeded || finished.ControlState != "" || finished.ReportID == "" {
		t.Fatalf("%s replaced legitimate success: %+v", action, finished)
	}
	page, err := db.ListConversationReports(t.Context(), reports.Query{ConversationID: input.ConversationID,
		VisibleKinds: []reports.SubjectKind{reports.SubjectWork}, Limit: 5})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != finished.ReportID {
		t.Fatalf("work did not commit exactly one terminal report: %+v, %v", page, err)
	}
}

func TestWorkControlRequiresCurrentOwnerAndAtomicAudit(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	child := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	before := readControlWork(t, db, record)
	req := workControlRequest(before, "stop-audit", work.ControlTakeover)
	other, err := db.AddFaceToken("work-other", []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	foreign := req
	foreign.PrincipalID = strconv.FormatInt(other.ID, 10)
	if _, err := db.ControlWork(t.Context(), foreign); !errors.Is(err, work.ErrForbidden) {
		t.Fatalf("foreign Work owner took control: %v", err)
	}
	if _, err := db.db.Exec(`CREATE TRIGGER reject_work_control BEFORE INSERT ON security_decisions
		WHEN NEW.action_kind = 'work_control' BEGIN SELECT RAISE(ABORT, 'control audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ControlWork(t.Context(), req); err == nil {
		t.Fatal("work control succeeded after required audit failed")
	}
	unchanged, err := db.GetDelegation(t.Context(), child.ID)
	if err != nil || !reflect.DeepEqual(unchanged, child) || !reflect.DeepEqual(readControlWork(t, db, record), before) {
		t.Fatalf("work control or child cancellation survived rollback: %+v, %v", unchanged, err)
	}
	if _, err := db.db.Exec(`DROP TRIGGER reject_work_control`); err != nil {
		t.Fatal(err)
	}
	paused, err := db.ControlWork(t.Context(), req)
	if err != nil || paused.ControlState != work.ControlPaused {
		t.Fatalf("failed audit left a committed receipt: %+v, %v", paused, err)
	}
	if _, err := db.db.Exec(`UPDATE remote_tasks SET contract_digest = '' WHERE task_id = ?`, input.FailedTaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ControlWork(t.Context(), workControlRequest(paused, "changed-source", work.ControlResume)); !errors.Is(err, work.ErrForbidden) {
		t.Fatalf("resumed against a changed frozen source: %v", err)
	}
}

func TestListWorksStablePages(t *testing.T) {
	db, input := newWorkFixture(t)
	older := admitTestWork(t, db, input)
	input.RequestID = "newer-work"
	newer := admitTestWork(t, db, input)
	first, next, err := db.ListWorks(t.Context(), input.ConversationID, "", 1)
	if err != nil || len(first) != 1 || first[0].ID != newer.ID || next != newer.ID {
		t.Fatalf("first work page: %+v, %q, %v", first, next, err)
	}
	last, next, err := db.ListWorks(t.Context(), input.ConversationID, next, 1)
	if err != nil || len(last) != 1 || last[0].ID != older.ID || next != "" {
		t.Fatalf("last work page: %+v, %q, %v", last, next, err)
	}
	if _, _, err := db.ListWorks(t.Context(), "other-conversation", newer.ID, 1); !errors.Is(err, work.ErrInvalid) {
		t.Fatalf("accepted a cursor from another conversation: %v", err)
	}
}

func readControlWork(t *testing.T, db *Store, record work.Record) work.Record {
	t.Helper()
	current, err := db.GetWork(t.Context(), record.ConversationID, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func workControlRequest(record work.Record, requestID string, action work.ControlAction) work.ControlRequest {
	return work.ControlRequest{
		ConversationID: record.ConversationID, GroupID: record.GroupID, PrincipalID: record.PrincipalID,
		WorkID: record.ID, RequestID: requestID, ExpectedVersion: record.Version, Action: action,
	}
}
