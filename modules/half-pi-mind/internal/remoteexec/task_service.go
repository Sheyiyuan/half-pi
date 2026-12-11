package remoteexec

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/observer"
)

const taskSnapshotTimeout = 2 * time.Second

// Task 是 Mind 持久化的后台任务快照，不含原始参数和 Hand 文件路径。
type Task struct {
	TaskID          string                  `json:"task_id"`
	SessionID       string                  `json:"session_id"`
	HandID          string                  `json:"hand_id"`
	HandPrincipalID string                  `json:"-"`
	Tool            string                  `json:"tool"`
	ArgsDigest      string                  `json:"-"`
	WorkspaceDigest string                  `json:"-"`
	ContractDigest  string                  `json:"-"`
	DetailMode      protocol.FaceDetailMode `json:"detail_mode"`
	Status          protocol.TaskStatus     `json:"status"`
	CreatedAt       time.Time               `json:"created_at"`
	StartedAt       time.Time               `json:"started_at,omitempty"`
	FinishedAt      time.Time               `json:"finished_at,omitempty"`
	UpdatedAt       time.Time               `json:"updated_at"`
	LogBytes        int64                   `json:"log_bytes"`
	Truncated       bool                    `json:"truncated"`
	Stale           bool                    `json:"stale"`
	Error           string                  `json:"error,omitempty"`
	TerminalSource  TaskObservation         `json:"-"`
}

// TaskObservation 区分待确认快照、Hand 权威状态和 Mind 明确未接纳。
type TaskObservation string

const (
	TaskObservationLocal       TaskObservation = ""
	TaskObservationHand        TaskObservation = "hand"
	TaskObservationNotAdmitted TaskObservation = "start_not_admitted"
)

// ConfirmedTerminal 报告任务是否已有权威终态，包括旧库中已结算的任务。
func (task Task) ConfirmedTerminal() bool {
	return protocol.IsTerminalTaskStatus(task.Status) && !task.FinishedAt.IsZero()
}

// TaskStore 持久化后台任务元数据。
type TaskStore interface {
	CreateRemoteTask(Task) error
	CommitRemoteTask(context.Context, Task, TaskObservation) (Task, error)
	GetRemoteTaskContext(context.Context, string) (Task, error)
	ListRemoteTasksBySession(string) ([]Task, error)
}

type protectionTaskStore interface {
	ListRemoteProtectionTasks() ([]ProtectionSeed, error)
}

var (
	// ErrTaskNotOwned 表示任务不属于当前会话。
	ErrTaskNotOwned = fmt.Errorf("task is not owned by current session")
	// ErrHandOffline 表示任务所属 Hand 当前离线。
	ErrHandOffline = fmt.Errorf("task Hand is offline")
	// ErrHandPrincipalMismatch 表示在线 Hand 的主体身份与任务创建时的主体不匹配或无法验证。
	ErrHandPrincipalMismatch = errors.New("task Hand principal mismatch")
	// ErrTaskCancelUnconfirmed 表示取消结果尚未由 Hand 持久状态确认。
	ErrTaskCancelUnconfirmed = errors.New("task cancellation is unconfirmed")
	// ErrTaskResultUnavailable 表示任务尚未终结或 Hand 未保留结构化结果。
	ErrTaskResultUnavailable = fmt.Errorf("task result is unavailable")
	// ErrTaskResultHidden 表示任务在 summary detail mode 下接纳，不能返回结构化结果。
	ErrTaskResultHidden = fmt.Errorf("task result is hidden by its admission detail mode")
)

// TaskService 是进程级后台任务服务。
type TaskService struct {
	hub           *hub.Hub
	pending       func(string, time.Duration, *hub.Peer) (<-chan protocol.Envelope, func())
	store         TaskStore
	locksMu       sync.Mutex
	locks         map[string]*taskLock
	changes       observer.Hub[Task]
	protection    *ProtectionIndex
	protectionErr error
}

// Subscribe 注册后台任务快照变化观察者。
func (s *TaskService) Subscribe(subscriber func(Task)) func() {
	return s.changes.Subscribe(subscriber)
}

type taskLock struct {
	gate chan struct{}
	refs int
}

// NewTaskService 创建共享后台任务服务。
func NewTaskService(authority *Authority, store TaskStore) *TaskService {
	service := &TaskService{
		hub: authority.Hub, pending: authority.PendingPeerCall, store: store,
		locks: make(map[string]*taskLock), protection: authority.Registry.ProtectionIndex(),
	}
	if source, ok := store.(protectionTaskStore); ok {
		seeds, err := source.ListRemoteProtectionTasks()
		if err != nil {
			service.protectionErr = fmt.Errorf("load remote protection tasks: %w", err)
		} else {
			service.protection.seed(seeds)
		}
	}
	return service
}

// ProtectionIndex 返回与 RemoteRun Registry 共享的远程工作保护索引。
func (s *TaskService) ProtectionIndex() *ProtectionIndex {
	if s == nil {
		return nil
	}
	return s.protection
}

// ProtectionSnapshot 返回恢复完成的受保护工作快照；水合失败时 fail closed。
func (s *TaskService) ProtectionSnapshot(sessionID string) (ProtectionSnapshot, error) {
	if s == nil || s.protection == nil {
		return ProtectionSnapshot{}, fmt.Errorf("remote protection index is unavailable")
	}
	if s.protectionErr != nil {
		return ProtectionSnapshot{}, s.protectionErr
	}
	return s.protection.Snapshot(sessionID), nil
}

// CreateStartSnapshot 在发送后台 RPC 前持久化 stale 快照。
func (s *TaskService) CreateStartSnapshot(task Task) error {
	if task.TaskID == "" || task.ArgsDigest == "" {
		return fmt.Errorf("task id and args digest are required")
	}
	if task.SessionID == "" || task.HandID == "" || task.Tool == "" {
		return fmt.Errorf("session, hand and tool are required")
	}
	if task.DetailMode == "" {
		task.DetailMode = protocol.FaceDetailModeSummary
	}
	now := time.Now()
	task.Status = protocol.TaskPending
	task.CreatedAt, task.UpdatedAt, task.Stale = now, now, true
	if err := s.store.CreateRemoteTask(task); err != nil {
		return err
	}
	s.notify(task)
	return nil
}

// ApplyStartResult 保存 durable start run 返回的任务字段。
func (s *TaskService) ApplyStartResult(taskID, sessionID string, result protocol.RPCResult) (Task, error) {
	defer s.lockTask(taskID)()
	task, err := s.authorized(taskID, sessionID)
	if err != nil {
		return Task{}, err
	}
	if result.TaskID != taskID || result.TaskStatus == "" {
		return Task{}, fmt.Errorf("background start result does not identify task %q", taskID)
	}
	if task.ConfirmedTerminal() {
		return task, nil
	}
	task.Status, task.Stale, task.UpdatedAt = result.TaskStatus, false, time.Now()
	if protocol.IsTerminalTaskStatus(result.TaskStatus) {
		// RPCResult only carries status; terminal timestamps and log metadata require a status query.
		task.Stale = true
	}
	if result.Error != "" {
		task.Error = result.Error
	}
	return s.saveSnapshot(context.Background(), task, TaskObservationLocal)
}

// MarkStartStale 保留可查询的合法任务状态并记录启动阶段的不确定结果。
func (s *TaskService) MarkStartStale(taskID, sessionID, message string) (Task, error) {
	defer s.lockTask(taskID)()
	task, err := s.authorized(taskID, sessionID)
	if err != nil {
		return Task{}, err
	}
	if task.ConfirmedTerminal() {
		return task, nil
	}
	task.Stale, task.UpdatedAt = true, time.Now()
	if task.Error == "" {
		task.Error = message
	}
	return s.saveSnapshot(context.Background(), task, TaskObservationLocal)
}

// FailStart 将确定未被 Hand 接纳的后台启动收敛为本地 lost 终态。
func (s *TaskService) FailStart(taskID, sessionID, message string) (Task, error) {
	defer s.lockTask(taskID)()
	task, err := s.authorized(taskID, sessionID)
	if err != nil {
		return Task{}, err
	}
	now := time.Now()
	task.Status, task.FinishedAt, task.UpdatedAt = protocol.TaskLost, now, now
	task.Stale, task.Error = false, message
	return s.saveSnapshot(context.Background(), task, TaskObservationNotAdmitted)
}

// Get 返回任务快照；在线时先向当前同 ID Hand 对账。
func (s *TaskService) Get(ctx context.Context, sessionID, taskID string) (Task, error) {
	// 即使调用方已取消，也要核对归属并保留原有的 stale 标记。
	snapshotCtx, stopSnapshot := context.WithTimeout(context.WithoutCancel(ctx), taskSnapshotTimeout)
	defer stopSnapshot()
	unlock, err := s.lockTaskContext(snapshotCtx, taskID)
	if err != nil {
		return Task{}, errors.Join(ctx.Err(), err)
	}
	defer unlock()
	task, err := s.authorizedContext(snapshotCtx, taskID, sessionID)
	if err != nil {
		return Task{}, err
	}
	if task.TerminalSource == TaskObservationNotAdmitted {
		return task, nil
	}
	if err := ctx.Err(); err != nil {
		_, _ = s.markStale(task)
		return Task{}, err
	}
	peer, err := s.evidencePeer(ctx, task)
	if err != nil {
		if errors.Is(err, ErrDeviceConnectionChanged) || errors.Is(err, ErrHandPrincipalMismatch) {
			return Task{}, err
		}
		return s.markStale(task)
	}
	return s.refresh(ctx, peer, task)
}

func (s *TaskService) refresh(ctx context.Context, peer *hub.Peer, task Task) (Task, error) {
	updated, err := s.queryStatus(ctx, peer, task)
	if err != nil {
		_, staleErr := s.markStale(task)
		return Task{}, errors.Join(err, staleErr)
	}
	return s.saveSnapshot(ctx, updated, TaskObservationHand)
}

func (s *TaskService) queryStatus(ctx context.Context, peer *hub.Peer, task Task) (Task, error) {
	if err := verifyTaskPeer(task, peer); err != nil {
		return Task{}, err
	}
	reqID := protocol.MustNewMsgID()
	env, err := s.call(ctx, peer, reqID, protocol.TypeTaskStatusReq, protocol.TaskStatusReq{ID: reqID, TaskID: task.TaskID})
	if err != nil {
		return Task{}, err
	}
	if env.Type == protocol.TypeError {
		return Task{}, decodeRemoteError(env)
	}
	resp, err := protocol.DecodePayload[protocol.TaskStatusResp](&env)
	if err != nil || protocol.ValidateTaskStatusResp(resp) != nil || resp.ID != reqID || resp.TaskID != task.TaskID || resp.Tool != task.Tool {
		return Task{}, fmt.Errorf("invalid task status response")
	}
	if s.hub.PeerByType(hub.PeerHand, task.HandID) != peer {
		return Task{}, fmt.Errorf("task Hand connection changed during status query")
	}
	task.Status, task.CreatedAt = resp.Status, time.UnixMilli(resp.CreatedAt)
	task.StartedAt, task.FinishedAt = unixMilli(resp.StartedAt), unixMilli(resp.FinishedAt)
	task.LogBytes, task.Truncated, task.Error = resp.LogBytes, resp.Truncated, resp.Error
	task.Stale, task.UpdatedAt = false, time.Now()
	return task, nil
}

func (s *TaskService) saveSnapshot(ctx context.Context, task Task, observation TaskObservation) (Task, error) {
	committed, err := s.store.CommitRemoteTask(ctx, task, observation)
	if err != nil {
		return Task{}, err
	}
	s.notify(committed)
	return committed, nil
}

func (s *TaskService) markStale(task Task) (Task, error) {
	task.Stale, task.UpdatedAt = true, time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), taskSnapshotTimeout)
	defer cancel()
	return s.saveSnapshot(ctx, task, TaskObservationLocal)
}

func (s *TaskService) notify(task Task) {
	s.protection.observeTask(task)
	s.changes.Publish(task)
}

// List 返回当前会话拥有的任务。
func (s *TaskService) List(sessionID string) ([]Task, error) {
	tasks, err := s.store.ListRemoteTasksBySession(sessionID)
	for index, task := range tasks {
		if !task.ConfirmedTerminal() {
			peer := s.hub.PeerByType(hub.PeerHand, task.HandID)
			if peer == nil || verifyTaskPeer(task, peer) != nil {
				tasks[index].Stale = true
			}
		}
	}
	return tasks, err
}

// ReadLog 从 Hand 按有界字节范围读取日志。
func (s *TaskService) ReadLog(ctx context.Context, sessionID, taskID string, offset int64, limit int) (protocol.TaskLogResp, error) {
	return s.readLog(ctx, sessionID, taskID, offset, limit, false)
}

// ReadTransparentLog 仅读取接纳时允许查看正文的任务日志。
func (s *TaskService) ReadTransparentLog(ctx context.Context, sessionID, taskID string, offset int64, limit int) (protocol.TaskLogResp, error) {
	return s.readLog(ctx, sessionID, taskID, offset, limit, true)
}

func (s *TaskService) readLog(ctx context.Context, sessionID, taskID string, offset int64, limit int, requireTransparent bool) (protocol.TaskLogResp, error) {
	task, err := s.authorizedContext(ctx, taskID, sessionID)
	if err != nil {
		return protocol.TaskLogResp{}, err
	}
	if requireTransparent && task.DetailMode != protocol.FaceDetailModeTransparent {
		return protocol.TaskLogResp{}, ErrTaskResultHidden
	}
	reqID := protocol.MustNewMsgID()
	req := protocol.TaskLogReq{ID: reqID, TaskID: taskID, Offset: offset, Limit: limit}
	if err := protocol.ValidateTaskLogReq(req); err != nil {
		return protocol.TaskLogResp{}, err
	}
	peer, err := s.evidencePeer(ctx, task)
	if err != nil {
		return protocol.TaskLogResp{}, err
	}
	env, err := s.call(ctx, peer, reqID, protocol.TypeTaskLogReq, req)
	if err != nil {
		return protocol.TaskLogResp{}, err
	}
	if env.Type == protocol.TypeError {
		return protocol.TaskLogResp{}, decodeRemoteError(env)
	}
	resp, err := protocol.DecodePayload[protocol.TaskLogResp](&env)
	if err != nil || protocol.ValidateTaskLogResp(resp) != nil || resp.ID != reqID || resp.TaskID != taskID || resp.Offset != offset {
		return protocol.TaskLogResp{}, fmt.Errorf("invalid task log response")
	}
	return resp, nil
}

// Result 从 Hand 按需读取后台任务权威结构化结果，不在 Mind 持久化正文。
func (s *TaskService) Result(ctx context.Context, sessionID, taskID string) (protocol.TaskResultResp, error) {
	task, err := s.authorized(taskID, sessionID)
	if err != nil {
		return protocol.TaskResultResp{}, err
	}
	if task.DetailMode != protocol.FaceDetailModeTransparent {
		return protocol.TaskResultResp{}, ErrTaskResultHidden
	}
	if task.TerminalSource == TaskObservationNotAdmitted {
		return protocol.TaskResultResp{}, ErrTaskResultUnavailable
	}
	peer, err := s.evidencePeer(ctx, task)
	if err != nil {
		return protocol.TaskResultResp{}, err
	}
	if task.Stale || !task.ConfirmedTerminal() {
		unlock, err := s.lockTaskContext(ctx, taskID)
		if err != nil {
			return protocol.TaskResultResp{}, err
		}
		task, err = s.authorized(taskID, sessionID)
		if err == nil && (task.Stale || !task.ConfirmedTerminal()) {
			peer, err = s.evidencePeer(ctx, task)
			if err == nil {
				task, err = s.refresh(ctx, peer, task)
			}
		}
		unlock()
		if err != nil {
			return protocol.TaskResultResp{}, err
		}
	}
	if !task.ConfirmedTerminal() || task.TerminalSource == TaskObservationNotAdmitted {
		return protocol.TaskResultResp{}, ErrTaskResultUnavailable
	}
	reqID := protocol.MustNewMsgID()
	req := protocol.TaskResultReq{ID: reqID, TaskID: taskID}
	env, err := s.call(ctx, peer, reqID, protocol.TypeTaskResultReq, req)
	if err != nil {
		return protocol.TaskResultResp{}, err
	}
	if env.Type == protocol.TypeError {
		return protocol.TaskResultResp{}, fmt.Errorf("%w: %v", ErrTaskResultUnavailable, decodeRemoteError(env))
	}
	resp, err := protocol.DecodePayload[protocol.TaskResultResp](&env)
	if err != nil || protocol.ValidateTaskResultResp(resp) != nil || resp.ID != reqID || resp.TaskID != taskID {
		return protocol.TaskResultResp{}, fmt.Errorf("invalid task result response")
	}
	return resp, nil
}

// Cancel 请求 Hand 取消任务，不触发第二次交互审批。
func (s *TaskService) Cancel(ctx context.Context, sessionID, taskID, reason string) (protocol.TaskCancelResult, error) {
	unlock, err := s.lockTaskContext(ctx, taskID)
	if err != nil {
		return protocol.TaskCancelResult{}, errors.Join(ErrTaskCancelUnconfirmed, err)
	}
	defer unlock()
	task, err := s.authorizedContext(ctx, taskID, sessionID)
	if err != nil {
		return protocol.TaskCancelResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return protocol.TaskCancelResult{}, s.cancelUnconfirmed(task, err)
	}
	reqID := protocol.MustNewMsgID()
	req := protocol.TaskCancel{ID: reqID, TaskID: taskID, Reason: reason}
	peer, err := s.taskPeer(task)
	if err != nil {
		return protocol.TaskCancelResult{}, s.cancelUnconfirmed(task, err)
	}
	env, err := s.call(ctx, peer, reqID, protocol.TypeTaskCancel, req)
	if err != nil {
		return protocol.TaskCancelResult{}, s.cancelUnconfirmed(task, err)
	}
	if env.Type == protocol.TypeError {
		return protocol.TaskCancelResult{}, s.cancelUnconfirmed(task, decodeRemoteError(env))
	}
	resp, err := protocol.DecodePayload[protocol.TaskCancelResult](&env)
	if err != nil || protocol.ValidateTaskCancelResult(resp) != nil || resp.ID != reqID || resp.TaskID != taskID {
		return protocol.TaskCancelResult{}, s.cancelUnconfirmed(task, fmt.Errorf("invalid task cancel response"))
	}
	refreshed, reconcileErr := s.queryStatus(ctx, peer, task)
	if reconcileErr != nil {
		return resp, s.cancelUnconfirmed(task, fmt.Errorf("reconcile task cancel response %s: %w", resp.Status, reconcileErr))
	}
	terminal := protocol.IsTerminalTaskStatus(refreshed.Status)
	confirmed := resp.Status == protocol.TaskCancelCancelled && refreshed.Status == protocol.TaskCancelled ||
		resp.Status == protocol.TaskCancelAlreadyDone && terminal && refreshed.Status != protocol.TaskCancelled
	if !confirmed && !terminal {
		err := fmt.Errorf("task cancel response %s has no confirmation in task status %s", resp.Status, refreshed.Status)
		return resp, s.cancelUnconfirmed(task, err)
	}
	if _, err := s.saveSnapshot(ctx, refreshed, TaskObservationHand); err != nil {
		return resp, s.cancelUnconfirmed(task, fmt.Errorf("save reconciled task cancellation: %w", err))
	}
	if resp.Status == protocol.TaskCancelFailed {
		return resp, fmt.Errorf("Hand failed to cancel task: %s", resp.Error)
	}
	if !confirmed {
		return resp, fmt.Errorf("%w: response %s disagrees with task status %s", ErrTaskCancelUnconfirmed, resp.Status, refreshed.Status)
	}
	return resp, nil
}

func (s *TaskService) cancelUnconfirmed(task Task, cause error) error {
	_, staleErr := s.markStale(task)
	return errors.Join(ErrTaskCancelUnconfirmed, cause, staleErr)
}

func (s *TaskService) lockTask(taskID string) func() {
	unlock, _ := s.lockTaskContext(context.Background(), taskID)
	return unlock
}

func (s *TaskService) lockTaskContext(ctx context.Context, taskID string) (func(), error) {
	s.locksMu.Lock()
	lock := s.locks[taskID]
	if lock == nil {
		lock = &taskLock{gate: make(chan struct{}, 1)}
		s.locks[taskID] = lock
	}
	lock.refs++
	s.locksMu.Unlock()
	release := func() {
		s.locksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(s.locks, taskID)
		}
		s.locksMu.Unlock()
	}
	select {
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case lock.gate <- struct{}{}:
		return func() { <-lock.gate; release() }, nil
	}
}

func (s *TaskService) authorized(taskID, sessionID string) (Task, error) {
	return s.authorizedContext(context.Background(), taskID, sessionID)
}

func (s *TaskService) authorizedContext(ctx context.Context, taskID, sessionID string) (Task, error) {
	task, err := s.store.GetRemoteTaskContext(ctx, taskID)
	if err != nil {
		return Task{}, fmt.Errorf("get remote task: %w", err)
	}
	if sessionID == "" || task.SessionID != sessionID {
		return Task{}, ErrTaskNotOwned
	}
	return task, nil
}

func (s *TaskService) currentPeer(handID string) (*hub.Peer, error) {
	peer := s.hub.PeerByType(hub.PeerHand, handID)
	if peer == nil || peer.Type != hub.PeerHand {
		return nil, fmt.Errorf("%w: %q", ErrHandOffline, handID)
	}
	return peer, nil
}

func verifyTaskPeer(task Task, peer *hub.Peer) error {
	if peer == nil || peer.Type != hub.PeerHand || peer.ID != task.HandID {
		return fmt.Errorf("%w: %q", ErrHandOffline, task.HandID)
	}
	if task.HandPrincipalID == "" || peer.PrincipalID == "" || peer.PrincipalID != task.HandPrincipalID {
		return fmt.Errorf("%w: hand %q", ErrHandPrincipalMismatch, task.HandID)
	}
	return nil
}

func (s *TaskService) taskPeer(task Task) (*hub.Peer, error) {
	peer, err := s.currentPeer(task.HandID)
	if err != nil {
		return nil, err
	}
	if err := verifyTaskPeer(task, peer); err != nil {
		return nil, err
	}
	return peer, nil
}

func (s *TaskService) evidencePeer(ctx context.Context, task Task) (*hub.Peer, error) {
	peer, err := s.taskPeer(task)
	if err != nil {
		if bound, _ := ctx.Value(taskEvidenceBindingKey{}).(*hub.Peer); bound != nil && errors.Is(err, ErrHandOffline) {
			return nil, ErrDeviceConnectionChanged
		}
		return nil, err
	}
	if bound, _ := ctx.Value(taskEvidenceBindingKey{}).(*hub.Peer); bound != nil && bound != peer {
		return nil, ErrDeviceConnectionChanged
	}
	return peer, nil
}

func (s *TaskService) call(ctx context.Context, peer *hub.Peer, reqID, typ string, payload any) (protocol.Envelope, error) {
	ch, cancel := s.pending(reqID, 0, peer)
	defer cancel()
	env, err := protocol.NewEnvelope(reqID, typ, payload)
	if err != nil {
		return protocol.Envelope{}, err
	}
	if err := s.hub.SendPeerContext(ctx, peer, *env); err != nil {
		return protocol.Envelope{}, err
	}
	select {
	case response := <-ch:
		return response, nil
	case <-ctx.Done():
		return protocol.Envelope{}, ctx.Err()
	}
}

func decodeRemoteError(env protocol.Envelope) error {
	msg, err := protocol.DecodePayload[protocol.ErrorMsg](&env)
	if err != nil {
		return err
	}
	return fmt.Errorf("Hand error %s: %s", msg.Code, msg.Message)
}

func unixMilli(value int64) time.Time {
	if value == 0 {
		return time.Time{}
	}
	return time.UnixMilli(value)
}
