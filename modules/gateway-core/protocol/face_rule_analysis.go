package protocol

import (
	"fmt"
	"time"
)

const (
	// FaceFeatureRuleAnalysis 协商规则授权及规则触发委派的投影。
	FaceFeatureRuleAnalysis FaceFeature = "rule_analysis.v1"
	// FaceScopeRulesManage 授予显式管理规则自动分析授权的权限。
	FaceScopeRulesManage FaceScope = "face:rules:manage"
	// TypeFaceRuleAnalysisSet 更新规则自动分析授权。
	TypeFaceRuleAnalysisSet = "face.rule.analysis.set"
	// FaceOperationRuleAnalysisSet 标识已持久化的规则授权结果。
	FaceOperationRuleAnalysisSet FaceOperation = "rule.analysis.set"
)

// FaceRuleAnalysisSet 启用或撤回一个规则的只读自动分析授权。
type FaceRuleAnalysisSet struct {
	RequestID        string     `json:"request_id"`
	ConversationID   string     `json:"conversation_id"`
	RuleID           string     `json:"rule_id"`
	ExpectedRevision int64      `json:"expected_revision"`
	Enabled          bool       `json:"enabled"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	AllowResult      bool       `json:"allow_result,omitempty"`
}

// FaceRuleAnalysisSetResult 投影规则自动分析授权的新修订。
type FaceRuleAnalysisSetResult struct {
	RuleID      string     `json:"rule_id"`
	Revision    int64      `json:"revision"`
	Enabled     bool       `json:"enabled"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	AllowResult bool       `json:"allow_result,omitempty"`
}

func validateFaceRuleAnalysisSet(v FaceRuleAnalysisSet) error {
	if !validFaceReportID(v.RequestID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(v.ConversationID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(v.RuleID, MaxFaceReportIDBytes) || v.ExpectedRevision < 0 {
		return fmt.Errorf("invalid rule analysis request")
	}
	return validateFaceRuleAnalysisState(v.Enabled, v.AllowResult, v.ExpiresAt)
}

func validateFaceRuleAnalysisSetResult(v FaceRuleAnalysisSetResult) error {
	if !validFaceReportID(v.RuleID, MaxFaceReportIDBytes) || v.Revision < 1 {
		return fmt.Errorf("invalid rule analysis result")
	}
	return validateFaceRuleAnalysisState(v.Enabled, v.AllowResult, v.ExpiresAt)
}

func validateFaceRuleAnalysisState(enabled, allowResult bool, expiresAt *time.Time) error {
	if enabled && (expiresAt == nil || expiresAt.IsZero()) || !enabled && (expiresAt != nil || allowResult) {
		return fmt.Errorf("invalid rule analysis grant state")
	}
	return nil
}
