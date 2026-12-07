// Package work 定义跨 Hand 只读诊断的持久工作、步骤和尝试。
package work

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

var (
	// ErrInvalid 表示工作请求不符合当前诊断模板。
	ErrInvalid = errors.New("invalid work request")
	// ErrForbidden 表示主体或证据超出工作授权范围。
	ErrForbidden = errors.New("work access denied")
	// ErrConflict 表示请求 ID 已绑定到不同的工作意图。
	ErrConflict = errors.New("work request ID is bound to another intent")
	// ErrCapacity 表示主体或进程的活跃工作达到上限。
	ErrCapacity = errors.New("work capacity is full")
	// ErrNotFound 表示指定会话不含该工作。
	ErrNotFound = errors.New("work not found")
	// ErrStateChanged 表示工作或尝试已变化，调用方需重新读取。
	ErrStateChanged = errors.New("work state changed")
)

const (
	// FailedStepOrdinal 是先执行的失败任务诊断步骤。
	FailedStepOrdinal = 1
	// BaselineStepOrdinal 是失败诊断成功后执行的基线步骤。
	BaselineStepOrdinal = 2
)

// Admission 绑定一次带显式证据范围的工作请求。
type Admission struct {
	ConversationID string
	GroupID        string
	PrincipalID    string
	RequestID      string
	IntentDigest   string
	FailedTaskID   string
	BaselineTaskID string
}

// CanonicalDigest 对已验证、无控制字符的工作字段生成稳定的意图摘要。
func (a Admission) CanonicalDigest() string {
	return lifecycle.HashString(strings.Join([]string{
		"work.create.v1", a.ConversationID, a.GroupID, a.FailedTaskID, a.BaselineTaskID,
	}, "\x00"))
}

// ControlAction 是工作发起主体可以显式提交的控制操作。
type ControlAction string

const (
	// ControlTakeover 停止当前执行及自动推进，等待安全接管。
	ControlTakeover ControlAction = "takeover"
	// ControlResume 从已确认停止的工作继续读取原来源。
	ControlResume ControlAction = "resume"
	// ControlCancel 永久停止工作，保留已提交的步骤和证据。
	ControlCancel ControlAction = "cancel"
)

// ControlState 是独立于工作生命周期的接管状态。
type ControlState string

const (
	// ControlStopping 表示已持久记录接管意图，正在等待子委派收束。
	ControlStopping ControlState = "stopping"
	// ControlPaused 表示当前没有未确认的执行，等待显式继续。
	ControlPaused ControlState = "paused"
	// ControlCancelling 表示已持久记录取消意图，正在等待子委派收束。
	ControlCancelling ControlState = "cancelling"
)

// ControlRequest 绑定当前主体对一个工作版本的控制操作。
type ControlRequest struct {
	ConversationID  string
	GroupID         string
	PrincipalID     string
	RequestID       string
	WorkID          string
	ExpectedVersion int64
	Action          ControlAction
}

// CanonicalDigest 对已经校验的控制请求计算可重放的语义摘要。
func (r ControlRequest) CanonicalDigest() string {
	return lifecycle.HashString(strings.Join([]string{
		"work.control.v1", r.ConversationID, r.GroupID, r.WorkID, string(r.Action), strconv.FormatInt(r.ExpectedVersion, 10),
	}, "\x00"))
}

// Status 是整个工作的持久状态。
type Status string

const (
	StatusQueued      Status = "queued"
	StatusRunning     Status = "running"
	StatusSucceeded   Status = "succeeded"
	StatusFailed      Status = "failed"
	StatusInterrupted Status = "interrupted"
	StatusCancelled   Status = "cancelled"
)

// Terminal 报告工作是否已写入最终状态。
func (status Status) Terminal() bool {
	return status == StatusSucceeded || status == StatusFailed || status == StatusInterrupted || status == StatusCancelled
}

// StepStatus 是顺序诊断步骤和执行尝试的持久状态。
type StepStatus string

const (
	StepPending     StepStatus = "pending"
	StepRunning     StepStatus = "running"
	StepSucceeded   StepStatus = "succeeded"
	StepFailed      StepStatus = "failed"
	StepInterrupted StepStatus = "interrupted"
	StepSkipped     StepStatus = "skipped"
)

// Record 是已接纳工作的持久快照，步骤按固定模板顺序排列。
type Record struct {
	ID             string
	ConversationID string
	GroupID        string
	PrincipalID    string
	RequestID      string
	IntentDigest   string
	Status         Status
	ControlState   ControlState
	Version        int64
	ReportID       string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	FinishedAt     time.Time
	Steps          []Step
}

// Step 保存工作接纳时冻结的任务和设备证据身份。
type Step struct {
	Ordinal         int
	TaskID          string
	HandID          string
	Tool            string
	WorkspaceDigest string
	ContractDigest  string
	Status          StepStatus
	Attempt         *Attempt
}

// Attempt 关联一次持久委派，详情从委派及其报告读取。
type Attempt struct {
	ID           string
	Number       int
	DelegationID string
	Status       StepStatus
	Queued       bool
	Version      int64
	ReportID     string
	CreatedAt    time.Time
	FinishedAt   time.Time
}
