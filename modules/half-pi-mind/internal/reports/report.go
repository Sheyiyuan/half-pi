// Package reports 定义由 Mind 持久保存的会话报告。
package reports

import (
	"errors"
	"time"
)

// SubjectKind 标识报告对应的持久资源类型。
type SubjectKind string

const (
	SubjectTask        SubjectKind = "task"
	SubjectApproval    SubjectKind = "approval"
	SubjectDelegation  SubjectKind = "delegation"
	SubjectRuleTrigger SubjectKind = "rule_trigger"
	SubjectWork        SubjectKind = "work"
)

// ReportKind 标识同一主体的一类报告。
type ReportKind string

const (
	KindTaskTerminal           ReportKind = "task_terminal"
	KindApprovalActionRequired ReportKind = "approval_action_required"
	KindDelegationTerminal     ReportKind = "delegation_terminal"
	KindRuleMatch              ReportKind = "rule_match"
	KindWorkTerminal           ReportKind = "work_terminal"
)

// Outcome 是允许写入报告的固定结论码。
type Outcome string

const (
	OutcomeSucceeded        Outcome = "succeeded"
	OutcomeFailed           Outcome = "failed"
	OutcomeCancelled        Outcome = "cancelled"
	OutcomeTimedOut         Outcome = "timed_out"
	OutcomeLost             Outcome = "lost"
	OutcomeStartNotAdmitted Outcome = "start_not_admitted"
	OutcomeExpired          Outcome = "expired"
	OutcomeInterrupted      Outcome = "interrupted"
)

// EvidenceKind 表示需要单独授权读取的证据类型。
type EvidenceKind string

const (
	EvidenceTaskStatus EvidenceKind = "task_status"
	EvidenceTaskResult EvidenceKind = "task_result"
	EvidenceTaskLog    EvidenceKind = "task_log"
	EvidenceChat       EvidenceKind = "chat"
	EvidenceRun        EvidenceKind = "run"
)

// EvidenceRef 指向权威资源，只包含类型和 ID。
type EvidenceRef struct {
	Kind EvidenceKind `json:"kind"`
	ID   string       `json:"id"`
}

// Report 保存会话可补查的结论和证据引用。
type Report struct {
	ReportID       string
	ConversationID string
	SubjectKind    SubjectKind
	SubjectID      string
	ReportKind     ReportKind
	Outcome        Outcome
	NeedsAction    bool
	Evidence       []EvidenceRef
	CreatedAt      time.Time
	FinishedAt     time.Time
	Sequence       int64
}

// ErrInvalidCursor 表示锚点缺失、不可见或不属于当前会话。
var ErrInvalidCursor = errors.New("invalid report cursor")

// Query 按当前可见主体读取报告，Before 和 After 互斥。
type Query struct {
	ConversationID         string
	VisibleKinds           []SubjectKind
	DelegationGroupID      string
	IncludeRuleDelegations bool
	RuleGroupID            string
	WorkGroupID            string
	Before                 string
	After                  string
	Limit                  int
}

// Page 包含按持久序号升序排列的报告及所选方向的续页状态。
type Page struct {
	Reports []Report
	HasMore bool
}
