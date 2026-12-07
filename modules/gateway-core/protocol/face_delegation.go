package protocol

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// FaceFeatureDelegations 协商持久委派的授权、查询、取消与通知。
	FaceFeatureDelegations FaceFeature = "delegations.v1"
	// FaceFeatureDelegationApprovals 协商委派的单次审批状态和裁决信息。
	FaceFeatureDelegationApprovals FaceFeature = "delegation_approvals.v1"
	// FaceFeatureDelegationApprovalState 区分待批与已批准但尚未取得执行槽的委派。
	FaceFeatureDelegationApprovalState FaceFeature = "delegation_approval_state.v1"
	// TypeFaceDelegationList 列出指定会话的委派。
	TypeFaceDelegationList = "face.delegation.list"
	// TypeFaceDelegationGet 读取指定会话的委派详情。
	TypeFaceDelegationGet = "face.delegation.get"
	// TypeFaceDelegationCancel 请求取消指定会话的委派。
	TypeFaceDelegationCancel = "face.delegation.cancel"
	// FaceOperationDelegationList 标识委派分页结果。
	FaceOperationDelegationList FaceOperation = "delegation.list"
	// FaceOperationDelegationGet 标识委派详情结果。
	FaceOperationDelegationGet FaceOperation = "delegation.get"
	// FaceOperationDelegationCancel 标识已接纳取消请求的结果。
	FaceOperationDelegationCancel FaceOperation = "delegation.cancel"
	// FaceEventDelegationChanged 提示接收方补查指定版本。
	FaceEventDelegationChanged FaceEventType = "delegation.changed"
	// FaceErrorDelegationNotFound 表示当前会话没有可查询的指定委派。
	FaceErrorDelegationNotFound FaceErrorCode = "delegation_not_found"
	// DefaultFaceDelegationListLimit 是默认委派页尺寸。
	DefaultFaceDelegationListLimit = 20
	// MaxFaceDelegationListLimit 是最大委派页尺寸。
	MaxFaceDelegationListLimit = 50
	// MaxFaceDelegationTaskIDs 是显式授权的最大来源任务数。
	MaxFaceDelegationTaskIDs = 8
	// MaxFaceDelegationConclusionBytes 是委派结论的 UTF-8 字节上限。
	MaxFaceDelegationConclusionBytes = 4 << 10
)

// FaceDelegationAuthorization 绑定一轮 Chat 可以委派的设备和已有来源任务。
type FaceDelegationAuthorization struct {
	HandID  string   `json:"hand_id"`
	TaskIDs []string `json:"task_ids"`
}

// FaceDelegationList 分页查询会话委派，可按父 Chat 的持久关联 ID 筛选。
type FaceDelegationList struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	ParentChatID   string `json:"parent_chat_id,omitempty"`
	Cursor         string `json:"cursor,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// FaceDelegationListResult 按从新到旧的持久接纳顺序返回结果。
type FaceDelegationListResult struct {
	Delegations []FaceDelegation `json:"delegations"`
	NextCursor  string           `json:"next_cursor,omitempty"`
}

// FaceDelegationGet 读取当前会话拥有的委派。
type FaceDelegationGet struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	DelegationID   string `json:"delegation_id"`
}

// FaceDelegationCancel 记录取消意图，结果使用已提交的委派状态。
type FaceDelegationCancel struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	DelegationID   string `json:"delegation_id"`
}

// FaceDelegationStatus 是委派的持久生命周期状态。
type FaceDelegationStatus string

const (
	FaceDelegationQueued      FaceDelegationStatus = "queued"
	FaceDelegationRunning     FaceDelegationStatus = "running"
	FaceDelegationSucceeded   FaceDelegationStatus = "succeeded"
	FaceDelegationFailed      FaceDelegationStatus = "failed"
	FaceDelegationCancelled   FaceDelegationStatus = "cancelled"
	FaceDelegationInterrupted FaceDelegationStatus = "interrupted"
	// FaceDelegationAwaitingApproval 表示委派已释放执行槽并等待审批或重新领取。
	FaceDelegationAwaitingApproval FaceDelegationStatus = "awaiting_approval"
)

// Terminal 判断该状态是否有持久化终态。
func (status FaceDelegationStatus) Terminal() bool {
	switch status {
	case FaceDelegationSucceeded, FaceDelegationFailed, FaceDelegationCancelled, FaceDelegationInterrupted:
		return true
	default:
		return false
	}
}

// FaceDelegation 投影当前身份可读取的委派状态与证据入口。
type FaceDelegation struct {
	DelegationID      string                  `json:"delegation_id"`
	ParentChatID      string                  `json:"parent_chat_id,omitempty"`
	Origin            FaceDelegationOrigin    `json:"origin,omitempty"`
	TriggerID         string                  `json:"trigger_id,omitempty"`
	SourceReportID    string                  `json:"source_report_id,omitempty"`
	HandID            string                  `json:"hand_id"`
	Version           int64                   `json:"version"`
	Status            FaceDelegationStatus    `json:"status"`
	Reason            string                  `json:"reason,omitempty"`
	CreatedAt         time.Time               `json:"created_at"`
	StartedAt         *time.Time              `json:"started_at,omitempty"`
	CancelRequestedAt *time.Time              `json:"cancel_requested_at,omitempty"`
	FinishedAt        *time.Time              `json:"finished_at,omitempty"`
	ReportID          string                  `json:"report_id,omitempty"`
	ApprovalID        string                  `json:"approval_id,omitempty"`
	ApprovalGranted   bool                    `json:"approval_granted,omitempty"`
	Conclusion        string                  `json:"conclusion,omitempty"`
	Evidence          []FaceReportEvidenceRef `json:"evidence,omitempty"`
	NeedsAction       bool                    `json:"needs_action"`
}

// FaceDelegationOrigin 标识无父 Chat 的委派来源。
type FaceDelegationOrigin string

// FaceDelegationOriginRuleTrigger 标识由持久规则命中触发的委派。
const FaceDelegationOriginRuleTrigger FaceDelegationOrigin = "rule_trigger"

// DelegationApprovalBinding 标识审批关联的委派、设备、冻结步骤和当前策略版本。
type DelegationApprovalBinding struct {
	DelegationID  string `json:"delegation_id"`
	HandID        string `json:"hand_id"`
	Step          int    `json:"step"`
	PolicyVersion string `json:"policy_version"`
}

func validateDelegationApprovalBinding(v DelegationApprovalBinding) error {
	if !validFaceReportID(v.DelegationID, MaxFaceReportIDBytes) || !validFaceReportID(v.HandID, MaxFaceReportIDBytes) ||
		!validFaceReportID(v.PolicyVersion, 64) || v.Step < 1 {
		return fmt.Errorf("invalid delegation approval binding")
	}
	return nil
}

// FaceDelegationChangedEventData 只携带已提交委派的稳定 ID 和状态版本。
type FaceDelegationChangedEventData struct {
	DelegationID string `json:"delegation_id"`
	Version      int64  `json:"version"`
}

// ValidateFaceDelegationAuthorization 校验授权设备和来源任务的线协议结构。
func ValidateFaceDelegationAuthorization(grant FaceDelegationAuthorization) error {
	if !validFaceReportID(grant.HandID, MaxFaceReportIDBytes) || strings.TrimSpace(grant.HandID) != grant.HandID ||
		len(grant.TaskIDs) < 1 || len(grant.TaskIDs) > MaxFaceDelegationTaskIDs {
		return fmt.Errorf("invalid delegation hand or task count")
	}
	seen := make(map[string]struct{}, len(grant.TaskIDs))
	for _, taskID := range grant.TaskIDs {
		if !validFaceReportID(taskID, MaxFaceReportIDBytes) || strings.TrimSpace(taskID) != taskID {
			return fmt.Errorf("invalid delegation task ID")
		}
		if _, duplicate := seen[taskID]; duplicate {
			return fmt.Errorf("duplicate delegation task ID")
		}
		seen[taskID] = struct{}{}
	}
	return nil
}

func validateFaceDelegationCommand(requestID, conversationID, delegationID string) error {
	if !validFaceReportID(requestID, MaxFaceReportEvidenceIDBytes) || !validFaceReportID(conversationID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(delegationID, MaxFaceReportIDBytes) {
		return fmt.Errorf("invalid delegation request, conversation or delegation ID")
	}
	return nil
}

func validateFaceDelegationList(v FaceDelegationList) error {
	if !validFaceReportID(v.RequestID, MaxFaceReportEvidenceIDBytes) || !validFaceReportID(v.ConversationID, MaxFaceReportEvidenceIDBytes) ||
		v.ParentChatID != "" && !validFaceReportID(v.ParentChatID, MaxFaceReportIDBytes) ||
		v.Cursor != "" && !validFaceReportID(v.Cursor, MaxFaceReportEvidenceIDBytes) ||
		v.Limit < 0 || v.Limit > MaxFaceDelegationListLimit {
		return fmt.Errorf("invalid delegation list request")
	}
	return nil
}

func validateFaceDelegationListResult(page FaceDelegationListResult) error {
	if page.Delegations == nil || len(page.Delegations) > MaxFaceDelegationListLimit {
		return fmt.Errorf("invalid delegations array")
	}
	if page.NextCursor != "" && (len(page.Delegations) == 0 || !validFaceReportID(page.NextCursor, MaxFaceReportEvidenceIDBytes)) {
		return fmt.Errorf("invalid delegation next cursor")
	}
	seen := make(map[string]struct{}, len(page.Delegations))
	for index, delegation := range page.Delegations {
		if err := validateFaceDelegation(delegation); err != nil {
			return fmt.Errorf("delegations[%d]: %w", index, err)
		}
		if _, duplicate := seen[delegation.DelegationID]; duplicate {
			return fmt.Errorf("duplicate delegation ID")
		}
		seen[delegation.DelegationID] = struct{}{}
	}
	return nil
}

func validateFaceDelegation(v FaceDelegation) error {
	if !validFaceReportID(v.DelegationID, MaxFaceReportIDBytes) ||
		!validFaceReportID(v.HandID, MaxFaceReportIDBytes) || v.CreatedAt.IsZero() || v.Version < 1 {
		return fmt.Errorf("invalid delegation metadata")
	}
	switch v.Origin {
	case "":
		if !validFaceReportID(v.ParentChatID, MaxFaceReportIDBytes) || v.TriggerID != "" || v.SourceReportID != "" {
			return fmt.Errorf("invalid Face Chat delegation origin")
		}
	case FaceDelegationOriginRuleTrigger:
		if v.ParentChatID != "" || !validFaceReportID(v.TriggerID, MaxFaceReportIDBytes) ||
			!validFaceReportID(v.SourceReportID, MaxFaceReportIDBytes) || v.ApprovalID != "" ||
			v.ApprovalGranted || v.Status == FaceDelegationAwaitingApproval {
			return fmt.Errorf("invalid rule delegation origin")
		}
	default:
		return fmt.Errorf("unknown delegation origin")
	}
	for _, timestamp := range []*time.Time{v.StartedAt, v.CancelRequestedAt, v.FinishedAt} {
		if timestamp != nil && (timestamp.IsZero() || timestamp.Before(v.CreatedAt)) {
			return fmt.Errorf("invalid delegation timestamp")
		}
	}
	switch {
	case v.Status == FaceDelegationQueued:
		if v.StartedAt != nil || v.CancelRequestedAt != nil {
			return fmt.Errorf("queued delegation has execution metadata")
		}
	case v.Status == FaceDelegationRunning || v.Status == FaceDelegationAwaitingApproval:
		if v.StartedAt == nil {
			return fmt.Errorf("active delegation is missing start time")
		}
	case v.Status.Terminal():
		if v.FinishedAt == nil || !validFaceDelegationReason(v.Reason) || !validFaceReportID(v.ReportID, MaxFaceReportIDBytes) ||
			v.Status == FaceDelegationCancelled && v.CancelRequestedAt == nil {
			return fmt.Errorf("invalid delegation terminal metadata")
		}
	default:
		return fmt.Errorf("unknown delegation status")
	}
	if v.ApprovalID != "" && (v.Status != FaceDelegationAwaitingApproval || !validFaceReportID(v.ApprovalID, MaxFaceReportIDBytes)) {
		return fmt.Errorf("invalid active delegation approval ID")
	}
	if v.ApprovalGranted && (v.Status != FaceDelegationAwaitingApproval || v.ApprovalID != "" || v.CancelRequestedAt != nil) {
		return fmt.Errorf("invalid delegation approval grant state")
	}
	if !v.Status.Terminal() && (v.FinishedAt != nil || v.Reason != "" || v.Conclusion != "" || v.ReportID != "" || len(v.Evidence) > 0 || v.NeedsAction) {
		return fmt.Errorf("active delegation has terminal metadata")
	}
	if len(v.Conclusion) > MaxFaceDelegationConclusionBytes || !utf8.ValidString(v.Conclusion) {
		return fmt.Errorf("invalid delegation conclusion")
	}
	for _, char := range v.Conclusion {
		if unicode.IsControl(char) && char != '\n' && char != '\t' {
			return fmt.Errorf("invalid control character in delegation conclusion")
		}
	}
	if len(v.Evidence) > MaxFaceDelegationTaskIDs {
		return fmt.Errorf("too many delegation evidence references")
	}
	seen := make(map[FaceReportEvidenceRef]struct{}, len(v.Evidence))
	for _, ref := range v.Evidence {
		if !validFaceDelegationEvidence(ref) {
			return fmt.Errorf("invalid delegation evidence reference")
		}
		if _, duplicate := seen[ref]; duplicate {
			return fmt.Errorf("duplicate delegation evidence reference")
		}
		seen[ref] = struct{}{}
	}
	return nil
}

func validFaceDelegationReason(reason string) bool {
	if len(reason) == 0 || len(reason) > 64 {
		return false
	}
	for _, char := range reason {
		if char != '_' && (char < 'a' || char > 'z') {
			return false
		}
	}
	return true
}

func validFaceDelegationEvidence(ref FaceReportEvidenceRef) bool {
	return validFaceReportID(ref.ID, MaxFaceReportEvidenceIDBytes) &&
		(ref.Kind == FaceReportEvidenceTaskStatus || ref.Kind == FaceReportEvidenceTaskLog || ref.Kind == FaceReportEvidenceTaskResult ||
			ref.Kind == FaceReportEvidenceChat || ref.Kind == FaceReportEvidenceRun)
}
