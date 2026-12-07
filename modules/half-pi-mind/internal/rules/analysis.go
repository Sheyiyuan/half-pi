package rules

import (
	"errors"
	"time"
)

var (
	// ErrAnalysisForbidden 表示当前主体不能授权规则分析。
	ErrAnalysisForbidden = errors.New("rule authorization forbidden")
	// ErrAnalysisConflict 表示授权版本或请求摘要有冲突。
	ErrAnalysisConflict = errors.New("rule authorization conflict")
	// ErrAnalysisInvalid 表示规则分析请求缺少合法绑定。
	ErrAnalysisInvalid = errors.New("invalid rule analysis request")
)

// AnalysisRequest 绑定一次由 Face 主体显式提交的授权修改。
type AnalysisRequest struct {
	PrincipalID, RequestID, ConversationID, GroupID, RuleID, HandID, WorkspaceDigest string
	ExpectedRevision                                                                 int64
	Enabled, AllowResult                                                             bool
	ExpiresAt                                                                        time.Time
}

// AnalysisGrant 是授权修改的持久回执。
type AnalysisGrant struct {
	RuleID      string    `json:"rule_id"`
	Revision    int64     `json:"revision"`
	Enabled     bool      `json:"enabled"`
	AllowResult bool      `json:"allow_result"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
}
