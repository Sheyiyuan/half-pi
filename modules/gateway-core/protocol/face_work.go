package protocol

import (
	"fmt"
	"unicode/utf8"
)

const (
	// FaceFeatureWork 协商双 Hand 工作单及其会话报告。
	FaceFeatureWork FaceFeature = "work.v1"
	// TypeFaceWorkCreate 接纳一个固定的双 Hand 只读诊断流程。
	TypeFaceWorkCreate = "face.work.create"
	// TypeFaceWorkGet 查询工作单的持久状态和证据。
	TypeFaceWorkGet = "face.work.get"
	// FaceOperationWorkCreate 标识工作单接纳结果。
	FaceOperationWorkCreate FaceOperation = "work.create"
	// FaceOperationWorkGet 标识工作单查询结果。
	FaceOperationWorkGet FaceOperation = "work.get"
	// FaceWorkStatusCancelled 表示工作单已提交取消终态。
	FaceWorkStatusCancelled = "cancelled"
	// FaceWorkControlCancelling 表示已持久记录取消意图，正在等待权威结果。
	FaceWorkControlCancelling = "cancelling"
)

// FaceWorkCreate 由用户显式选定失败任务和另一台 Hand 上的成功对照任务。
type FaceWorkCreate struct {
	FaceCommandMeta
	FailedTaskID   string `json:"failed_task_id"`
	BaselineTaskID string `json:"baseline_task_id"`
}

// FaceWorkGet 读取当前会话内的工作单。
type FaceWorkGet struct {
	FaceCommandMeta
	WorkID string `json:"work_id"`
}

// FaceWork 是工作单的持久状态投影。
type FaceWork struct {
	WorkID         string         `json:"work_id"`
	Version        int64          `json:"version"`
	Status         string         `json:"status"`
	ReportID       string         `json:"report_id,omitempty"`
	ControlState   string         `json:"control_state,omitempty"`
	ControlAllowed bool           `json:"control_allowed,omitempty"`
	CancelAllowed  bool           `json:"cancel_allowed,omitempty"`
	Steps          []FaceWorkStep `json:"steps"`
}

// UsesCancellation 返回投影是否包含需要协商的工作取消字段或状态。
func (v FaceWork) UsesCancellation() bool {
	return v.CancelAllowed || v.Status == FaceWorkStatusCancelled || v.ControlState == FaceWorkControlCancelling
}

// FaceWorkStep 投影单设备步骤及当前权限可见的证据。
type FaceWorkStep struct {
	Ordinal    int                     `json:"ordinal"`
	HandID     string                  `json:"hand_id"`
	TaskID     string                  `json:"task_id"`
	Status     string                  `json:"status"`
	AttemptID  string                  `json:"attempt_id,omitempty"`
	Conclusion string                  `json:"conclusion,omitempty"`
	Evidence   []FaceReportEvidenceRef `json:"evidence,omitempty"`
}

func validateFaceWorkCreate(v FaceWorkCreate) error {
	if !validFaceWorkMeta(v.FaceCommandMeta) || !validFaceReportID(v.FailedTaskID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(v.BaselineTaskID, MaxFaceReportEvidenceIDBytes) || v.FailedTaskID == v.BaselineTaskID {
		return fmt.Errorf("invalid work creation request")
	}
	return nil
}

func validateFaceWorkGet(v FaceWorkGet) error {
	if !validFaceWorkMeta(v.FaceCommandMeta) || !validFaceReportID(v.WorkID, MaxFaceReportIDBytes) {
		return fmt.Errorf("invalid work query")
	}
	return nil
}

func validFaceWorkMeta(meta FaceCommandMeta) bool {
	return validFaceReportID(meta.RequestID, MaxFaceReportEvidenceIDBytes) && validFaceReportID(meta.ConversationID, MaxFaceReportEvidenceIDBytes)
}

func validateFaceWork(v FaceWork) error {
	if !validFaceReportID(v.WorkID, MaxFaceReportIDBytes) || v.Version < 1 || len(v.Steps) != 2 ||
		v.Steps[0].HandID == v.Steps[1].HandID || v.Steps[0].TaskID == v.Steps[1].TaskID {
		return fmt.Errorf("invalid two-Hand work projection")
	}
	switch v.Status {
	case "queued", "running":
		if v.ReportID != "" {
			return fmt.Errorf("active work must not have a terminal report")
		}
		if v.ControlState != "" && v.ControlState != "stopping" && v.ControlState != "paused" && v.ControlState != FaceWorkControlCancelling {
			return fmt.Errorf("invalid work control state")
		}
		if v.ControlState == FaceWorkControlCancelling && (v.ControlAllowed || v.CancelAllowed) {
			return fmt.Errorf("cancelling work cannot be controlled")
		}
	case "succeeded", "failed", "interrupted", FaceWorkStatusCancelled:
		if !validFaceReportID(v.ReportID, MaxFaceReportIDBytes) {
			return fmt.Errorf("terminal work report is required")
		}
		if v.ControlState != "" || v.ControlAllowed || v.CancelAllowed {
			return fmt.Errorf("terminal work cannot be controlled")
		}
	default:
		return fmt.Errorf("invalid work status")
	}
	for i, step := range v.Steps {
		if step.Ordinal != i+1 || !validFaceReportID(step.HandID, MaxFaceReportIDBytes) ||
			!validFaceReportID(step.TaskID, MaxFaceReportEvidenceIDBytes) ||
			(step.AttemptID != "" && !validFaceReportID(step.AttemptID, MaxFaceReportIDBytes)) ||
			len(step.Evidence) > 8 || len(step.Conclusion) > 1024 || !utf8.ValidString(step.Conclusion) {
			return fmt.Errorf("invalid work step")
		}
		switch step.Status {
		case "pending", "queued", "running", "succeeded", "failed", "interrupted", "skipped":
		default:
			return fmt.Errorf("invalid work step status")
		}
		for _, ref := range step.Evidence {
			if ref.ID != step.TaskID {
				return fmt.Errorf("work evidence must reference the step task")
			}
			switch ref.Kind {
			case FaceReportEvidenceTaskStatus, FaceReportEvidenceTaskLog, FaceReportEvidenceTaskResult:
			default:
				return fmt.Errorf("invalid work evidence kind")
			}
		}
	}
	return nil
}
