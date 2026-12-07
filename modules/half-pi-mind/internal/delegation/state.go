package delegation

import (
	"context"
	"errors"
	"time"
)

// QueueTTL 限制工作尚未开始时可在队列中等待的时间。
const QueueTTL = 10 * time.Minute

const (
	StatusRunning          Status = "running"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusSucceeded        Status = "succeeded"
	StatusFailed           Status = "failed"
	StatusCancelled        Status = "cancelled"
	StatusInterrupted      Status = "interrupted"
)

// Terminal 判断委派状态是否已经收束。
func (status Status) Terminal() bool {
	switch status {
	case StatusSucceeded, StatusFailed, StatusCancelled, StatusInterrupted:
		return true
	default:
		return false
	}
}

// Reason 是宿主记录的稳定终态原因。
type Reason string

const (
	ReasonCompleted               Reason = "completed"
	ReasonWorkerFailed            Reason = "worker_failed"
	ReasonCancelled               Reason = "cancelled"
	ReasonInterrupted             Reason = "interrupted"
	ReasonExpired                 Reason = "queue_expired"
	ReasonPermissionRevoked       Reason = "permission_revoked"
	ReasonDeviceChanged           Reason = "device_changed"
	ReasonDeadlineExceeded        Reason = "deadline_exceeded"
	ReasonCancellationUnconfirmed Reason = "cancellation_unconfirmed"
	ReasonBudgetExceeded          Reason = "budget_exhausted"
	ReasonEvidenceUnavailable     Reason = "evidence_unavailable"
	ReasonApprovalRequired        Reason = "approval_required"
	ReasonApprovalDenied          Reason = "approval_denied"
	ReasonApprovalExpired         Reason = "approval_expired"
	ReasonDeviceUnavailable       Reason = "device_unavailable"
)

// Outcome 是宿主确认的终态与原因。
type Outcome struct {
	Status Status
	Reason Reason
	Result *Result
}

var (
	// ErrStateChanged 表示任务已由其他合法状态迁移占用。
	ErrStateChanged = errors.New("delegation state changed")
	// ErrQueueFull 表示全局排队容量耗尽。
	ErrQueueFull = errors.New("delegation queue is full")
	// ErrPrincipalQuota 表示主体的未终态委派达到限额。
	ErrPrincipalQuota = errors.New("delegation principal quota exceeded")
	// ErrDeviceUnavailable 表示绑定的设备暂时不可用。
	ErrDeviceUnavailable = errors.New("delegation device unavailable")
	// ErrDeviceChanged 表示设备工作区或契约和原接纳不一致。
	ErrDeviceChanged = errors.New("delegation device changed")
	// ErrEvidenceUnavailable 表示已授权的来源当前只能提供更少的证据。
	ErrEvidenceUnavailable = errors.New("delegation evidence unavailable")
	// ErrApprovalRequired 表示只读 Worker 遇到了需要显式审批的操作。
	ErrApprovalRequired = errors.New("delegation requires approval")
	// ErrApprovalDenied 表示本次冻结动作已被明确拒绝。
	ErrApprovalDenied = errors.New("delegation approval denied")
	// ErrApprovalExpired 表示原裁决在派发前已失效。
	ErrApprovalExpired = errors.New("delegation approval expired")
)

// Step 保存同一次远程派发的持久 run 与可选的 Hand task ID。
type Step struct {
	Sequence int
	RunID    string
	TaskID   string
}

// StepBinding 由 Worker 宿主给同一个委派步骤分配。
type StepBinding struct {
	DelegationID    string
	Sequence        int
	WorkspaceDigest string
}

type workerKey struct{}
type stepSequenceKey struct{}

type workerScope struct {
	id, conversationID, handID, workspaceDigest string
}

func withWorker(ctx context.Context, record Record) context.Context {
	return context.WithValue(ctx, workerKey{}, workerScope{
		id: record.ID, conversationID: record.Parent.ConversationID, handID: record.Grant.HandID,
		workspaceDigest: record.Grant.WorkspaceDigest,
	})
}

// WithStepSequence 绑定宿主分配的步骤序号，供设备服务在派发前关联持久 run。
func WithStepSequence(ctx context.Context, sequence int) context.Context {
	return context.WithValue(ctx, stepSequenceKey{}, sequence)
}

// DispatchStep 从 Worker 上下文核对不可由模型修改的设备与会话范围。
func DispatchStep(ctx context.Context, conversationID, handID string) (StepBinding, error) {
	scope, bound := ctx.Value(workerKey{}).(workerScope)
	if !bound {
		return StepBinding{}, nil
	}
	sequence, _ := ctx.Value(stepSequenceKey{}).(int)
	if sequence <= 0 || scope.id == "" || !validDigest(scope.workspaceDigest) || scope.conversationID != conversationID || scope.handID != handID {
		return StepBinding{}, ErrForbidden
	}
	return StepBinding{DelegationID: scope.id, Sequence: sequence, WorkspaceDigest: scope.workspaceDigest}, nil
}

// ChildState 表示已关联远程调用的确认状态。
type ChildState string

const (
	ChildActive  ChildState = "active"
	ChildStopped ChildState = "stopped"
	ChildUnknown ChildState = "unknown"
)

// ChildService 复用现有远程状态和取消权限，并且只处理已持久关联的子项。
type ChildService interface {
	Observe(context.Context, Record, Step) (ChildState, error)
	Cancel(context.Context, Record, Step) (ChildState, error)
}

// Worker 是受单设备上下文、执行预算和调度槽位约束的任务运行入口。
type Worker func(context.Context, Record) (Outcome, error)

// Eligibility 在尝试领取排队任务时校验当前设备与冻结授权。
type Eligibility func(context.Context, Record) error
