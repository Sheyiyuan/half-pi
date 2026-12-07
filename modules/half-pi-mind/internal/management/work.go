package management

import (
	"context"
	"errors"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

// WorkCancelParams 指定本地管理操作要取消的工作。
type WorkCancelParams struct {
	WorkID string `json:"work_id"`
}

// WorkCancelResult 返回取消后的持久状态及可能已生成的报告 ID。
type WorkCancelResult struct {
	WorkID       string            `json:"work_id"`
	Status       work.Status       `json:"status"`
	ControlState work.ControlState `json:"control_state,omitempty"`
	ReportID     string            `json:"report_id,omitempty"`
}

// CancelWork 通过本地管理权限提交永久取消，即使原发起主体已撤权。
func (s *Service) CancelWork(meta RequestMeta, workID string) (WorkCancelResult, error) {
	audit := s.audit(meta, "work.cancel", "work", workID, "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	record, err := s.store.CancelWorkAsAdmin(ctx, workID, audit)
	if err == nil {
		return WorkCancelResult{
			WorkID: record.ID, Status: record.Status, ControlState: record.ControlState, ReportID: record.ReportID,
		}, nil
	}
	var failure *Error
	switch {
	case errors.Is(err, work.ErrInvalid):
		audit.TargetID = ""
		failure = errorf("invalid_argument", "invalid work ID")
	case errors.Is(err, work.ErrNotFound):
		failure = errorf("not_found", "work not found")
	case errors.Is(err, work.ErrConflict), errors.Is(err, work.ErrStateChanged):
		failure = errorf("conflict", "work state changed")
	default:
		failure = wrap("internal", "cancel work", err)
	}
	if auditErr := s.auditFailure(audit, failure.Code, failure); auditErr != nil {
		return WorkCancelResult{}, wrap("internal", "write work cancellation failure audit", auditErr)
	}
	return WorkCancelResult{}, failure
}
