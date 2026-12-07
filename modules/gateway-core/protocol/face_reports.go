package protocol

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// FaceFeatureReports 协商持久会话报告查询与变更提示。
	FaceFeatureReports FaceFeature = "reports.v1"
	// FaceFeatureRuleReports 协商规则命中报告及其变更提示。
	FaceFeatureRuleReports FaceFeature = "rule_reports.v1"
	// TypeFaceReportList 分页查询 Face 可读的会话报告。
	TypeFaceReportList = "face.report.list"
	// FaceOperationReportList 标识报告页的命令结果。
	FaceOperationReportList FaceOperation = "report.list"
	// FaceEventReportChanged 提示会话新增了一份持久报告。
	FaceEventReportChanged FaceEventType = "report.changed"
	// DefaultFaceReportListLimit 是报告页的默认条数。
	DefaultFaceReportListLimit = 32
	// MaxFaceReportListLimit 是报告页的最大条数。
	MaxFaceReportListLimit = 128
	// MaxFaceReportIDBytes 限制由宿主发出的报告和主体标识。
	MaxFaceReportIDBytes = 128
	// MaxFaceReportEvidenceIDBytes 限制报告的证据标识。
	MaxFaceReportEvidenceIDBytes = 512
)

// FaceReportSubjectKind 是报告关联的资源种类。
type FaceReportSubjectKind string

const (
	FaceReportSubjectTask        FaceReportSubjectKind = "task"
	FaceReportSubjectApproval    FaceReportSubjectKind = "approval"
	FaceReportSubjectDelegation  FaceReportSubjectKind = "delegation"
	FaceReportSubjectRuleTrigger FaceReportSubjectKind = "rule_trigger"
	FaceReportSubjectWork        FaceReportSubjectKind = "work"
)

// FaceReportKind 标识产生报告的业务事实。
type FaceReportKind string

const (
	FaceReportKindTaskTerminal           FaceReportKind = "task_terminal"
	FaceReportKindApprovalActionRequired FaceReportKind = "approval_action_required"
	FaceReportKindDelegationTerminal     FaceReportKind = "delegation_terminal"
	FaceReportKindRuleMatch              FaceReportKind = "rule_match"
	FaceReportKindWorkTerminal           FaceReportKind = "work_terminal"
)

// FaceReportOutcome 是报告的稳定结论码。
type FaceReportOutcome string

const (
	FaceReportOutcomeSucceeded        FaceReportOutcome = "succeeded"
	FaceReportOutcomeFailed           FaceReportOutcome = "failed"
	FaceReportOutcomeCancelled        FaceReportOutcome = "cancelled"
	FaceReportOutcomeTimedOut         FaceReportOutcome = "timed_out"
	FaceReportOutcomeLost             FaceReportOutcome = "lost"
	FaceReportOutcomeStartNotAdmitted FaceReportOutcome = "start_not_admitted"
	FaceReportOutcomeExpired          FaceReportOutcome = "expired"
	FaceReportOutcomeInterrupted      FaceReportOutcome = "interrupted"
)

// FaceReportEvidenceKind 标识可在既有入口查询的证据。
type FaceReportEvidenceKind string

const (
	FaceReportEvidenceTaskResult FaceReportEvidenceKind = "task_result"
	FaceReportEvidenceTaskLog    FaceReportEvidenceKind = "task_log"
	FaceReportEvidenceTaskStatus FaceReportEvidenceKind = "task_status"
	FaceReportEvidenceChat       FaceReportEvidenceKind = "chat"
	FaceReportEvidenceRun        FaceReportEvidenceKind = "run"
)

// FaceReportEvidenceRef 只携带证据类型和稳定标识。
type FaceReportEvidenceRef struct {
	Kind FaceReportEvidenceKind `json:"kind"`
	ID   string                 `json:"id"`
}

// FaceReport 是会话报告的脱敏线协议投影。
type FaceReport struct {
	ReportID    string                  `json:"report_id"`
	SubjectID   string                  `json:"subject_id"`
	SubjectKind FaceReportSubjectKind   `json:"subject_kind"`
	ReportKind  FaceReportKind          `json:"report_kind"`
	Outcome     FaceReportOutcome       `json:"outcome"`
	NeedsAction bool                    `json:"needs_action"`
	Evidence    []FaceReportEvidenceRef `json:"evidence"`
	CreatedAt   time.Time               `json:"created_at"`
	FinishedAt  time.Time               `json:"finished_at"`
}

// FaceReportList 按可见报告标识向较旧或较新方向翻页。
type FaceReportList struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	Before         string `json:"before,omitempty"`
	After          string `json:"after,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// FaceReportListResult 按持久化顺序返回报告。HasMore 指向本次查询方向。
type FaceReportListResult struct {
	Reports     []FaceReport `json:"reports"`
	OlderCursor string       `json:"older_cursor,omitempty"`
	NewerCursor string       `json:"newer_cursor,omitempty"`
	HasMore     bool         `json:"has_more"`
}

// FaceReportChangedEventData 只提示当前会话需要补查的报告。
type FaceReportChangedEventData struct {
	ReportID    string                `json:"report_id"`
	SubjectKind FaceReportSubjectKind `json:"subject_kind"`
}

func validateFaceReportList(query FaceReportList) error {
	if !validFaceReportID(query.RequestID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(query.ConversationID, MaxFaceReportEvidenceIDBytes) {
		return fmt.Errorf("invalid report request or conversation ID")
	}
	if query.Before != "" && query.After != "" {
		return fmt.Errorf("before and after are mutually exclusive")
	}
	if query.Before != "" && !validFaceReportID(query.Before, MaxFaceReportIDBytes) ||
		query.After != "" && !validFaceReportID(query.After, MaxFaceReportIDBytes) {
		return fmt.Errorf("invalid report cursor")
	}
	if query.Limit < 0 || query.Limit > MaxFaceReportListLimit {
		return fmt.Errorf("invalid report page limit")
	}
	return nil
}

func validateFaceReportListResult(page FaceReportListResult) error {
	if page.Reports == nil || len(page.Reports) > MaxFaceReportListLimit {
		return fmt.Errorf("invalid reports array")
	}
	if len(page.Reports) == 0 {
		if page.OlderCursor != "" || page.NewerCursor != "" || page.HasMore {
			return fmt.Errorf("empty report page cannot include cursors or remaining results")
		}
		return nil
	}
	if page.OlderCursor != "" && (!page.HasMore || page.OlderCursor != page.Reports[0].ReportID) ||
		page.NewerCursor != page.Reports[len(page.Reports)-1].ReportID {
		return fmt.Errorf("report cursor does not match a returned report")
	}
	seen := make(map[string]struct{}, len(page.Reports))
	for index, report := range page.Reports {
		if err := validateFaceReport(report); err != nil {
			return fmt.Errorf("reports[%d]: %w", index, err)
		}
		if _, duplicate := seen[report.ReportID]; duplicate {
			return fmt.Errorf("duplicate report ID")
		}
		seen[report.ReportID] = struct{}{}
	}
	return nil
}

func validateFaceReport(report FaceReport) error {
	if !validFaceReportID(report.ReportID, MaxFaceReportIDBytes) || !validFaceReportID(report.SubjectID, MaxFaceReportIDBytes) ||
		report.CreatedAt.IsZero() || report.FinishedAt.IsZero() || report.Evidence == nil || len(report.Evidence) > 4 {
		return fmt.Errorf("invalid report metadata")
	}
	switch report.SubjectKind {
	case FaceReportSubjectTask:
		if report.ReportKind != FaceReportKindTaskTerminal || !validTaskReportOutcome(report.Outcome) {
			return fmt.Errorf("invalid task report kind or outcome")
		}
	case FaceReportSubjectApproval:
		if report.ReportKind != FaceReportKindApprovalActionRequired || !report.NeedsAction ||
			report.Outcome != FaceReportOutcomeExpired && report.Outcome != FaceReportOutcomeInterrupted {
			return fmt.Errorf("invalid approval report kind or outcome")
		}
	case FaceReportSubjectDelegation:
		if report.ReportKind != FaceReportKindDelegationTerminal || !FaceDelegationStatus(report.Outcome).Terminal() {
			return fmt.Errorf("invalid delegation report kind or outcome")
		}
	case FaceReportSubjectRuleTrigger:
		if report.ReportKind != FaceReportKindRuleMatch || report.Outcome != FaceReportOutcomeFailed || len(report.Evidence) != 1 {
			return fmt.Errorf("invalid rule match report")
		}
	case FaceReportSubjectWork:
		if report.ReportKind != FaceReportKindWorkTerminal || len(report.Evidence) > 2 ||
			(report.Outcome != FaceReportOutcomeSucceeded && report.Outcome != FaceReportOutcomeFailed &&
				report.Outcome != FaceReportOutcomeInterrupted && report.Outcome != FaceReportOutcomeCancelled) {
			return fmt.Errorf("invalid work report")
		}
	default:
		return fmt.Errorf("invalid report subject kind")
	}
	for _, ref := range report.Evidence {
		if !validFaceReportID(ref.ID, MaxFaceReportEvidenceIDBytes) {
			return fmt.Errorf("invalid evidence ID")
		}
		switch report.SubjectKind {
		case FaceReportSubjectTask:
			if ref.ID != report.SubjectID || ref.Kind != FaceReportEvidenceTaskLog && ref.Kind != FaceReportEvidenceTaskResult {
				return fmt.Errorf("invalid evidence for task report")
			}
		case FaceReportSubjectApproval:
			if ref.Kind != FaceReportEvidenceChat && ref.Kind != FaceReportEvidenceRun {
				return fmt.Errorf("invalid evidence for approval report")
			}
		case FaceReportSubjectDelegation:
			if !validFaceDelegationEvidence(ref) {
				return fmt.Errorf("invalid evidence for delegation report")
			}
		case FaceReportSubjectRuleTrigger, FaceReportSubjectWork:
			if ref.Kind != FaceReportEvidenceTaskStatus {
				return fmt.Errorf("the report requires task status references")
			}
		}
	}
	return nil
}

func validTaskReportOutcome(outcome FaceReportOutcome) bool {
	switch outcome {
	case FaceReportOutcomeSucceeded, FaceReportOutcomeFailed, FaceReportOutcomeCancelled, FaceReportOutcomeTimedOut,
		FaceReportOutcomeLost, FaceReportOutcomeStartNotAdmitted:
		return true
	default:
		return false
	}
}

func validFaceReportID(id string, limit int) bool {
	return len(id) <= limit && strings.TrimSpace(id) != "" && utf8.ValidString(id) && strings.IndexFunc(id, unicode.IsControl) == -1
}

func validateFaceReportChanged(data FaceReportChangedEventData) error {
	if !validFaceReportID(data.ReportID, MaxFaceReportIDBytes) ||
		data.SubjectKind != FaceReportSubjectTask && data.SubjectKind != FaceReportSubjectApproval &&
			data.SubjectKind != FaceReportSubjectDelegation && data.SubjectKind != FaceReportSubjectRuleTrigger &&
			data.SubjectKind != FaceReportSubjectWork {
		return fmt.Errorf("invalid report change data")
	}
	return nil
}
