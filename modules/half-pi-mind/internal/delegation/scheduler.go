package delegation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	delegationSlots            = 4
	delegationScanInterval     = time.Second
	delegationOperationTimeout = 3 * time.Second
	delegationChildPoll        = 100 * time.Millisecond
)

// SchedulerStore 提供委派领取、取消及终态提交的持久状态接口。
type SchedulerStore interface {
	ListQueuedDelegations(context.Context) ([]Record, error)
	ListRunningDelegations(context.Context) ([]Record, error)
	GetDelegation(context.Context, string) (Record, error)
	ClaimDelegation(context.Context, string, int64, time.Time) (Record, error)
	RequestDelegationCancel(context.Context, string, string, time.Time) (Record, error)
	FinishDelegation(context.Context, string, Status, Outcome, time.Time) (Record, error)
	ListDelegationSteps(context.Context, string) ([]Step, error)
}

// Scheduler 按设备轮转领取委派，每台 Hand 至多运行一条。
type Scheduler struct {
	store     SchedulerStore
	approvals approvalResumeStore
	worker    Worker
	children  ChildService
	eligible  Eligibility
	wake      chan struct{}
	interval  time.Duration
	timeout   time.Duration
	running   atomic.Bool
	active    sync.Map // 委派 ID → context.CancelFunc，用于及时传递已持久化的取消意图。
}

// NewScheduler 创建委派调度器。worker 为空时可恢复已有运行记录，且不会领取排队工作。
func NewScheduler(store SchedulerStore, worker Worker, children ChildService, eligible Eligibility) *Scheduler {
	approvals, _ := store.(approvalResumeStore)
	return &Scheduler{store: store, approvals: approvals, worker: worker, children: children, eligible: eligible,
		wake: make(chan struct{}, 1), interval: delegationScanInterval, timeout: delegationOperationTimeout}
}

// Wake 请求提前扫描。掉失或合并的通知由周期扫描补足。
func (s *Scheduler) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// NotifyState 在数据库提交后唤醒排队扫描，或中止已经持久请求取消的 Worker。
func (s *Scheduler) NotifyState(record Record) {
	if record.Status == StatusQueued || record.Status == StatusAwaitingApproval || record.Status.Terminal() {
		s.Wake()
	}
	if record.CancelRequestedAt.IsZero() {
		return
	}
	if cancelWorker, active := s.active.Load(record.ID); active {
		cancelWorker.(context.CancelFunc)()
	}
	s.Wake()
}

// Cancel 先持久化取消意图，再通知本地 Worker 结束。返回的状态来自提交后的记录。
func (s *Scheduler) Cancel(ctx context.Context, conversationID, id string) (Record, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	record, err := s.store.RequestDelegationCancel(ctx, conversationID, id, time.Now())
	if err != nil {
		return Record{}, err
	}
	s.NotifyState(record)
	return record, nil
}

// Recover 对账上一次进程留下的运行记录，保存取消或中断终态。排队工作仍可在随后领取。
func (s *Scheduler) Recover(ctx context.Context) error {
	if !s.running.CompareAndSwap(false, true) {
		return errors.New("delegation scheduler is already running")
	}
	defer s.running.Store(false)
	return s.recoverRunning(ctx)
}

func (s *Scheduler) recoverRunning(ctx context.Context) error {
	queryCtx, cancel := context.WithTimeout(ctx, s.timeout)
	running, err := s.store.ListRunningDelegations(queryCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("list running delegations for recovery: %w", err)
	}
	for _, record := range running {
		stopped, err := s.checkChildren(ctx, record, false)
		if err != nil {
			return fmt.Errorf("read delegation steps for recovery: %w", err)
		}
		outcome := Outcome{Status: StatusInterrupted, Reason: ReasonInterrupted}
		if !record.CancelRequestedAt.IsZero() {
			if stopped {
				outcome = Outcome{Status: StatusCancelled, Reason: ReasonCancelled}
			} else {
				outcome.Reason = ReasonCancellationUnconfirmed
			}
		}
		if err := s.finish(ctx, record, outcome); err != nil {
			return fmt.Errorf("recover running delegation: %w", err)
		}
	}
	return nil
}

type workerResult struct {
	outcome    Outcome
	err        error
	contextErr error
}

type childResult struct {
	stopped bool
	err     error
}

type workEvent struct {
	id     string
	worker *workerResult
	child  *childResult
	resume *workResume
}

type activeWork struct {
	record          Record
	ctx             context.Context
	budget          *executionBudget
	result          *workerResult
	resume          *workResume
	checking        bool
	cancelChildren  bool
	child           *childResult
	retryChildrenAt time.Time
	terminal        Outcome
}

type schedulerQueue struct {
	jobs  map[string]*activeWork
	slots map[string]*activeWork
}

func (q *schedulerQueue) release(work *activeWork) {
	if hand := work.record.Grant.HandID; q.slots[hand] == work {
		delete(q.slots, hand)
	}
}

func receiveWorkEvent(queue *schedulerQueue, event workEvent) {
	work := queue.jobs[event.id]
	if work == nil {
		if event.resume != nil {
			event.resume.result <- ErrNotFound
		}
		return
	}
	switch {
	case event.worker != nil:
		work.result = event.worker
	case event.child != nil:
		work.checking = false
		if event.child.err != nil {
			work.retryChildrenAt = time.Now().Add(delegationScanInterval)
		}
		work.child = event.child
	case event.resume != nil && work.resume == nil:
		work.resume = event.resume
	case event.resume != nil:
		event.resume.result <- ErrStateChanged
	}
}

func drainWorkEvents(queue *schedulerQueue, events <-chan workEvent) {
	for {
		select {
		case event := <-events:
			receiveWorkEvent(queue, event)
		default:
			return
		}
	}
}

// Run 恢复旧任务并处理持久队列，待本次启动的 Worker 与子项对账退出后返回。Worker 应响应上下文取消。
func (s *Scheduler) Run(ctx context.Context) error {
	if !s.running.CompareAndSwap(false, true) {
		return errors.New("delegation scheduler is already running")
	}
	defer s.running.Store(false)
	if err := s.recoverRunning(ctx); err != nil || s.worker == nil {
		return err
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	var workers sync.WaitGroup
	maxJobs := delegationSlots + delegationWaitingSlots
	events := make(chan workEvent, 3*maxJobs)
	queue := &schedulerQueue{jobs: make(map[string]*activeWork, maxJobs), slots: make(map[string]*activeWork, delegationSlots)}
	var lastHand string
	for ctx.Err() == nil {
		drainWorkEvents(queue, events)
		s.checkActive(ctx, queue, events, &workers, false)
		lastHand = s.dispatch(ctx, lastHand, queue, events, &workers)
		select {
		case event := <-events:
			receiveWorkEvent(queue, event)
		case <-s.wake:
		case <-ticker.C:
		case <-ctx.Done():
		}
	}

	// 有些 Worker 要等已关联的子项停止才会退出。先开始对账，再等待本地协程。
	drainWorkEvents(queue, events)
	for _, work := range queue.jobs {
		if work.terminal.Status == "" {
			s.startChildCheck(ctx, work, !conclusiveWork(work.result), events, &workers)
		}
	}
	workers.Wait()
	drainWorkEvents(queue, events)
	defer func() {
		for _, work := range queue.jobs {
			s.active.Delete(work.record.ID)
		}
	}()
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
	defer cancel()
	s.checkActive(shutdownCtx, queue, nil, nil, true)
	if len(queue.jobs) != 0 {
		return errors.New("delegation shutdown left terminal states for startup reconciliation")
	}
	return nil
}

type slotCandidate struct {
	record Record
	resume *activeWork
}

func (s *Scheduler) dispatch(ctx context.Context, lastHand string, queue *schedulerQueue, events chan<- workEvent, workers *sync.WaitGroup) string {
	scanCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	queued, err := s.store.ListQueuedDelegations(scanCtx)
	if err != nil {
		observeSchedulerError(ctx, "list queued work", err)
		queued = nil
	}
	firstByHand := make(map[string]slotCandidate)
	now := time.Now()
	for _, work := range queue.jobs {
		if work.resume != nil && work.record.Status == StatusAwaitingApproval {
			if !work.record.ApprovalExpiresAt.IsZero() && !now.Before(work.record.ApprovalExpiresAt) {
				s.resumeWork(scanCtx, queue, work, now)
				continue
			}
			addSlotCandidate(queue, firstByHand, slotCandidate{record: work.record, resume: work})
		}
	}
	for _, record := range queued {
		if !now.Before(record.CreatedAt.Add(QueueTTL)) {
			observeSchedulerError(ctx, "expire queued work", s.finish(scanCtx, record, Outcome{Status: StatusFailed, Reason: ReasonExpired}))
			continue
		}
		if len(queue.jobs) < delegationSlots+delegationWaitingSlots {
			addSlotCandidate(queue, firstByHand, slotCandidate{record: record})
		}
	}
	hands := make([]string, 0, len(firstByHand))
	for handID := range firstByHand {
		hands = append(hands, handID)
	}
	slices.Sort(hands)
	start := sort.Search(len(hands), func(i int) bool { return hands[i] > lastHand })
	for offset := range len(hands) {
		if len(queue.slots) >= delegationSlots || scanCtx.Err() != nil {
			break
		}
		handID := hands[(start+offset)%len(hands)]
		lastHand = handID
		candidate := firstByHand[handID]
		if candidate.resume != nil {
			s.resumeWork(scanCtx, queue, candidate.resume, time.Now())
			continue
		}
		if len(queue.jobs) >= delegationSlots+delegationWaitingSlots {
			continue
		}
		claimed, accepted := s.claim(scanCtx, candidate.record)
		if !accepted {
			continue
		}
		s.startWorker(ctx, queue, claimed, events, workers)
	}
	return lastHand
}

func addSlotCandidate(queue *schedulerQueue, candidates map[string]slotCandidate, work slotCandidate) {
	handID := work.record.Grant.HandID
	if queue.slots[handID] != nil {
		return
	}
	if first, found := candidates[handID]; !found || work.record.Sequence < first.record.Sequence {
		candidates[handID] = work
	}
}

func (s *Scheduler) startWorker(ctx context.Context, queue *schedulerQueue, claimed Record, events chan<- workEvent, workers *sync.WaitGroup) {
	deadline := claimed.StartedAt.Add(time.Duration(claimed.Request.Budget.TimeoutMS) * time.Millisecond)
	budget := newExecutionBudget(ctx, time.Until(deadline))
	workerCtx := context.WithValue(budget.ctx, schedulerContextKey{}, schedulerContext{delegationID: claimed.ID, events: events})
	work := &activeWork{record: claimed, ctx: workerCtx, budget: budget}
	queue.jobs[claimed.ID], queue.slots[claimed.Grant.HandID] = work, work
	s.active.Store(claimed.ID, context.CancelFunc(budget.stop))
	workers.Go(func() {
		defer budget.stop()
		outcome, err := s.runWorker(workerCtx, claimed)
		events <- workEvent{id: claimed.ID, worker: &workerResult{outcome: outcome, err: err, contextErr: context.Cause(workerCtx)}}
	})
}

func (s *Scheduler) claim(ctx context.Context, record Record) (Record, bool) {
	var claimed Record
	var err error
	if s.eligible != nil {
		err = s.eligible(ctx, record)
	}
	if err == nil {
		claimed, err = s.store.ClaimDelegation(ctx, record.ID, record.Version, time.Now())
	}
	switch {
	case err == nil:
		return claimed, true
	case errors.Is(err, ErrForbidden):
		observeSchedulerError(ctx, "close revoked work", s.finish(ctx, record, Outcome{Status: StatusFailed, Reason: ReasonPermissionRevoked}))
	case errors.Is(err, ErrDeviceChanged):
		observeSchedulerError(ctx, "close work for changed device", s.finish(ctx, record, Outcome{Status: StatusFailed, Reason: ReasonDeviceChanged}))
	case errors.Is(err, ErrDeviceUnavailable), errors.Is(err, ErrStateChanged), errors.Is(err, ErrNotFound):
	default:
		observeSchedulerError(ctx, "claim queued work", err)
	}
	return Record{}, false
}

func (s *Scheduler) runWorker(ctx context.Context, record Record) (Outcome, error) {
	queryCtx, cancel := context.WithTimeout(ctx, s.timeout)
	current, err := s.store.GetDelegation(queryCtx, record.ID)
	cancel()
	if err != nil {
		return Outcome{}, err
	}
	if current.Status != StatusRunning || !current.CancelRequestedAt.IsZero() {
		return Outcome{}, context.Canceled
	}
	return s.worker(withWorker(ctx, current), current)
}

func (s *Scheduler) checkActive(ctx context.Context, queue *schedulerQueue, events chan<- workEvent, workers *sync.WaitGroup, shutdown bool) {
	for id, work := range queue.jobs {
		finished, err := s.syncWork(ctx, work, events, workers, shutdown)
		if err != nil {
			observeSchedulerError(ctx, "sync running work", err)
		}
		if finished || work.record.Status == StatusAwaitingApproval {
			queue.release(work)
		}
		if finished {
			s.active.Delete(id)
			delete(queue.jobs, id)
		}
	}
}

func (s *Scheduler) startChildCheck(ctx context.Context, work *activeWork, cancelChildren bool, events chan<- workEvent, workers *sync.WaitGroup) {
	if work.checking || time.Now().Before(work.retryChildrenAt) {
		return
	}
	if work.child != nil && work.child.err == nil && (work.child.stopped || !cancelChildren || work.cancelChildren) {
		return
	}

	work.checking, work.cancelChildren, work.child = true, cancelChildren, nil
	record := work.record
	workers.Go(func() {
		stopped, err := s.checkChildren(context.WithoutCancel(ctx), record, cancelChildren)
		events <- workEvent{id: record.ID, child: &childResult{stopped: stopped, err: err}}
	})
}

func (s *Scheduler) syncWork(ctx context.Context, work *activeWork, events chan<- workEvent, workers *sync.WaitGroup, shutdown bool) (bool, error) {
	if work.terminal.Status != "" {
		err := s.finish(ctx, work.record, work.terminal)
		return err == nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, s.timeout)
	current, err := s.store.GetDelegation(queryCtx, work.record.ID)
	cancel()
	if errors.Is(err, ErrNotFound) || (err == nil && current.Status.Terminal()) {
		work.budget.stop()
		return work.result != nil && !work.checking, nil
	}
	if err != nil {
		return false, err
	}
	work.record = current
	if current.Status == StatusAwaitingApproval {
		work.budget.pause()
	} else if work.resume != nil {
		work.resume.result <- ErrForbidden
		work.resume = nil
	}

	userCancelled := !current.CancelRequestedAt.IsZero()
	if userCancelled {
		work.budget.stop()
	}
	workerErr := context.Cause(work.ctx)
	if work.result != nil {
		workerErr = work.result.contextErr
	}
	checkChildren := userCancelled || shutdown || errors.Is(workerErr, context.DeadlineExceeded) || work.result != nil
	cancelChildren := checkChildren && !conclusiveWork(work.result)
	if !shutdown && checkChildren {
		s.startChildCheck(ctx, work, cancelChildren, events, workers)
	}
	if work.result == nil || work.child == nil {
		return false, nil
	}
	if work.child.err != nil {
		return false, work.child.err
	}
	if cancelChildren && !work.cancelChildren && !work.child.stopped {
		return false, nil
	}

	// 子项对账完成后冻结终态。事务失败时只重试终态提交。
	work.terminal = resolveOutcome(current, *work.result, shutdown, work.child.stopped)
	err = s.finish(ctx, current, work.terminal)
	return err == nil, err
}

func conclusiveWork(result *workerResult) bool {
	return result != nil && result.err == nil && (result.outcome.Status == StatusSucceeded || result.outcome.Status == StatusFailed)
}

func resolveOutcome(record Record, result workerResult, shutdown, stopped bool) Outcome {
	outcome := resolveStatus(record, result, shutdown, stopped)
	if outcome.Result != nil || outcome.Reason == ReasonPermissionRevoked || outcome.Reason == ReasonDeviceChanged {
		return outcome
	}
	if evidence := result.outcome.Result; evidence != nil && len(evidence.ReadEvidence) != 0 {
		outcome.Result = &Result{Evidence: evidence.ReadEvidence, ReadEvidence: evidence.ReadEvidence}
	}
	return outcome
}

func resolveStatus(record Record, result workerResult, shutdown, stopped bool) Outcome {
	userCancelled := !record.CancelRequestedAt.IsZero()
	executionExpired := errors.Is(result.contextErr, context.DeadlineExceeded)
	conclusion := conclusiveWork(&result)
	switch {
	case !stopped && userCancelled:
		return Outcome{Status: StatusInterrupted, Reason: ReasonCancellationUnconfirmed}
	case !stopped && executionExpired:
		return Outcome{Status: StatusInterrupted, Reason: ReasonDeadlineExceeded}
	case !stopped:
		return Outcome{Status: StatusInterrupted, Reason: ReasonInterrupted}
	case conclusion && result.outcome.Status == StatusSucceeded:
		return Outcome{Status: StatusSucceeded, Reason: ReasonCompleted, Result: result.outcome.Result}
	case conclusion:
		switch result.outcome.Reason {
		case ReasonPermissionRevoked, ReasonDeviceChanged:
			return Outcome{Status: StatusFailed, Reason: result.outcome.Reason}
		case ReasonDeadlineExceeded, ReasonBudgetExceeded, ReasonEvidenceUnavailable, ReasonApprovalRequired,
			ReasonApprovalDenied, ReasonApprovalExpired, ReasonDeviceUnavailable:
			return result.outcome
		}
		return Outcome{Status: StatusFailed, Reason: ReasonWorkerFailed}
	case userCancelled:
		return Outcome{Status: StatusCancelled, Reason: ReasonCancelled}
	case shutdown || result.outcome.Status == StatusInterrupted:
		return Outcome{Status: StatusInterrupted, Reason: ReasonInterrupted}
	case errors.Is(result.err, ErrForbidden):
		return Outcome{Status: StatusFailed, Reason: ReasonPermissionRevoked}
	case errors.Is(result.err, ErrDeviceChanged):
		return Outcome{Status: StatusFailed, Reason: ReasonDeviceChanged}
	case executionExpired:
		return Outcome{Status: StatusFailed, Reason: ReasonDeadlineExceeded}
	default:
		return Outcome{Status: StatusFailed, Reason: ReasonWorkerFailed}
	}
}

func (s *Scheduler) checkChildren(ctx context.Context, record Record, cancelChildren bool) (bool, error) {
	operationCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	steps, err := s.store.ListDelegationSteps(operationCtx, record.ID)
	if err != nil {
		return false, err
	}
	if len(steps) == 0 || s.children == nil {
		return len(steps) == 0, nil
	}
	apply := s.children.Observe
	if cancelChildren {
		apply = s.children.Cancel
	}
	stopped := true
	var pending []Step
	for _, step := range steps {
		if operationCtx.Err() != nil {
			return false, nil
		}
		state, err := apply(operationCtx, record, step)
		if cancelChildren && state == ChildActive {
			pending = append(pending, step)
			continue
		}
		stopped = stopped && err == nil && state == ChildStopped
	}
	if len(pending) == 0 {
		return stopped, nil
	}
	// 取消已发出的子项仍在运行时，只查权威状态，给取消一个有界的收敛窗口。
	ticker := time.NewTicker(delegationChildPoll)
	defer ticker.Stop()
	for len(pending) > 0 {
		select {
		case <-operationCtx.Done():
			return false, nil
		case <-ticker.C:
			remaining := pending[:0]
			for _, step := range pending {
				state, err := s.children.Observe(operationCtx, record, step)
				if state == ChildActive {
					remaining = append(remaining, step)
					continue
				}
				stopped = stopped && err == nil && state == ChildStopped
			}
			pending = remaining
		}
	}
	return stopped, nil
}

func (s *Scheduler) finish(ctx context.Context, record Record, outcome Outcome) error {
	writeCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	_, err := s.store.FinishDelegation(writeCtx, record.ID, record.Status, outcome, time.Now())
	if errors.Is(err, ErrNotFound) || (record.Status != StatusAwaitingApproval && errors.Is(err, ErrStateChanged)) {
		return nil
	}
	return err
}

func observeSchedulerError(ctx context.Context, action string, err error) {
	if err != nil && ctx.Err() == nil {
		slog.Warn("delegation scheduler operation failed", "action", action, "error", err)
	}
}
