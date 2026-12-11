package remoteexec

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type scheduledTaskFixture struct {
	mu        sync.Mutex
	candidate TaskReconcileCandidate
	next      time.Time
	scheduled chan int
}

func (s *scheduledTaskFixture) NextTaskReconciliation(_ context.Context, _, _ string) (TaskReconcileCandidate, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := s.candidate
	candidate.DueAt = s.next
	return candidate, true, nil
}

func (s *scheduledTaskFixture) ScheduleTaskReconciliation(_ context.Context, _, _, _ string, next time.Time, failures int) error {
	s.mu.Lock()
	s.next, s.candidate.Failures = next, failures
	s.mu.Unlock()
	s.scheduled <- failures
	return nil
}

func (s *scheduledTaskFixture) WakeTaskReconciliations(_ context.Context, _, _ string, now time.Time) error {
	s.mu.Lock()
	s.next, s.candidate.Failures = now, 0
	s.mu.Unlock()
	return nil
}

func TestTaskReconcilerWakesBackedOffOnlineTask(t *testing.T) {
	testTaskReconcilerDispatch(t, time.Hour, true)
}

func TestTaskReconcilerDispatchesAtPersistedDeadline(t *testing.T) {
	testTaskReconcilerDispatch(t, 100*time.Millisecond, false)
}

func testTaskReconcilerDispatch(t *testing.T, delay time.Duration, wake bool) {
	t.Helper()
	authority, hand, peer := newCancelAuthority(t, "reconcile-hand", NewRegistry())
	const taskID = "reconcile-task"
	const sessionID = "reconcile-session"
	now := time.Now().Truncate(time.Millisecond)
	store := &memoryTaskStore{}
	if err := store.CreateRemoteTask(Task{
		TaskID: taskID, SessionID: sessionID, HandID: peer.ID, HandPrincipalID: peer.PrincipalID, Tool: "exec_command", Status: protocol.TaskRunning,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	schedule := &scheduledTaskFixture{
		candidate: TaskReconcileCandidate{TaskID: taskID, SessionID: sessionID, Failures: 3},
		next:      now.Add(delay), scheduled: make(chan int, 1),
	}
	reconciler := NewTaskReconciler(NewTaskService(authority, store), schedule, nil)
	reconciler.interval = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		reconciler.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("reconciler did not stop")
		}
	})
	_ = hand.Conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if wake {
		reconciler.WakeHand(peer)
	}
	env, err := hand.Read()
	if err != nil || env.Type != protocol.TypeTaskStatusReq {
		t.Fatalf("background status query = %+v, %v", env, err)
	}
	request, err := protocol.DecodePayload[protocol.TaskStatusReq](&env)
	if err != nil || request.TaskID != taskID {
		t.Fatalf("status query payload = %+v, %v", request, err)
	}
	if !wake && time.Now().Before(now.Add(delay)) {
		t.Fatal("background queried before the persisted deadline")
	}
	reply, err := protocol.NewEnvelope(request.ID, protocol.TypeTaskStatusResp, protocol.TaskStatusResp{
		ID: request.ID, TaskID: taskID, Tool: "exec_command", Status: protocol.TaskSucceeded,
		CreatedAt: now.UnixMilli(), StartedAt: now.UnixMilli(), FinishedAt: now.UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hand.Send(*reply); err != nil {
		t.Fatal(err)
	}
	select {
	case failures := <-schedule.scheduled:
		if failures != 0 {
			t.Fatalf("expected successful reconciliation, failures = %d", failures)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reconciler did not record its attempt")
	}
	task, err := store.GetRemoteTask(taskID)
	if err != nil || !task.ConfirmedTerminal() || task.TerminalSource != TaskObservationHand {
		t.Fatalf("background committed task = %+v, %v", task, err)
	}
}

func TestTaskReconciliationTaskLockUsesQueryDeadline(t *testing.T) {
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), &memoryTaskStore{})
	unlock := service.lockTask("busy-task")
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- service.reconcileTask(ctx, nil, TaskReconcileCandidate{TaskID: "busy-task"})
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("busy task query = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("background worker waited past its lock deadline")
	}
}
