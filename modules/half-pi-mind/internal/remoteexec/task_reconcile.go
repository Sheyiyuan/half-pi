package remoteexec

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
)

const (
	defaultTaskReconcileInterval = 5 * time.Second
	defaultTaskReconcileTimeout  = 2 * time.Second
	maxTaskReconcileBackoff      = time.Minute
	maxTaskReconcileParallel     = 4
	maxTaskReconcileScan         = 32
)

// TaskReconcileCandidate 是一次后台状态查询需要的任务标识和退避信息。
type TaskReconcileCandidate struct {
	TaskID    string
	SessionID string
	Failures  int
	DueAt     time.Time
}

// TaskReconcileStore 针对已知未确认任务查询和记录对账时间。
type TaskReconcileStore interface {
	NextTaskReconciliation(context.Context, string, string) (TaskReconcileCandidate, bool, error)
	ScheduleTaskReconciliation(context.Context, string, string, string, time.Time, int) error
	WakeTaskReconciliations(context.Context, string, string, time.Time) error
}

// TaskReconciler 有界并行地与在线 Hand 对账，不发起工具执行。
type TaskReconciler struct {
	tasks    *TaskService
	store    TaskReconcileStore
	wakes    chan *hub.Peer
	interval time.Duration
	timeout  time.Duration
	onError  func(error)
}

// NewTaskReconciler 创建使用首发默认限额的对账调度器。
func NewTaskReconciler(tasks *TaskService, store TaskReconcileStore, onError func(error)) *TaskReconciler {
	return &TaskReconciler{
		tasks: tasks, store: store, wakes: make(chan *hub.Peer, maxTaskReconcileScan),
		interval: defaultTaskReconcileInterval, timeout: defaultTaskReconcileTimeout, onError: onError,
	}
}

// WakeHand 轻量唤醒已认证连接，队列满时由周期扫描补查。
func (r *TaskReconciler) WakeHand(peer *hub.Peer) {
	if peer == nil || peer.Type != hub.PeerHand {
		return
	}
	select {
	case r.wakes <- peer:
	default:
	}
}

// Run 执行启动扫描、定时补查和已连接 Hand 的即时补查，退出前等待现有工作结束。
func (r *TaskReconciler) Run(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	dueTimer := time.NewTimer(r.interval)
	dueTimer.Stop()
	defer dueTimer.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	finished := make(chan string, maxTaskReconcileParallel)
	running := make(map[string]bool, maxTaskReconcileParallel)
	var lastHand string
	for ctx.Err() == nil {
		var due <-chan time.Time
		if len(running) < maxTaskReconcileParallel {
			var nextDue time.Time
			lastHand, nextDue = r.dispatch(ctx, lastHand, running, finished, &workers)
			if len(running) < maxTaskReconcileParallel && !nextDue.IsZero() {
				dueTimer.Reset(time.Until(nextDue))
				due = dueTimer.C
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-due:
		case handID := <-finished:
			delete(running, handID)
		case peer := <-r.wakes:
			if peer.PrincipalID != "" && r.tasks.hub.PeerByType(hub.PeerHand, peer.ID) == peer {
				wakeCtx, cancel := context.WithTimeout(ctx, r.timeout)
				err := r.store.WakeTaskReconciliations(wakeCtx, peer.ID, peer.PrincipalID, time.Now())
				cancel()
				r.observeError(ctx, err)
			}
		}
		dueTimer.Stop()
	}
}

func (r *TaskReconciler) dispatch(ctx context.Context, lastHand string, running map[string]bool, finished chan<- string, workers *sync.WaitGroup) (string, time.Time) {
	peers := r.tasks.hub.PeersByType(hub.PeerHand)
	slices.SortFunc(peers, func(a, b *hub.Peer) int { return strings.Compare(a.ID, b.ID) })
	start, found := slices.BinarySearchFunc(peers, lastHand, func(peer *hub.Peer, id string) int { return strings.Compare(peer.ID, id) })
	if found {
		start++
	}
	var nextDue time.Time
	// 每次扫描从上一个设备继续，确保后面的设备不会被热门设备挡住。
	for offset := 0; offset < min(maxTaskReconcileScan, len(peers)); offset++ {
		if len(running) == maxTaskReconcileParallel || ctx.Err() != nil {
			break
		}
		peer := peers[(start+offset)%len(peers)]
		lastHand = peer.ID
		if running[peer.ID] || peer.PrincipalID == "" {
			continue
		}
		scanCtx, cancel := context.WithTimeout(ctx, r.timeout)
		candidate, ok, err := r.store.NextTaskReconciliation(scanCtx, peer.ID, peer.PrincipalID)
		cancel()
		if err != nil {
			r.observeError(ctx, err)
			continue
		}
		if !ok {
			continue
		}
		if candidate.DueAt.After(time.Now()) {
			if nextDue.IsZero() || candidate.DueAt.Before(nextDue) {
				nextDue = candidate.DueAt
			}
			continue
		}
		running[peer.ID] = true
		workers.Go(func() {
			r.reconcileTask(ctx, peer, candidate)
			finished <- peer.ID
		})
	}
	return lastHand, nextDue
}

func (r *TaskReconciler) reconcileTask(ctx context.Context, peer *hub.Peer, candidate TaskReconcileCandidate) {
	started := time.Now()
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	err := r.tasks.reconcileTask(queryCtx, peer, candidate)
	cancel()
	if ctx.Err() != nil {
		return
	}
	failures, next := 0, started.Add(r.interval)
	if err != nil {
		failures = min(max(candidate.Failures, 0)+1, 5)
		delay := min(r.interval*time.Duration(1<<(failures-1)), maxTaskReconcileBackoff)
		next = time.Now().Add(delay)
	}
	scheduleCtx, cancel := context.WithTimeout(ctx, r.timeout)
	scheduleErr := r.store.ScheduleTaskReconciliation(scheduleCtx, candidate.TaskID, peer.ID, peer.PrincipalID, next, failures)
	cancel()
	if scheduleErr != nil {
		r.observeError(ctx, scheduleErr)
		timer := time.NewTimer(r.interval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
}

func (r *TaskReconciler) observeError(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil && r.onError != nil {
		r.onError(err)
	}
}

func (s *TaskService) reconcileTask(ctx context.Context, peer *hub.Peer, candidate TaskReconcileCandidate) error {
	unlock, err := s.lockTaskContext(ctx, candidate.TaskID)
	if err != nil {
		return err
	}
	defer unlock()
	task, err := s.authorizedContext(ctx, candidate.TaskID, candidate.SessionID)
	if err != nil || task.ConfirmedTerminal() {
		return err
	}
	if task.HandID != peer.ID || s.hub.PeerByType(hub.PeerHand, task.HandID) != peer {
		return fmt.Errorf("task Hand connection changed before reconciliation")
	}
	if err := verifyTaskPeer(task, peer); err != nil {
		return err
	}
	refreshed, err := s.queryStatus(ctx, peer, task)
	if err != nil {
		if ctx.Err() == nil && !task.Stale {
			task.Stale, task.UpdatedAt = true, time.Now()
			if _, commitErr := s.saveSnapshot(ctx, task, TaskObservationLocal); commitErr != nil {
				return commitErr
			}
		}
		return err
	}
	_, err = s.saveSnapshot(ctx, refreshed, TaskObservationHand)
	return err
}
