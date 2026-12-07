package delegation

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

type schedulerFixture struct {
	SchedulerStore
	record    Record
	steps     []Step
	finish    []Outcome
	cancelErr error
}

func (f *schedulerFixture) ListRunningDelegations(context.Context) ([]Record, error) {
	if f.record.Status == StatusRunning {
		return []Record{f.record}, nil
	}
	return nil, nil
}

func (f *schedulerFixture) ListDelegationSteps(_ context.Context, id string) ([]Step, error) {
	if id != f.record.ID {
		return nil, ErrNotFound
	}
	return f.steps, nil
}

func (f *schedulerFixture) FinishDelegation(_ context.Context, id string, expected Status, outcome Outcome, now time.Time) (Record, error) {
	if id != f.record.ID || expected != f.record.Status {
		return Record{}, ErrStateChanged
	}
	f.record.Status, f.record.Reason, f.record.FinishedAt = outcome.Status, outcome.Reason, now
	f.finish = append(f.finish, outcome)
	return f.record, nil
}

func (f *schedulerFixture) RequestDelegationCancel(_ context.Context, conversationID, id string, now time.Time) (Record, error) {
	if f.cancelErr != nil {
		return Record{}, f.cancelErr
	}
	if conversationID != f.record.Parent.ConversationID || id != f.record.ID {
		return Record{}, ErrNotFound
	}
	f.record.CancelRequestedAt = now
	return f.record, nil
}

type schedulerChildFixture struct {
	state        ChildState
	observeState ChildState
	observed     []Step
	canceled     []Step
}

func (f *schedulerChildFixture) Observe(_ context.Context, _ Record, step Step) (ChildState, error) {
	f.observed = append(f.observed, step)
	if f.observeState != "" {
		return f.observeState, nil
	}
	return f.state, nil
}

func (f *schedulerChildFixture) Cancel(_ context.Context, _ Record, step Step) (ChildState, error) {
	f.canceled = append(f.canceled, step)
	return f.state, nil
}

func TestSchedulerRetainsAuthoritativeCompletionDuringCancel(t *testing.T) {
	record := Record{ID: "delegation", Status: StatusRunning, CancelRequestedAt: time.Now()}
	store := &schedulerFixture{record: record, steps: []Step{{Sequence: 1, RunID: "linked-run"}}}
	children := &schedulerChildFixture{state: ChildStopped}
	scheduler := NewScheduler(store, nil, children, nil)
	stopped, err := scheduler.checkChildren(t.Context(), record, false)
	got := resolveOutcome(record, workerResult{outcome: Outcome{Status: StatusSucceeded, Reason: ReasonCompleted}}, false, stopped)
	if err != nil || got != (Outcome{Status: StatusSucceeded, Reason: ReasonCompleted}) {
		t.Fatalf("conclusive result during cancellation = %+v, %v", got, err)
	}
	if len(children.observed) != 1 || len(children.canceled) != 0 {
		t.Fatalf("completion overruled by cancellation: %+v", children)
	}
}

func TestSchedulerRequiresChildConfirmationForCancellation(t *testing.T) {
	record := Record{ID: "delegation", Status: StatusRunning, CancelRequestedAt: time.Now(), Grant: Grant{TaskIDs: []string{"source-task"}}}
	linked := Step{Sequence: 1, RunID: "linked-run", TaskID: "linked-task"}
	store := &schedulerFixture{record: record, steps: []Step{linked}}
	for _, test := range []struct {
		state   ChildState
		outcome Outcome
	}{
		{state: ChildStopped, outcome: Outcome{Status: StatusCancelled, Reason: ReasonCancelled}},
		{state: ChildUnknown, outcome: Outcome{Status: StatusInterrupted, Reason: ReasonCancellationUnconfirmed}},
		{state: ChildActive, outcome: Outcome{Status: StatusInterrupted, Reason: ReasonCancellationUnconfirmed}},
	} {
		t.Run(string(test.state), func(t *testing.T) {
			children := &schedulerChildFixture{state: test.state}
			scheduler := NewScheduler(store, nil, children, nil)
			scheduler.timeout = 10 * time.Millisecond
			stopped, err := scheduler.checkChildren(t.Context(), record, true)
			got := resolveOutcome(record, workerResult{err: context.Canceled}, false, stopped)
			if err != nil || got != test.outcome {
				t.Fatalf("cancellation outcome = %+v, %v, want %+v", got, err, test.outcome)
			}
			if len(children.observed) != 0 || len(children.canceled) != 1 || children.canceled[0] != linked {
				t.Fatalf("cancellation did not stay within the linked step: %+v", children)
			}
		})
	}
}

func TestSchedulerWaitsForChildStopAfterCancellationRequest(t *testing.T) {
	record := Record{ID: "delegation", Status: StatusRunning, CancelRequestedAt: time.Now()}
	linked := Step{Sequence: 1, RunID: "still-stopping"}
	store := &schedulerFixture{record: record, steps: []Step{linked}}
	children := &schedulerChildFixture{state: ChildActive, observeState: ChildStopped}
	scheduler := NewScheduler(store, nil, children, nil)
	stopped, err := scheduler.checkChildren(t.Context(), record, true)
	got := resolveOutcome(record, workerResult{err: context.Canceled}, false, stopped)
	if err != nil || got != (Outcome{Status: StatusCancelled, Reason: ReasonCancelled}) {
		t.Fatalf("bounded child confirmation outcome = %+v, %v", got, err)
	}
	if len(children.canceled) != 1 || len(children.observed) != 1 || children.observed[0] != linked {
		t.Fatalf("child status was not queried after the cancellation: %+v", children)
	}
}

func TestSchedulerRecoveryOnlyObservesAndIsIdempotent(t *testing.T) {
	record := Record{ID: "recovered", Status: StatusRunning, CancelRequestedAt: time.Now()}
	linked := Step{Sequence: 1, RunID: "recovered-run", TaskID: "recovered-task"}
	for _, test := range []struct {
		name  string
		steps []Step
		state ChildState
		want  Outcome
	}{
		{name: "active child", steps: []Step{linked}, state: ChildActive, want: Outcome{Status: StatusInterrupted, Reason: ReasonCancellationUnconfirmed}},
		{name: "unknown child", steps: []Step{linked}, state: ChildUnknown, want: Outcome{Status: StatusInterrupted, Reason: ReasonCancellationUnconfirmed}},
		{name: "stopped child", steps: []Step{linked}, state: ChildStopped, want: Outcome{Status: StatusCancelled, Reason: ReasonCancelled}},
		{name: "no child", want: Outcome{Status: StatusCancelled, Reason: ReasonCancelled}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &schedulerFixture{record: record, steps: test.steps}
			children := &schedulerChildFixture{state: test.state}
			worker := func(context.Context, Record) (Outcome, error) {
				t.Fatal("recovery ran a Worker")
				return Outcome{}, nil
			}
			scheduler := NewScheduler(store, worker, children, nil)
			for range 2 {
				if err := scheduler.Recover(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(store.finish, []Outcome{test.want}) {
				t.Fatalf("recovery outcomes = %+v, want %+v", store.finish, test.want)
			}
			if !slices.Equal(children.observed, test.steps) || len(children.canceled) != 0 || store.record.CancelRequestedAt.IsZero() {
				t.Fatalf("recovery did not preserve a read-only reconciliation: %+v; %+v", children, store.record)
			}
		})
	}
}

func TestSchedulerStopsWorkerOnlyAfterCancelIntentCommits(t *testing.T) {
	store := &schedulerFixture{record: Record{ID: "delegation", Status: StatusRunning, Parent: Parent{ConversationID: "conversation"}},
		cancelErr: errors.New("commit failed")}
	scheduler := NewScheduler(store, nil, nil, nil)
	workerCtx, stop := context.WithCancel(t.Context())
	defer stop()
	scheduler.active.Store(store.record.ID, stop)
	if _, err := scheduler.Cancel(t.Context(), store.record.Parent.ConversationID, store.record.ID); err == nil || workerCtx.Err() != nil {
		t.Fatalf("worker canceled on uncommitted intent: %v, %v", err, workerCtx.Err())
	}
	store.cancelErr = nil
	got, err := scheduler.Cancel(t.Context(), store.record.Parent.ConversationID, store.record.ID)
	if err != nil || got.Status != StatusRunning || got.CancelRequestedAt.IsZero() || !errors.Is(workerCtx.Err(), context.Canceled) {
		t.Fatalf("committed cancel did not reach worker: %+v, %v, %v", got, err, workerCtx.Err())
	}
}

type claimOrderFixture struct {
	SchedulerStore
	queued []Record
	claims []string
}

func (f *claimOrderFixture) ListQueuedDelegations(context.Context) ([]Record, error) {
	return f.queued, nil
}

func (f *claimOrderFixture) ClaimDelegation(_ context.Context, id string, _ int64, _ time.Time) (Record, error) {
	f.claims = append(f.claims, id)
	return Record{}, ErrStateChanged
}

func TestSchedulerRotatesHandsAndOnlyClaimsTheirOldestQueuedWork(t *testing.T) {
	now := time.Now()
	record := func(id, handID string, sequence int64) Record {
		return Record{ID: id, Grant: Grant{HandID: handID}, Sequence: sequence, CreatedAt: now}
	}
	store := &claimOrderFixture{queued: []Record{
		record("a-later", "hand-a", 4), record("b-first", "hand-b", 2),
		record("a-first", "hand-a", 1), record("c-first", "hand-c", 3), record("d-first", "hand-d", 5),
	}}
	scheduler := NewScheduler(store, nil, nil, nil)
	lastHand := scheduler.dispatch(t.Context(), "hand-b", &schedulerQueue{slots: map[string]*activeWork{"hand-d": {}}}, nil, nil)
	if !slices.Equal(store.claims, []string{"c-first", "a-first", "b-first"}) || lastHand != "hand-b" {
		t.Fatalf("device rotation after hand-b = %v, last %q", store.claims, lastHand)
	}
	store.claims = nil
	saturated := map[string]*activeWork{"hand-d": {}, "hand-e": {}, "hand-f": {}, "hand-g": {}}
	scheduler.dispatch(t.Context(), lastHand, &schedulerQueue{slots: saturated}, nil, nil)
	if len(store.claims) != 0 {
		t.Fatalf("claimed work with all execution slots occupied: %v", store.claims)
	}
}

type cancelLoopStore struct {
	schedulerFixture
	mu       sync.Mutex
	finished chan Record
}

func (f *cancelLoopStore) ListQueuedDelegations(context.Context) ([]Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.record.Status == StatusQueued {
		return []Record{f.record}, nil
	}
	return nil, nil
}

func (f *cancelLoopStore) ClaimDelegation(_ context.Context, id string, version int64, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != f.record.ID || version != f.record.Version || f.record.Status != StatusQueued {
		return Record{}, ErrStateChanged
	}
	f.record.Status, f.record.StartedAt = StatusRunning, now
	f.record.Version++
	return f.record, nil
}

func (f *cancelLoopStore) GetDelegation(_ context.Context, id string) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != f.record.ID {
		return Record{}, ErrNotFound
	}
	return f.record, nil
}

func (f *cancelLoopStore) RequestDelegationCancel(ctx context.Context, conversationID, id string, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.schedulerFixture.RequestDelegationCancel(ctx, conversationID, id, now)
}

func (f *cancelLoopStore) ListDelegationSteps(ctx context.Context, id string) ([]Step, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.schedulerFixture.ListDelegationSteps(ctx, id)
}

func (f *cancelLoopStore) FinishDelegation(ctx context.Context, id string, expected Status, outcome Outcome, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record, err := f.schedulerFixture.FinishDelegation(ctx, id, expected, outcome, now)
	if err == nil {
		f.finished <- record
	}
	return record, err
}

type waitingChild struct {
	cancelSent  chan struct{}
	confirmStop <-chan struct{}
}

func (f waitingChild) Observe(context.Context, Record, Step) (ChildState, error) {
	return ChildActive, nil
}

func (f waitingChild) Cancel(ctx context.Context, _ Record, _ Step) (ChildState, error) {
	close(f.cancelSent)
	select {
	case <-f.confirmStop:
		return ChildStopped, nil
	case <-ctx.Done():
		return ChildUnknown, ctx.Err()
	}
}

func TestSchedulerCancelsChildWhileWorkerWaitsForIt(t *testing.T) {
	record := Record{ID: "delegation", Status: StatusQueued, Parent: Parent{ConversationID: "conversation"},
		Grant: Grant{HandID: "hand-a"}, Request: Request{Budget: Budget{TimeoutMS: 5000}}, CreatedAt: time.Now()}
	store := &cancelLoopStore{
		schedulerFixture: schedulerFixture{record: record, steps: []Step{{Sequence: 1, RunID: "linked-run"}}},
		finished:         make(chan Record, 1),
	}
	workerStarted, workerSawCancel := make(chan struct{}), make(chan struct{})
	allowWorkerExit, confirmChildStop := make(chan struct{}), make(chan struct{})
	children := waitingChild{cancelSent: make(chan struct{}), confirmStop: confirmChildStop}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	worker := func(workerCtx context.Context, _ Record) (Outcome, error) {
		close(workerStarted)
		<-workerCtx.Done()
		// 即使本地上下文已取消，Worker 仍需等待所关联的子项收到取消。
		select {
		case <-children.cancelSent:
			close(workerSawCancel)
		case <-ctx.Done():
			return Outcome{}, ctx.Err()
		}
		select {
		case <-allowWorkerExit:
		case <-ctx.Done():
		}
		return Outcome{}, context.Canceled
	}
	scheduler := NewScheduler(store, worker, children, nil)
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("timed out waiting for worker or child cancellation")
		}
	}

	await(workerStarted)
	if status, err := scheduler.Cancel(ctx, record.Parent.ConversationID, record.ID); err != nil || status.Status != StatusRunning {
		t.Fatalf("cancel intent = %+v, %v", status, err)
	}
	await(workerSawCancel)
	current, err := store.GetDelegation(ctx, record.ID)
	if err != nil || current.Status != StatusRunning {
		t.Fatalf("unconfirmed cancellation became terminal: %+v, %v", current, err)
	}
	close(allowWorkerExit)
	close(confirmChildStop)
	select {
	case terminal := <-store.finished:
		if terminal.Status != StatusCancelled || terminal.Reason != ReasonCancelled {
			t.Fatalf("cancellation after both stops = %+v", terminal)
		}
	case <-ctx.Done():
		t.Fatal("cancelled delegation did not become terminal")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSchedulerCancelsChildAfterIndeterminateWorkerExit(t *testing.T) {
	record := Record{ID: "delegation", Status: StatusQueued, Grant: Grant{HandID: "hand-a"},
		Request: Request{Budget: Budget{TimeoutMS: 5000}}, CreatedAt: time.Now()}
	store := &cancelLoopStore{
		schedulerFixture: schedulerFixture{record: record, steps: []Step{{Sequence: 1, RunID: "linked-run"}}},
		finished:         make(chan Record, 1),
	}
	confirmChildStop := make(chan struct{})
	close(confirmChildStop)
	children := waitingChild{cancelSent: make(chan struct{}), confirmStop: confirmChildStop}
	worker := func(context.Context, Record) (Outcome, error) {
		return Outcome{}, errors.New("worker lost its model response")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	scheduler := NewScheduler(store, worker, children, nil)
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	select {
	case terminal := <-store.finished:
		if terminal.Status != StatusFailed || terminal.Reason != ReasonWorkerFailed {
			t.Fatalf("worker failure after child stop = %+v", terminal)
		}
	case <-ctx.Done():
		t.Fatal("worker failure did not become terminal")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
