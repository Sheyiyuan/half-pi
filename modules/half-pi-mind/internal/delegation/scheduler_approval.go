package delegation

import (
	"context"
	"errors"
	"sync"
	"time"
)

const delegationWaitingSlots = 16

type approvalResumeStore interface {
	ResumeDelegation(context.Context, string, string, int64, time.Time) (Record, error)
}

type workResume struct {
	ctx        context.Context
	approvalID string
	result     chan error
}

type schedulerContextKey struct{}

type schedulerContext struct {
	delegationID string
	events       chan<- workEvent
}

// HasScheduledBudget 表示 Worker 的执行时限由调度器管理，可在持久待批期间暂停。
func HasScheduledBudget(ctx context.Context) bool {
	_, scheduled := ctx.Value(schedulerContextKey{}).(schedulerContext)
	return scheduled
}

// ResumeAfterApproval 等待单次裁决在持久状态中重新取得设备槽位，继续当前 Worker 调用。
func ResumeAfterApproval(ctx context.Context, approvalID string) error {
	scheduler, scheduled := ctx.Value(schedulerContextKey{}).(schedulerContext)
	if !scheduled || approvalID == "" {
		return ErrForbidden
	}
	resume := &workResume{ctx: ctx, approvalID: approvalID, result: make(chan error, 1)}
	select {
	case scheduler.events <- workEvent{id: scheduler.delegationID, resume: resume}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	select {
	case err := <-resume.result:
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (s *Scheduler) resumeWork(ctx context.Context, queue *schedulerQueue, work *activeWork, now time.Time) {
	resume := work.resume
	if work.result != nil || resume.ctx.Err() != nil || !work.record.CancelRequestedAt.IsZero() {
		work.resume = nil
		resume.result <- context.Canceled
		return
	}
	if s.approvals == nil || work.record.Status != StatusAwaitingApproval || work.record.ApprovalID != resume.approvalID {
		work.resume = nil
		resume.result <- ErrForbidden
		return
	}
	current, err := s.approvals.ResumeDelegation(ctx, work.record.ID, resume.approvalID, work.record.Version, now)
	if errors.Is(err, ErrStateChanged) {
		return
	}
	work.resume = nil
	if err != nil {
		resume.result <- err
		return
	}
	work.record = current
	if current.Status != StatusRunning {
		if current.Reason == ReasonApprovalExpired {
			resume.result <- ErrApprovalExpired
		} else {
			resume.result <- ErrForbidden
		}
		return
	}
	queue.slots[current.Grant.HandID] = work
	work.budget.resume()
	resume.result <- nil
}

// executionBudget 只在 Worker 持有调度槽位时累计执行时间。
type executionBudget struct {
	ctx        context.Context
	cancel     context.CancelCauseFunc
	mu         sync.Mutex
	remaining  time.Duration
	started    time.Time
	timer      *time.Timer
	generation uint64
}

func newExecutionBudget(parent context.Context, duration time.Duration) *executionBudget {
	ctx, cancel := context.WithCancelCause(parent)
	b := &executionBudget{ctx: ctx, cancel: cancel, remaining: duration}
	b.resume()
	return b
}

func (b *executionBudget) resume() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer != nil || b.ctx.Err() != nil {
		return
	}
	if b.remaining <= 0 {
		b.cancel(context.DeadlineExceeded)
		return
	}
	b.started = time.Now()
	b.generation++
	generation := b.generation
	b.timer = time.AfterFunc(b.remaining, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.generation == generation {
			b.cancel(context.DeadlineExceeded)
		}
	})
}

func (b *executionBudget) pause() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer == nil {
		return
	}
	b.timer.Stop()
	b.timer = nil
	b.generation++
	b.remaining -= time.Since(b.started)
}

func (b *executionBudget) stop() {
	b.cancel(context.Canceled)
	b.pause()
}
