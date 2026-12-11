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

type memoryTaskStore struct {
	mu    sync.Mutex
	tasks map[string]Task
}

func (s *memoryTaskStore) CreateRemoteTask(task Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks == nil {
		s.tasks = make(map[string]Task)
	}
	s.tasks[task.TaskID] = task
	return nil
}
func (s *memoryTaskStore) UpdateRemoteTask(task Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.tasks[task.TaskID]
	if protocol.IsTerminalTaskStatus(current.Status) && current.Status != task.Status {
		return errors.New("terminal task cannot regress")
	}
	s.tasks[task.TaskID] = task
	return nil
}
func (s *memoryTaskStore) CommitRemoteTask(_ context.Context, task Task, observation TaskObservation) (Task, error) {
	if task.ConfirmedTerminal() && observation != TaskObservationLocal {
		task.TerminalSource = observation
	}
	if err := s.UpdateRemoteTask(task); err != nil {
		return Task{}, err
	}
	return task, nil
}
func (s *memoryTaskStore) GetRemoteTask(id string) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.tasks[id]
	if !ok {
		return Task{}, errors.New("not found")
	}
	return task, nil
}
func (s *memoryTaskStore) GetRemoteTaskContext(_ context.Context, id string) (Task, error) {
	return s.GetRemoteTask(id)
}
func (s *memoryTaskStore) ListRemoteTasksBySession(sessionID string) ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var tasks []Task
	for _, task := range s.tasks {
		if task.SessionID == sessionID {
			tasks = append(tasks, task)
		}
	}
	return tasks, nil
}

func TestTaskServiceDeniesCrossSessionAndKeepsOfflineSnapshotStale(t *testing.T) {
	store := &memoryTaskStore{tasks: map[string]Task{"task-1": {
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool",
		ArgsDigest: "digest", Status: protocol.TaskRunning, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}}}
	authority := NewAuthority(hub.New(), NewRegistry(), nil)
	service := NewTaskService(authority, store)
	if _, err := service.Get(context.Background(), "session-b", "task-1"); !errors.Is(err, ErrTaskNotOwned) {
		t.Fatalf("cross-session error = %v", err)
	}
	task, err := service.Get(context.Background(), "session-a", "task-1")
	if err != nil || !task.Stale || task.Status != protocol.TaskRunning {
		t.Fatalf("offline snapshot = %+v, err=%v", task, err)
	}
}

func TestTransparentTaskLogRejectsSummaryAdmissionBeforeHandLookup(t *testing.T) {
	storage := &memoryTaskStore{tasks: map[string]Task{"task-1": {
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", DetailMode: protocol.FaceDetailModeSummary,
	}}}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), storage)
	if _, err := service.ReadTransparentLog(t.Context(), "session-a", "task-1", 0, 64); !errors.Is(err, ErrTaskResultHidden) {
		t.Fatalf("summary log read must be rejected before contacting the Hand: %v", err)
	}
	if _, err := service.ReadLog(t.Context(), "session-a", "task-1", 0, 64); !errors.Is(err, ErrHandOffline) {
		t.Fatalf("ordinary log path should still reach the Hand lookup: %v", err)
	}
}

func TestTaskServiceCancelKeepsOfflineSnapshotUnconfirmed(t *testing.T) {
	store := &memoryTaskStore{tasks: map[string]Task{"task-1": {
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool",
		Status: protocol.TaskRunning, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}}}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), store)
	if _, err := service.Cancel(context.Background(), "session-a", "task-1", "test"); !errors.Is(err, ErrHandOffline) || !errors.Is(err, ErrTaskCancelUnconfirmed) {
		t.Fatalf("offline cancel error = %v", err)
	}
	task, err := store.GetRemoteTask("task-1")
	if err != nil || !task.Stale || task.Status != protocol.TaskRunning {
		t.Fatalf("offline cancellation snapshot = %+v, %v", task, err)
	}
}

func TestTaskServiceCancelValidatesHandTerminalState(t *testing.T) {
	tests := []struct {
		name        string
		answer      protocol.TaskCancelStatus
		status      protocol.TaskStatus
		unconfirmed bool
	}{
		{name: "cancelled", answer: protocol.TaskCancelCancelled, status: protocol.TaskCancelled},
		{name: "completed", answer: protocol.TaskCancelAlreadyDone, status: protocol.TaskSucceeded},
		{name: "timed out", answer: protocol.TaskCancelAlreadyDone, status: protocol.TaskTimedOut},
		{name: "false cancellation", answer: protocol.TaskCancelCancelled, status: protocol.TaskSucceeded, unconfirmed: true},
		{name: "early already done", answer: protocol.TaskCancelAlreadyDone, status: protocol.TaskRunning, unconfirmed: true},
		{name: "failed while running", answer: protocol.TaskCancelFailed, status: protocol.TaskRunning, unconfirmed: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			const taskID, sessionID, handID = "task-1", "session-a", "cancel-hand"
			authority, hand, peer := newCancelAuthority(t, handID, NewRegistry())
			started := time.Now().Add(-time.Second)
			store := &memoryTaskStore{tasks: map[string]Task{taskID: {
				TaskID: taskID, SessionID: sessionID, HandID: handID, HandPrincipalID: peer.PrincipalID, Tool: "tool", Status: protocol.TaskRunning,
				CreatedAt: started, StartedAt: started, UpdatedAt: started,
			}}}
			service := NewTaskService(authority, store)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if deadline, ok := ctx.Deadline(); ok {
				_ = hand.Conn.SetReadDeadline(deadline)
			}
			cancelled := make(chan error, 1)
			go func() {
				_, err := service.Cancel(ctx, sessionID, taskID, "test")
				cancelled <- err
			}()
			env, err := hand.Read()
			if err != nil || env.Type != protocol.TypeTaskCancel {
				t.Fatalf("cancel request = %+v, %v", env, err)
			}
			request, err := protocol.DecodePayload[protocol.TaskCancel](&env)
			if err != nil || request.TaskID != taskID {
				t.Fatalf("cancel request payload = %+v, %v", request, err)
			}
			reply, err := protocol.NewEnvelope(request.ID, protocol.TypeTaskCancelResult, protocol.TaskCancelResult{ID: request.ID, TaskID: taskID, Status: test.answer})
			if err != nil {
				t.Fatal(err)
			}
			if err := hand.Send(*reply); err != nil {
				t.Fatal(err)
			}
			env, err = hand.Read()
			if err != nil || env.Type != protocol.TypeTaskStatusReq {
				t.Fatalf("status request = %+v, %v", env, err)
			}
			statusRequest, err := protocol.DecodePayload[protocol.TaskStatusReq](&env)
			if err != nil || statusRequest.TaskID != taskID {
				t.Fatalf("status request payload = %+v, %v", statusRequest, err)
			}
			status := protocol.TaskStatusResp{ID: statusRequest.ID, TaskID: taskID, Tool: "tool", Status: test.status,
				CreatedAt: started.UnixMilli(), StartedAt: started.UnixMilli()}
			if protocol.IsTerminalTaskStatus(test.status) {
				status.FinishedAt = time.Now().UnixMilli()
			}
			reply, err = protocol.NewEnvelope(statusRequest.ID, protocol.TypeTaskStatusResp, status)
			if err != nil {
				t.Fatal(err)
			}
			if err := hand.Send(*reply); err != nil {
				t.Fatal(err)
			}
			err = <-cancelled
			if test.unconfirmed && !errors.Is(err, ErrTaskCancelUnconfirmed) || !test.unconfirmed && err != nil {
				t.Fatalf("cancel error = %v, unconfirmed=%v", err, test.unconfirmed)
			}
			task, err := store.GetRemoteTask(taskID)
			wantStatus := test.status
			if test.unconfirmed && !protocol.IsTerminalTaskStatus(test.status) {
				wantStatus = protocol.TaskRunning
			}
			if err != nil || task.Status != wantStatus || task.Stale != (test.unconfirmed && !protocol.IsTerminalTaskStatus(test.status)) {
				t.Fatalf("cancel snapshot = %+v, %v", task, err)
			}
		})
	}
}

func TestTaskServiceGetReturnsCallerCancellationWhileMarkingStale(t *testing.T) {
	store := &memoryTaskStore{tasks: map[string]Task{"task-1": {
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool",
		Status: protocol.TaskPending, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}}}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), store)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.Get(ctx, "session-a", "task-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get error = %v, want context cancellation", err)
	}
	task, _ := store.GetRemoteTask("task-1")
	if !task.Stale || task.Status != protocol.TaskPending {
		t.Fatalf("stale task = %+v", task)
	}
}

func TestTaskServiceStartRunCanSucceedBeforeTaskLaterFails(t *testing.T) {
	store := &memoryTaskStore{}
	authority := NewAuthority(hub.New(), NewRegistry(), nil)
	service := NewTaskService(authority, store)
	if err := service.CreateStartSnapshot(Task{
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool", ArgsDigest: "digest",
	}); err != nil {
		t.Fatal(err)
	}
	task, err := service.ApplyStartResult("task-1", "session-a", protocol.RPCResult{
		RunID: "task-1", Success: true, TaskID: "task-1", TaskStatus: protocol.TaskRunning,
	})
	if err != nil || task.Status != protocol.TaskRunning || task.Stale {
		t.Fatalf("start snapshot = %+v, err=%v", task, err)
	}
	task.Status, task.Error, task.Stale, task.FinishedAt, task.UpdatedAt = protocol.TaskFailed, "later", false, time.Now(), time.Now()
	if err := store.UpdateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	got, _ := store.GetRemoteTask("task-1")
	if got.Status != protocol.TaskFailed || got.Error != "later" {
		t.Fatalf("later task snapshot = %+v", got)
	}
}

func TestTaskServiceTerminalStartResultRequiresReconciliation(t *testing.T) {
	store := &memoryTaskStore{}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), store)
	if err := service.CreateStartSnapshot(Task{
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool", ArgsDigest: "digest",
	}); err != nil {
		t.Fatal(err)
	}
	task, err := service.ApplyStartResult("task-1", "session-a", protocol.RPCResult{
		RunID: "task-1", Success: true, TaskID: "task-1", TaskStatus: protocol.TaskSucceeded,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !task.Stale || !task.FinishedAt.IsZero() {
		t.Fatalf("terminal start snapshot = %+v", task)
	}
}

func TestTaskServiceStaleSnapshotPreservesExecutionError(t *testing.T) {
	store := &memoryTaskStore{tasks: map[string]Task{"task-1": {
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool",
		Status: protocol.TaskFailed, Error: "execution failed", CreatedAt: time.Now(), FinishedAt: time.Now(), UpdatedAt: time.Now(),
	}}}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), store)
	task, err := service.Get(context.Background(), "session-a", "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if !task.Stale || task.Error != "execution failed" {
		t.Fatalf("offline snapshot = %+v", task)
	}
}

func TestTaskServiceFailStartCreatesTerminalTask(t *testing.T) {
	store := &memoryTaskStore{}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), store)
	if err := service.CreateStartSnapshot(Task{
		TaskID: "task-1", SessionID: "session-a", HandID: "hand-1", Tool: "tool", ArgsDigest: "digest",
	}); err != nil {
		t.Fatal(err)
	}
	task, err := service.FailStart("task-1", "session-a", "rejected")
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != protocol.TaskLost || task.Stale || task.FinishedAt.IsZero() || task.Error != "rejected" {
		t.Fatalf("failed start snapshot = %+v", task)
	}
}

func TestTaskServiceLocksOnlySameTask(t *testing.T) {
	store := &memoryTaskStore{tasks: map[string]Task{
		"task-a": {TaskID: "task-a", SessionID: "session-a", Status: protocol.TaskPending},
		"task-b": {TaskID: "task-b", SessionID: "session-a", Status: protocol.TaskPending},
	}}
	service := NewTaskService(NewAuthority(hub.New(), NewRegistry(), nil), store)
	unlockA := service.lockTask("task-a")

	differentDone := make(chan error, 1)
	go func() {
		_, err := service.ApplyStartResult("task-b", "session-a", protocol.RPCResult{
			RunID: "task-b", Success: true, TaskID: "task-b", TaskStatus: protocol.TaskRunning,
		})
		differentDone <- err
	}()
	select {
	case err := <-differentDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("task-b was blocked by task-a lock")
	}

	sameDone := make(chan error, 1)
	go func() {
		_, err := service.ApplyStartResult("task-a", "session-a", protocol.RPCResult{
			RunID: "task-a", Success: true, TaskID: "task-a", TaskStatus: protocol.TaskRunning,
		})
		sameDone <- err
	}()
	select {
	case err := <-sameDone:
		t.Fatalf("task-a operation completed while its lock was held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlockA()
	select {
	case err := <-sameDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("task-a operation remained blocked after unlock")
	}
}
