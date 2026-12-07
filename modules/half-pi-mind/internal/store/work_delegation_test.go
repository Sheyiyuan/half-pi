package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func TestWorkDelegationAdvanceRecoversCommittedChild(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	if _, err := db.db.Exec(`CREATE TRIGGER break_work_child_audit BEFORE INSERT ON security_decisions
		WHEN NEW.action_kind = 'work_delegation_admission' BEGIN SELECT RAISE(ABORT, 'child audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err == nil {
		t.Fatal("work child was admitted without its audit")
	}
	unchanged, err := db.GetWork(t.Context(), input.ConversationID, record.ID)
	if err != nil || !reflect.DeepEqual(unchanged, record) {
		t.Fatalf("work changed after child admission rollback: %+v, %v", unchanged, err)
	}
	if queued, err := db.ListQueuedDelegations(t.Context()); err != nil || len(queued) != 0 {
		t.Fatalf("child survived audit rollback: %+v, %v", queued, err)
	}
	if _, err := db.db.Exec(`DROP TRIGGER break_work_child_audit`); err != nil {
		t.Fatal(err)
	}
	stepA := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	if _, err := db.GetFaceDelegation(t.Context(), input.ConversationID, input.GroupID, stepA.ID, true); !errors.Is(err, delegation.ErrNotFound) {
		t.Fatalf("ordinary delegation read exposed a Work child: %v", err)
	}
	childA := completeWorkFixtureChild(t, db, stepA, delegation.EvidenceLog)
	if childA.Status != delegation.StatusSucceeded {
		t.Fatalf("failed to commit first child: %+v", childA)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = New(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	stepB := queueWorkFixtureStep(t, db, input, record.ID, input.BaselineTaskID, allowed)
	if stepB.Grant.HandID == stepA.Grant.HandID || stepB.ID == stepA.ID || stepB.WorkOrigin.AttemptID == stepA.WorkOrigin.AttemptID {
		t.Fatalf("the second step reused first attempt authority: %+v", stepB)
	}
	completeWorkFixtureChild(t, db, stepB, delegation.EvidenceLog)
	for range 2 {
		if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
			t.Fatal(err)
		}
	}
	finished, err := db.GetWork(t.Context(), input.ConversationID, record.ID)
	if err != nil || finished.Status != work.StatusSucceeded || finished.ReportID == "" ||
		finished.Steps[0].Attempt.DelegationID != childA.ID || finished.Steps[1].Attempt.DelegationID != stepB.ID {
		t.Fatalf("unexpected finalized work: %+v, %v", finished, err)
	}
	if stored, err := db.GetWorkDelegation(t.Context(), input.PrincipalID, finished, finished.Steps[0]); err != nil ||
		stored.ID != childA.ID || !reflect.DeepEqual(stored.Result, childA.Result) {
		t.Fatalf("immutable Work result changed after reopen: %+v, %v", stored, err)
	}
	page, err := db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: input.ConversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectWork, reports.SubjectDelegation}, Limit: 8,
	})
	expectedEvidence := []reports.EvidenceRef{
		{Kind: reports.EvidenceTaskStatus, ID: input.FailedTaskID},
		{Kind: reports.EvidenceTaskStatus, ID: input.BaselineTaskID},
	}
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != finished.ReportID ||
		!reflect.DeepEqual(page.Reports[0].Evidence, expectedEvidence) {
		t.Fatalf("unexpected report or private child exposed: %+v, %v", page, err)
	}
	var attempts, audits int
	err = db.db.QueryRow(`SELECT (SELECT COUNT(*) FROM work_attempts),
		(SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'work_delegation_admission')`).Scan(&attempts, &audits)
	if err != nil || attempts != 2 || audits != 2 {
		t.Fatalf("duplicate or missing work child or audit: attempts=%d audits=%d error=%v", attempts, audits, err)
	}
}

func TestWorkDelegationRequiresCitedLogToAdvance(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	stepA := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	child := completeWorkFixtureChild(t, db, stepA, delegation.EvidenceStatus)
	if child.Status != delegation.StatusFailed || child.Reason != delegation.ReasonEvidenceUnavailable {
		t.Fatalf("model output without a log counted as a successful step: %+v", child)
	}
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	finished, err := db.GetWork(t.Context(), input.ConversationID, record.ID)
	if err != nil || finished.Status != work.StatusFailed ||
		finished.Steps[1].Status != work.StepSkipped || finished.Steps[1].Attempt != nil {
		t.Fatalf("work advanced without a log citation: %+v, %v", finished, err)
	}
}

func TestWorkAdvanceBatchSkipsHealthyPausedWork(t *testing.T) {
	db, input := newWorkFixture(t)
	first := admitTestWork(t, db, input)
	if paused, err := db.ControlWork(t.Context(), workControlRequest(first, "pause-first", work.ControlTakeover)); err != nil || paused.ControlState != work.ControlPaused {
		t.Fatalf("pause first work: %+v, %v", paused, err)
	}
	input.RequestID = "second-after-pause"
	second := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 1, true, allowed); err != nil {
		t.Fatal(err)
	}
	if got := readControlWork(t, db, second); got.Status != work.StatusRunning || got.Steps[0].Attempt == nil {
		t.Fatalf("paused work starved the next work in the batch: %+v", got)
	}
}

func queueWorkFixtureStep(t *testing.T, db *Store, input work.Admission, workID, taskID string,
	allowed func(context.Context, string, string) bool) delegation.Record {
	t.Helper()
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	queued, err := db.ListQueuedDelegations(t.Context())
	if err != nil || len(queued) != 1 {
		t.Fatalf("expected one queued work child: %+v, %v", queued, err)
	}
	child := queued[0]
	if child.WorkOrigin == nil || child.WorkOrigin.WorkID != workID || child.Parent.PrincipalID != input.PrincipalID ||
		child.Parent.ChatID != "" || child.Parent.RequestID != "" || !reflect.DeepEqual(child.Grant.TaskIDs, []string{taskID}) {
		t.Fatalf("unexpected child origin or grant: %+v", child)
	}
	return child
}

func completeWorkFixtureChild(t *testing.T, db *Store, queued delegation.Record, kind delegation.EvidenceKind) delegation.Record {
	t.Helper()
	claimed, err := db.ClaimDelegation(t.Context(), queued.ID, queued.Version, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ref := delegation.EvidenceRef{TaskID: claimed.Grant.TaskIDs[0], Kind: kind}
	if kind == delegation.EvidenceLog {
		ref.Limit = 256
	}
	finished, err := db.FinishDelegation(t.Context(), claimed.ID, delegation.StatusRunning, delegation.Outcome{
		Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted, Result: &delegation.Result{
			Summary: "bounded diagnosis", Evidence: []delegation.EvidenceRef{ref}, ReadEvidence: []delegation.EvidenceRef{ref},
		},
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return finished
}
