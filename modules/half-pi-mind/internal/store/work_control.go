package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

// ControlWork 按发起主体、请求摘要和版本提交工作控制，并返回当前持久状态。
func (s *Store) ControlWork(ctx context.Context, input work.ControlRequest) (work.Record, error) {
	for _, id := range []string{input.ConversationID, input.GroupID, input.PrincipalID, input.RequestID, input.WorkID} {
		if !validReportEvidenceID(id) {
			return work.Record{}, work.ErrInvalid
		}
	}
	if input.ExpectedVersion < 1 || (input.Action != work.ControlTakeover && input.Action != work.ControlResume && input.Action != work.ControlCancel) {
		return work.Record{}, work.ErrInvalid
	}
	digest := input.CanonicalDigest()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return work.Record{}, fmt.Errorf("begin work control: %w", err)
	}
	defer tx.Rollback()
	if err := verifyWorkPrincipal(ctx, tx, input.PrincipalID, input.ConversationID, input.GroupID); err != nil {
		return work.Record{}, err
	}
	record, err := getWork(ctx, tx, input.ConversationID, input.WorkID)
	if err != nil {
		return work.Record{}, err
	}
	if record.PrincipalID != input.PrincipalID || record.GroupID != input.GroupID {
		return work.Record{}, work.ErrForbidden
	}
	var previousDigest string
	err = tx.QueryRowContext(ctx, `SELECT digest FROM work_control_receipts WHERE principal_id = ? AND request_id = ?`,
		input.PrincipalID, input.RequestID).Scan(&previousDigest)
	if err == nil {
		if previousDigest != digest {
			return work.Record{}, work.ErrConflict
		}
		return record, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return work.Record{}, fmt.Errorf("read work control receipt: %w", err)
	}
	if record.Status.Terminal() || record.Version != input.ExpectedVersion {
		return work.Record{}, work.ErrStateChanged
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if now.Before(record.UpdatedAt) {
		now = record.UpdatedAt
	}
	var stopped workStopResult
	var child delegation.Record
	switch input.Action {
	case work.ControlTakeover:
		if record.ControlState != "" {
			return work.Record{}, work.ErrStateChanged
		}
		stopped, err = requestWorkStopTx(ctx, tx, record, work.ControlStopping, now)
	case work.ControlCancel:
		stopped, err = requestWorkStopTx(ctx, tx, record, work.ControlCancelling, now)
	case work.ControlResume:
		child, err = resumeWorkTx(ctx, tx, record, now)
	}
	if err != nil {
		return work.Record{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO work_control_receipts
		(principal_id, request_id, work_id, action, expected_version, digest, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		input.PrincipalID, input.RequestID, input.WorkID, input.Action, input.ExpectedVersion, digest, millis(now)); err != nil {
		return work.Record{}, fmt.Errorf("write work control receipt: %w", err)
	}
	meta := lifecycle.NewMeta(lifecycle.SourceFace).WithConversation(input.ConversationID).WithGroup(input.GroupID).
		WithPrincipal(input.PrincipalID).WithRequest(input.RequestID).WithNode("mind").EventMeta(0)
	meta.OccurredAt = now
	if err := insertSecurityDecision(ctx, tx, lifecycle.AuditMutation{
		Meta: meta, ActionKind: "work_control", ResourceName: input.WorkID,
		InputDigest: digest, Decision: "allow", ReasonCode: string(input.Action),
	}); err != nil {
		return work.Record{}, fmt.Errorf("audit work control: %w", err)
	}
	record, err = getWork(ctx, tx, input.ConversationID, input.WorkID)
	if err != nil {
		return work.Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return work.Record{}, fmt.Errorf("commit work control: %w", err)
	}
	if child.ID != "" {
		s.publishDelegation(child)
	}
	s.publishWorkStop(stopped)
	return record, nil
}

// CancelWorkAsAdmin 由本机管理入口永久取消指定工作，审计与控制变更一同提交。
func (s *Store) CancelWorkAsAdmin(ctx context.Context, workID string, audit ManagementAudit) (work.Record, error) {
	if !validReportEvidenceID(workID) {
		return work.Record{}, work.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return work.Record{}, fmt.Errorf("begin admin work cancellation: %w", err)
	}
	defer tx.Rollback()
	var conversationID string
	if err := tx.QueryRowContext(ctx, `SELECT conversation_id FROM works WHERE work_id = ?`, workID).Scan(&conversationID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return work.Record{}, work.ErrNotFound
		}
		return work.Record{}, fmt.Errorf("find work for admin cancellation: %w", err)
	}
	record, err := getWork(ctx, tx, conversationID, workID)
	if err != nil {
		return work.Record{}, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	var stopped workStopResult
	if !record.Status.Terminal() {
		stopped, err = requestWorkStopTx(ctx, tx, record, work.ControlCancelling, now)
		if err != nil {
			return work.Record{}, err
		}
		record, err = getWork(ctx, tx, conversationID, workID)
		if err != nil {
			return work.Record{}, err
		}
	}
	audit.Operation, audit.TargetType, audit.TargetID, audit.Status = "work.cancel", "work", workID, "succeeded"
	if audit.CreatedAt.IsZero() {
		audit.CreatedAt = now
	}
	if err := insertManagementAudit(tx, audit); err != nil {
		return work.Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return work.Record{}, fmt.Errorf("commit admin work cancellation: %w", err)
	}
	s.publishWorkStop(stopped)
	return record, nil
}

type workStopResult struct {
	previousChild, child    delegation.Record
	workReport, childReport reports.Report
	childReportCreated      bool
}

func (s *Store) publishWorkStop(result workStopResult) {
	if result.child.ID != "" {
		s.publishDelegationCancel(result.previousChild, result.child, result.childReport, result.childReportCreated)
	}
	if result.workReport.ReportID != "" {
		s.publishConversationReport(result.workReport)
	}
}

func requestWorkStopTx(ctx context.Context, tx *sql.Tx, record work.Record, state work.ControlState, now time.Time) (workStopResult, error) {
	if now.Before(record.UpdatedAt) {
		now = record.UpdatedAt
	}
	if record.ControlState != state {
		if err := setWorkControl(ctx, tx, record, state, now); err != nil {
			return workStopResult{}, err
		}
		record.Version++
		record.ControlState = state
	}
	var result workStopResult
	for _, step := range record.Steps {
		if step.Status != work.StepRunning {
			continue
		}
		child, err := readWorkAttemptDelegation(ctx, tx, record, step)
		if err != nil {
			return workStopResult{}, err
		}
		result.previousChild = child
		result.child, result.childReport, result.childReportCreated, err = requestDelegationCancelTx(ctx, tx, child, now)
		if err != nil {
			return workStopResult{}, err
		}
		break
	}
	var err error
	result.workReport, err = settleWorkStop(ctx, tx, record, now)
	return result, err
}

func setWorkControl(ctx context.Context, tx *sql.Tx, record work.Record, state work.ControlState, now time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE works SET version = version + 1, updated_at = MAX(updated_at, ?)
		WHERE work_id = ? AND version = ? AND status IN ('queued', 'running')`, millis(now), record.ID, record.Version)
	if err := requireWorkUpdate(result, err, "change work control"); err != nil {
		return err
	}
	if state == "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM work_controls WHERE work_id = ?`, record.ID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO work_controls (work_id, control_state) VALUES (?, ?)
			ON CONFLICT(work_id) DO UPDATE SET control_state = excluded.control_state`, record.ID, state)
	}
	if err != nil {
		return fmt.Errorf("write work control state: %w", err)
	}
	return nil
}

func settleWorkStop(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) (reports.Report, error) {
	record, child, err := settleWorkAttempt(ctx, tx, record, now)
	if err != nil || child.ID != "" && !child.Status.Terminal() {
		return reports.Report{}, err
	}
	for _, step := range record.Steps {
		switch step.Status {
		case work.StepSucceeded:
			continue
		case work.StepFailed:
			return finishWorkReport(ctx, tx, record, work.StatusFailed, now)
		case work.StepInterrupted:
			// 暂停时已持久化停止结果，取消前仍需确认结果来自对应的子委派。
			child, err := readWorkAttemptDelegation(ctx, tx, record, step)
			if err != nil {
				return reports.Report{}, err
			}
			if child.Status != delegation.StatusCancelled || child.Reason != delegation.ReasonCancelled || child.CancelRequestedAt.IsZero() {
				return finishWorkReport(ctx, tx, record, work.StatusInterrupted, now)
			}
			fallthrough
		case work.StepPending:
			if record.ControlState == work.ControlStopping {
				return reports.Report{}, setWorkControl(ctx, tx, record, work.ControlPaused, now)
			}
			return finishWorkReport(ctx, tx, record, work.StatusCancelled, now)
		default:
			return reports.Report{}, work.ErrStateChanged
		}
	}
	// 两步都已提交成功时，保留完成结果。
	return finishWorkReport(ctx, tx, record, work.StatusSucceeded, now)
}

func resumeWorkTx(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) (delegation.Record, error) {
	if record.ControlState != work.ControlPaused {
		return delegation.Record{}, work.ErrStateChanged
	}
	for _, step := range record.Steps {
		if err := verifyWorkStepSource(ctx, tx, record, step); err != nil {
			return delegation.Record{}, err
		}
	}
	for _, step := range record.Steps {
		if step.Status == work.StepSucceeded {
			continue
		}
		switch step.Status {
		case work.StepInterrupted:
			child, err := readWorkAttemptDelegation(ctx, tx, record, step)
			if err != nil {
				return delegation.Record{}, err
			}
			if child.Status != delegation.StatusCancelled || child.Reason != delegation.ReasonCancelled ||
				child.CancelRequestedAt.IsZero() {
				return delegation.Record{}, work.ErrStateChanged
			}
			update, err := tx.ExecContext(ctx, `UPDATE work_steps SET status = 'pending'
				WHERE work_id = ? AND ordinal = ? AND status = 'interrupted'`, record.ID, step.Ordinal)
			if err := requireWorkUpdate(update, err, "retry work step"); err != nil {
				return delegation.Record{}, err
			}
			step.Status = work.StepPending
		case work.StepPending:
		default:
			return delegation.Record{}, work.ErrStateChanged
		}
		if err := setWorkControl(ctx, tx, record, "", now); err != nil {
			return delegation.Record{}, err
		}
		record.Version++
		record.ControlState = ""
		child, err := enqueueWorkStep(ctx, tx, record, step, now)
		if errors.Is(err, delegation.ErrQueueFull) || errors.Is(err, delegation.ErrPrincipalQuota) {
			return delegation.Record{}, work.ErrCapacity
		}
		return child, err
	}
	return delegation.Record{}, work.ErrStateChanged
}
