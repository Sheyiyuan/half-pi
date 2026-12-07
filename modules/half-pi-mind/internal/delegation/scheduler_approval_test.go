package delegation

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type approvalSchedulerStore struct {
	SchedulerStore
	mu      sync.Mutex
	records map[string]Record
	allowed map[string]bool
	resumes int
}

func (f *approvalSchedulerStore) ListRunningDelegations(context.Context) ([]Record, error) {
	return nil, nil
}

func (f *approvalSchedulerStore) ListQueuedDelegations(context.Context) ([]Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var queued []Record
	for _, record := range f.records {
		if record.Status == StatusQueued {
			queued = append(queued, record)
		}
	}
	return queued, nil
}

func (f *approvalSchedulerStore) GetDelegation(_ context.Context, id string) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record, found := f.records[id]
	if !found {
		return Record{}, ErrNotFound
	}
	return record, nil
}

func (f *approvalSchedulerStore) ClaimDelegation(_ context.Context, id string, version int64, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.records[id]
	if record.Status != StatusQueued || record.Version != version || f.handBusy(record.Grant.HandID) {
		return Record{}, ErrStateChanged
	}
	record.Status, record.StartedAt = StatusRunning, now
	record.Version++
	f.records[id] = record
	return record, nil
}

func (f *approvalSchedulerStore) handBusy(id string) bool {
	for _, record := range f.records {
		if record.Grant.HandID == id && record.Status == StatusRunning {
			return true
		}
	}
	return false
}

func (f *approvalSchedulerStore) park(id, approvalID string, expiresAt time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.records[id]
	if record.Status != StatusRunning {
		return Record{}, ErrStateChanged
	}
	record.Status, record.ApprovalID, record.ApprovalExpiresAt = StatusAwaitingApproval, approvalID, expiresAt
	record.Version++
	f.records[id] = record
	return record, nil
}

func (f *approvalSchedulerStore) allow(approvalID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allowed[approvalID] = true
}

func (f *approvalSchedulerStore) ResumeDelegation(_ context.Context, id, approvalID string, version int64, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.records[id]
	if record.Status != StatusAwaitingApproval || !record.CancelRequestedAt.IsZero() || record.Version != version ||
		record.ApprovalID != approvalID || !f.allowed[approvalID] {
		return Record{}, ErrStateChanged
	}
	if !now.Before(record.ApprovalExpiresAt) {
		record.Status, record.Reason = StatusFailed, ReasonApprovalExpired
	} else {
		if f.handBusy(record.Grant.HandID) {
			return Record{}, ErrStateChanged
		}
		f.resumes++
		record.Status = StatusRunning
	}
	record.Version++
	f.records[id] = record
	return record, nil
}

func (f *approvalSchedulerStore) ListDelegationSteps(context.Context, string) ([]Step, error) {
	return nil, nil
}

func (f *approvalSchedulerStore) FinishDelegation(_ context.Context, id string, expected Status, outcome Outcome, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.records[id]
	if record.Status != expected {
		return Record{}, ErrStateChanged
	}
	record.Status, record.Reason, record.FinishedAt = outcome.Status, outcome.Reason, now
	record.Version++
	f.records[id] = record
	return record, nil
}

func (f *approvalSchedulerStore) RequestDelegationCancel(_ context.Context, conversationID, id string, now time.Time) (Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.records[id]
	if record.Parent.ConversationID != conversationID || record.Status.Terminal() {
		return Record{}, ErrStateChanged
	}
	record.CancelRequestedAt = now
	record.Version++
	f.records[id] = record
	return record, nil
}

func TestSchedulerApprovalWaitReleasesSlotAndPreservesWorker(t *testing.T) {
	for _, variant := range []string{"resume", "expires", "cancel"} {
		t.Run(variant, func(t *testing.T) {
			now := time.Now()
			store := &approvalSchedulerStore{records: map[string]Record{
				"first":  {ID: "first", Grant: Grant{HandID: "same-hand"}, Parent: Parent{ConversationID: "conversation"}, Status: StatusQueued, Sequence: 1, CreatedAt: now, Request: Request{Budget: Budget{TimeoutMS: 200}}},
				"second": {ID: "second", Grant: Grant{HandID: "same-hand"}, Status: StatusQueued, Sequence: 2, CreatedAt: now, Request: Request{Budget: Budget{TimeoutMS: 4000}}},
			}, allowed: make(map[string]bool)}
			approvalTTL := 3 * time.Second
			if variant == "expires" {
				approvalTTL = 300 * time.Millisecond
			}
			approve := make(chan struct{})
			firstExit := make(chan error, 1)
			secondStarted, secondRelease := make(chan struct{}), make(chan struct{})
			worker := func(ctx context.Context, record Record) (Outcome, error) {
				if record.ID == "second" {
					close(secondStarted)
					select {
					case <-secondRelease:
						return Outcome{Status: StatusSucceeded, Reason: ReasonCompleted}, nil
					case <-ctx.Done():
						return Outcome{}, context.Cause(ctx)
					}
				}
				if !HasScheduledBudget(ctx) {
					return Outcome{}, errors.New("missing scheduler context")
				}
				if _, err := store.park(record.ID, "one-time", time.Now().Add(approvalTTL)); err != nil {
					return Outcome{}, err
				}
				var err error
				select {
				case <-approve:
					err = ResumeAfterApproval(ctx, "one-time")
				case <-ctx.Done():
					err = context.Cause(ctx)
				}
				firstExit <- err
				return Outcome{Status: StatusSucceeded, Reason: ReasonCompleted}, err
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			scheduler := NewScheduler(store, worker, nil, nil)
			scheduler.interval = 5 * time.Millisecond // 不依赖 Store 通知即可释放执行槽。
			done := make(chan error, 1)
			go func() { done <- scheduler.Run(ctx) }()
			select {
			case <-secondStarted:
			case <-ctx.Done():
				t.Fatal("waiting for approval did not release the same Hand's slot")
			}
			if variant == "cancel" {
				state, err := scheduler.Cancel(ctx, "conversation", "first")
				if err != nil || state.CancelRequestedAt.IsZero() {
					t.Fatalf("persisting cancellation: %+v, %v", state, err)
				}
			} else {
				store.allow("one-time")
				close(approve)
			}
			if variant == "resume" {
				select {
				case err := <-firstExit:
					t.Fatalf("Worker exited while waiting longer than the execution budget with slot occupied: %v", err)
				case <-time.After(240 * time.Millisecond):
				}
				close(secondRelease)
			}
			select {
			case err := <-firstExit:
				switch variant {
				case "resume":
					if err != nil {
						t.Fatal(err)
					}
				case "expires":
					if !errors.Is(err, ErrApprovalExpired) {
						t.Fatalf("expired approval resumed with %v", err)
					}
					close(secondRelease)
				case "cancel":
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("durable cancel did not reach waiting Worker: %v", err)
					}
					close(secondRelease)
				}
			case <-ctx.Done():
				t.Fatal("original Worker did not finish")
			}

			want := StatusSucceeded
			if variant == "cancel" {
				want = StatusCancelled
			} else if variant == "expires" {
				want = StatusFailed
			}
			for {
				record, _ := store.GetDelegation(ctx, "first")
				if record.Status.Terminal() {
					if record.Status != want {
						t.Fatalf("delegation after approval wait = %+v, want %s", record, want)
					}
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("delegation did not finish")
				case <-time.After(5 * time.Millisecond):
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got, want := store.resumes, map[string]int{"resume": 1}[variant]; got != want {
				t.Fatalf("resume count = %d, want %d", got, want)
			}
		})
	}
}
