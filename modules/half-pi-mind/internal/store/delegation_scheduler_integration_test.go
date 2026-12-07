package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestDelegationSchedulerKeepsOneWorkerPerHandAndCancels(t *testing.T) {
	db := newTestStore(t)
	const conversation = "scheduler-cancel-conversation"
	first := admitSchedulerFixture(t, db, conversation, "scheduler-first", "test-hand")
	sameHand := admitSchedulerFixture(t, db, conversation, "scheduler-same-hand", "test-hand")
	other := admitSchedulerFixture(t, db, conversation, "scheduler-other-hand", "test-hand-2")
	started := make(chan delegation.Record, 3)
	stopping := make(chan struct{})
	allowStopped := make(chan struct{})
	allowComplete := make(chan struct{})
	worker := func(ctx context.Context, record delegation.Record) (delegation.Outcome, error) {
		started <- record
		select {
		case <-allowComplete:
			return delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted}, nil
		case <-ctx.Done():
			if record.ID == first.ID {
				close(stopping)
				// 模拟执行已收到取消信号，但尚未确认停止的窗口。
				select {
				case <-allowStopped:
				case <-t.Context().Done():
				}
			}
			return delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, nil
		}
	}
	scheduler := delegation.NewScheduler(db, worker, nil, schedulerFixtureEligible)
	startSchedulerFixture(t, scheduler)
	claimed := map[string]bool{}
	for range 2 {
		record := awaitSchedulerValue(t, started)
		claimed[record.ID] = true
		if record.Status != delegation.StatusRunning || record.StartedAt.IsZero() {
			t.Fatalf("worker received unclaimed row: %+v", record)
		}
	}
	if !claimed[first.ID] || !claimed[other.ID] {
		t.Fatalf("initial worker slots = %v, want the two different Hands", claimed)
	}
	assertSchedulerStatus(t, db, sameHand.ID, delegation.StatusQueued)

	if _, err := scheduler.Cancel(t.Context(), "other-conversation", first.ID); err == nil {
		t.Fatal("cancel accepted an unrelated conversation")
	}
	if current := assertSchedulerStatus(t, db, first.ID, delegation.StatusRunning); !current.CancelRequestedAt.IsZero() {
		t.Fatalf("unrelated conversation wrote a cancellation intent: %+v", current)
	}
	queuedCancel, err := scheduler.Cancel(t.Context(), conversation, sameHand.ID)
	if err != nil || queuedCancel.Status != delegation.StatusCancelled || queuedCancel.ReportID == "" {
		t.Fatalf("queued cancellation = %+v, %v", queuedCancel, err)
	}
	if again, err := scheduler.Cancel(t.Context(), conversation, sameHand.ID); err != nil || again.ReportID != queuedCancel.ReportID {
		t.Fatalf("cancel replay = %+v, %v; want original report %q", again, err, queuedCancel.ReportID)
	}
	intent, err := scheduler.Cancel(t.Context(), conversation, first.ID)
	if err != nil || intent.Status != delegation.StatusRunning || intent.CancelRequestedAt.IsZero() {
		t.Fatalf("running cancellation intent = %+v, %v", intent, err)
	}
	awaitSchedulerValue(t, stopping)
	if current := assertSchedulerStatus(t, db, first.ID, delegation.StatusRunning); current.ReportID != "" || current.CancelRequestedAt.IsZero() {
		t.Fatalf("worker stop reported before confirmation: %+v", current)
	}
	close(allowStopped)
	close(allowComplete)
	nowCancelled := waitSchedulerStatus(t, db, first.ID, delegation.StatusCancelled)
	completed := waitSchedulerStatus(t, db, other.ID, delegation.StatusSucceeded)
	if extra := len(started); extra != 0 {
		t.Fatalf("cancelled queue entry or duplicate job started: %d extra executions", extra)
	}
	assertSchedulerReports(t, db, conversation, nowCancelled, queuedCancel, completed)
	legacy, err := db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: conversation, VisibleKinds: []reports.SubjectKind{reports.SubjectTask, reports.SubjectApproval}, Limit: 10,
	})
	if err != nil || len(legacy.Reports) != 0 {
		t.Fatalf("base report reader received delegation reports: %+v, %v", legacy, err)
	}
}

func TestDelegationSchedulerRecoversAfterRestartAndRetriesReportCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delegation-scheduler.db")
	open := func() *Store {
		t.Helper()
		db, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	const conversation = "scheduler-restart-conversation"
	old := admitSchedulerFixture(t, db, conversation, "scheduler-interrupted", "test-hand")
	ready := admitSchedulerFixture(t, db, conversation, "scheduler-ready", "test-hand")
	claimed, err := db.ClaimDelegation(t.Context(), old.ID, old.Version, time.Now())
	if err != nil || claimed.Status != delegation.StatusRunning {
		t.Fatalf("seed pre-restart claim = %+v, %v", claimed, err)
	}
	step := seedSchedulerChild(t, db, claimed)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	if _, err := db.db.Exec(`CREATE TRIGGER fail_delegation_report
		BEFORE INSERT ON conversation_reports WHEN NEW.subject_kind = 'delegation' AND NEW.outcome = 'succeeded'
		BEGIN SELECT RAISE(ABORT, 'injected report write failure'); END`); err != nil {
		t.Fatal(err)
	}
	started := make(chan string, 4)
	observed := make(chan delegation.Step, 4)
	watchedStore := &schedulerFinishObserver{Store: db, failure: make(chan error, 1)}
	scheduler := delegation.NewScheduler(watchedStore, func(_ context.Context, record delegation.Record) (delegation.Outcome, error) {
		started <- record.ID
		return delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted}, nil
	}, schedulerRecoveryChildren{observed: observed}, schedulerFixtureEligible)
	if err := scheduler.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := awaitSchedulerValue(t, observed); got != step {
		t.Fatalf("recovered child = %+v, want %+v", got, step)
	}
	interrupted := assertSchedulerStatus(t, db, old.ID, delegation.StatusInterrupted)
	if interrupted.Reason != delegation.ReasonInterrupted {
		t.Fatalf("interrupted reason = %q", interrupted.Reason)
	}
	if child, err := db.GetRemoteTask(step.TaskID); err != nil || child.Status != protocol.TaskRunning {
		t.Fatalf("recovery changed the authoritative Hand task: %+v, %v", child, err)
	}
	assertSchedulerStatus(t, db, ready.ID, delegation.StatusQueued)
	assertSchedulerReports(t, db, conversation, interrupted)
	if err := scheduler.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertSchedulerReports(t, db, conversation, interrupted)
	if len(observed) != 0 {
		t.Fatal("a completed recovery reconciled the same child again")
	}

	startSchedulerFixture(t, scheduler)
	if id := awaitSchedulerValue(t, started); id != ready.ID {
		t.Fatalf("worker started %q after restart, want queued %q", id, ready.ID)
	}
	if failed := awaitSchedulerValue(t, watchedStore.failure); !strings.Contains(failed.Error(), "injected report write failure") {
		t.Fatalf("unexpected report write error: %v", failed)
	}
	rolledBack := assertSchedulerStatus(t, db, ready.ID, delegation.StatusRunning)
	if rolledBack.ReportID != "" || !rolledBack.FinishedAt.IsZero() {
		t.Fatalf("terminal state escaped report rollback: %+v", rolledBack)
	}
	assertSchedulerReports(t, db, conversation, interrupted)
	if _, err := db.db.Exec(`DROP TRIGGER fail_delegation_report`); err != nil {
		t.Fatal(err)
	}
	scheduler.Wake()
	retried := waitSchedulerStatus(t, db, ready.ID, delegation.StatusSucceeded)
	assertSchedulerReports(t, db, conversation, interrupted, retried)
	if len(started) != 0 {
		t.Fatal("report commit retry reran the Worker")
	}
}

func TestDelegationSchedulerCancellationFencesApprovedRun(t *testing.T) {
	db := newTestStore(t)
	const conversation = "scheduler-dispatch-fence-conversation"
	queued := admitSchedulerFixture(t, db, conversation, "scheduler-dispatch-fence", "test-hand")
	claimed, err := db.ClaimDelegation(t.Context(), queued.ID, queued.Version, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	registry := remoteexec.NewRegistry(db)
	step := delegation.Step{Sequence: 1, RunID: protocol.MustNewMsgID()}
	step.TaskID = step.RunID
	if err := createSchedulerChild(registry, claimed, step); err != nil {
		t.Fatal(err)
	}
	duplicate := step
	duplicate.RunID = protocol.MustNewMsgID()
	duplicate.TaskID = duplicate.RunID
	if err := createSchedulerChild(registry, claimed, duplicate); !errors.Is(err, delegation.ErrConflict) {
		t.Fatalf("same step admitted another remote call: %v", err)
	}
	if _, ok := registry.Snapshot(duplicate.RunID); ok {
		t.Fatal("rejected step left a run in the registry")
	}
	if _, err := db.GetRemoteRun(duplicate.RunID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rejected step left a remote run: %v", err)
	}
	if events, err := db.ListRemoteRunEvents(duplicate.RunID); err != nil || len(events) != 0 {
		t.Fatalf("rejected step left remote run events: %+v, %v", events, err)
	}
	if _, err := db.GetRemoteTask(duplicate.TaskID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rejected step left a Hand task: %v", err)
	}
	if steps, err := db.ListDelegationSteps(t.Context(), claimed.ID); err != nil || len(steps) != 1 || steps[0] != step {
		t.Fatalf("step bindings after rejected duplicate = %+v, %v; want %+v", steps, err, step)
	}
	if err := registry.Transition(step.RunID, protocol.RunApproved); err != nil {
		t.Fatal(err)
	}
	intent, err := db.RequestDelegationCancel(t.Context(), conversation, claimed.ID, time.Now())
	if err != nil || intent.Status != delegation.StatusRunning || intent.CancelRequestedAt.IsZero() {
		t.Fatalf("running cancellation intent = %+v, %v", intent, err)
	}
	if err := registry.Transition(step.RunID, protocol.RunSent); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("dispatch after cancellation intent returned %v", err)
	}
	if run, ok := registry.Snapshot(step.RunID); !ok || run.Status != protocol.RunApproved || !run.SentAt.IsZero() {
		t.Fatalf("registry recorded rejected dispatch: %+v, present=%v", run, ok)
	}
	if run, err := db.GetRemoteRun(step.RunID); err != nil || run.Status != protocol.RunApproved || !run.SentAt.IsZero() {
		t.Fatalf("SQLite recorded rejected dispatch: %+v, %v", run, err)
	}
	if events, err := db.ListRemoteRunEvents(step.RunID); err != nil || len(events) != 2 || events[1].ToStatus != protocol.RunApproved {
		t.Fatalf("remote run audit after rejected dispatch = %+v, %v", events, err)
	}
}

func admitSchedulerFixture(t *testing.T, db *Store, conversationID, label, handID string) delegation.Record {
	t.Helper()
	input := seedDelegationAdmission(t, db, conversationID, label, label)
	if input.Grant.HandID != handID {
		task, err := db.GetRemoteTask(input.Grant.TaskIDs[0])
		if err != nil {
			t.Fatal(err)
		}
		task.TaskID, task.HandID = protocol.MustNewMsgID(), handID
		if err := db.CreateRemoteTask(task); err != nil {
			t.Fatal(err)
		}
		input.Grant.HandID, input.Grant.TaskIDs = handID, []string{task.TaskID}
	}
	record, err := db.AdmitDelegation(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func seedSchedulerChild(t *testing.T, db *Store, record delegation.Record) delegation.Step {
	t.Helper()
	step := delegation.Step{Sequence: 1, RunID: protocol.MustNewMsgID()}
	step.TaskID = step.RunID
	registry := remoteexec.NewRegistry(db)
	if err := createSchedulerChild(registry, record, step); err != nil {
		t.Fatalf("bind pre-restart child: %v", err)
	}
	for _, status := range []protocol.RunStatus{protocol.RunApproved, protocol.RunSent, protocol.RunAccepted, protocol.RunSucceeded} {
		if err := registry.Transition(step.RunID, status); err != nil {
			t.Fatal(err)
		}
	}
	task, err := db.GetRemoteTask(step.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	task.Status, task.StartedAt, task.UpdatedAt = protocol.TaskRunning, now, now
	if _, err := db.CommitRemoteTask(t.Context(), task, remoteexec.TaskObservationHand); err != nil {
		t.Fatal(err)
	}
	return step
}

func createSchedulerChild(registry *remoteexec.Registry, record delegation.Record, step delegation.Step) error {
	binding := delegation.StepBinding{
		DelegationID: record.ID, Sequence: step.Sequence, WorkspaceDigest: record.Grant.WorkspaceDigest,
	}
	return registry.CreateTaskForPeer(step.RunID, record.Parent.ConversationID, record.Grant.HandID,
		"fixture-connection", "build-status", remoteexec.AuditMetadata{DelegationStep: binding}, remoteexec.Task{})
}

type schedulerRecoveryChildren struct {
	observed chan<- delegation.Step
}

func (children schedulerRecoveryChildren) Observe(_ context.Context, _ delegation.Record, step delegation.Step) (delegation.ChildState, error) {
	children.observed <- step
	return delegation.ChildActive, nil
}

func (schedulerRecoveryChildren) Cancel(context.Context, delegation.Record, delegation.Step) (delegation.ChildState, error) {
	return delegation.ChildUnknown, errors.New("recovery must preserve a Hand task without a cancellation intent")
}

type schedulerFinishObserver struct {
	*Store
	failure chan error
}

func (s *schedulerFinishObserver) FinishDelegation(ctx context.Context, id string, expected delegation.Status,
	outcome delegation.Outcome, now time.Time) (delegation.Record, error) {
	record, err := s.Store.FinishDelegation(ctx, id, expected, outcome, now)
	if err != nil {
		select {
		case s.failure <- err:
		default:
		}
	}
	return record, err
}

func schedulerFixtureEligible(context.Context, delegation.Record) error { return nil }

func startSchedulerFixture(t *testing.T, scheduler *delegation.Scheduler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := awaitSchedulerValue(t, done); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("scheduler shutdown: %v", err)
		}
	})
}

func awaitSchedulerValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case value := <-values:
		return value
	case <-timer.C:
		t.Fatal("timed out waiting for scheduler fixture")
		var zero T
		return zero
	}
}

func assertSchedulerStatus(t *testing.T, db *Store, id string, status delegation.Status) delegation.Record {
	t.Helper()
	record, err := db.GetDelegation(t.Context(), id)
	if err != nil || record.Status != status {
		t.Fatalf("delegation %q = %+v, %v; want %s", id, record, err, status)
	}
	return record
}

func waitSchedulerStatus(t *testing.T, db *Store, id string, status delegation.Status) delegation.Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		record, err := db.GetDelegation(ctx, id)
		if err != nil {
			t.Fatalf("read delegation %q: %v", id, err)
		}
		if record.Status == status {
			return record
		}
		if record.Status.Terminal() {
			t.Fatalf("delegation %q reached %s, want %s", id, record.Status, status)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for delegation %q to become %s, last state %s: %v", id, status, record.Status, ctx.Err())
		case <-ticker.C:
		}
	}
}

func assertSchedulerReports(t *testing.T, db *Store, conversationID string, records ...delegation.Record) {
	t.Helper()
	page, err := db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: conversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectDelegation}, Limit: 10,
	})
	if err != nil || len(page.Reports) != len(records) || page.HasMore {
		t.Fatalf("delegation reports = %+v, %v; want %d rows", page, err, len(records))
	}
	bySubject := make(map[string]reports.Report, len(page.Reports))
	for _, report := range page.Reports {
		bySubject[report.SubjectID] = report
	}
	for _, record := range records {
		report := bySubject[record.ID]
		if record.ReportID == "" || report.ReportID != record.ReportID || report.ReportKind != reports.KindDelegationTerminal ||
			report.Outcome != reports.Outcome(record.Status) || !report.FinishedAt.Equal(record.FinishedAt) {
			t.Fatalf("report for delegation %+v = %+v", record, report)
		}
	}
}
