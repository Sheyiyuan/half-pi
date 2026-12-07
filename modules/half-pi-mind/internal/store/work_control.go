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

// ControlWork 按发起主体、请求摘要和版本提交工作接管或继续，并返回当前持久状态。
func (s *Store) ControlWork(ctx context.Context, input work.ControlRequest) (work.Record, error) {
	for _, id := range []string{input.ConversationID, input.GroupID, input.PrincipalID, input.RequestID, input.WorkID} {
		if !validReportEvidenceID(id) {
			return work.Record{}, work.ErrInvalid
		}
	}
	if input.ExpectedVersion < 1 || (input.Action != work.ControlTakeover && input.Action != work.ControlResume) {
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
	var previousChild, child delegation.Record
	var workReport, childReport reports.Report
	var childReportCreated bool
	switch input.Action {
	case work.ControlTakeover:
		if record.ControlState != "" {
			return work.Record{}, work.ErrStateChanged
		}
		if err := setWorkControl(ctx, tx, record, work.ControlStopping, now); err != nil {
			return work.Record{}, err
		}
		record.Version++
		record.ControlState = work.ControlStopping
		for _, step := range record.Steps {
			if step.Status != work.StepRunning {
				continue
			}
			previousChild, err = readWorkAttemptDelegation(ctx, tx, record, step)
			if err != nil {
				return work.Record{}, err
			}
			child, childReport, childReportCreated, err = requestDelegationCancelTx(ctx, tx, previousChild, now)
			if err != nil {
				return work.Record{}, err
			}
			break
		}
		workReport, err = settleWorkTakeover(ctx, tx, record, now)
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
		if input.Action == work.ControlTakeover {
			s.publishDelegationCancel(previousChild, child, childReport, childReportCreated)
		} else {
			s.publishDelegation(child)
		}
	}
	if workReport.ReportID != "" {
		s.publishConversationReport(workReport)
	}
	return record, nil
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

func settleWorkTakeover(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) (reports.Report, error) {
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
			// 只有权威取消可作为重试依据。中断的子委派可能仍有未确认的远端读取。
			if child.Status != delegation.StatusCancelled || child.Reason != delegation.ReasonCancelled ||
				child.CancelRequestedAt.IsZero() {
				return finishWorkReport(ctx, tx, record, work.StatusInterrupted, now)
			}
			fallthrough
		case work.StepPending:
			return reports.Report{}, setWorkControl(ctx, tx, record, work.ControlPaused, now)
		default:
			return reports.Report{}, work.ErrStateChanged
		}
	}
	// 两步已完成时保留权威成功，即使接管请求先于工作汇总。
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
