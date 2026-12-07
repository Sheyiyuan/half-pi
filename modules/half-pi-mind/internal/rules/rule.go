// Package rules 定义任务失败报告规则与触发记录。
package rules

import (
	"errors"
	"time"
)

// ErrForbidden 表示规则主体或资源缺少当前授权。
var ErrForbidden = errors.New("rule scope is not authorized")

// ErrRevisionConflict 表示规则修订降低或已有修订的范围被修改。
var ErrRevisionConflict = errors.New("rule revision conflicts with persisted configuration")

// MaxTasks 是单条规则可绑定的已有任务数量上限。
const MaxTasks = 32

// Rule 配置一条任务失败报告规则。
type Rule struct {
	ID             string
	Revision       int64
	ConversationID string
	GroupID        string
	HandID         string
	PrincipalID    string
	TaskIDs        []string
	ExpiresAt      time.Time
}

// Trigger 将一次规则命中绑定至当时的规则修订和可信来源报告。
type Trigger struct {
	Sequence       int64
	ID             string
	RuleID         string
	RuleRevision   int64
	SourceReportID string
	TaskID         string
	ConversationID string
	GroupID        string
	HandID         string
	CreatedAt      time.Time
}
