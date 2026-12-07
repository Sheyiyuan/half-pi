package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

// RecoverDelegationApprovals 收束重启前未重新占槽的委派，历史批准不得复用。
func (s *Store) RecoverDelegationApprovals(ctx context.Context, now time.Time) error {
	if now.IsZero() {
		return delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delegation approval recovery: %w", err)
	}
	defer tx.Rollback()
	records, err := awaitingDelegations(ctx, tx)
	if err != nil {
		return err
	}
	transitions := make([]delegationApprovalTransition, 0, len(records))
	recoveredReports := make([]reports.Report, 0, len(records))
	for _, record := range records {
		if _, err := tx.ExecContext(ctx, `UPDATE approval_audits SET status = ?, resolution_reason = ?, resolved_at = ?
			WHERE approval_id = ? AND status = ?`, approval.StatusCancelled, approval.CancellationProcessInterrupted,
			now.UnixMilli(), record.ApprovalID, approval.StatusPending); err != nil {
			return fmt.Errorf("recover pending delegation approval: %w", err)
		}
		outcome := delegation.Outcome{Status: delegation.StatusInterrupted, Reason: delegation.ReasonInterrupted}
		if !record.CancelRequestedAt.IsZero() {
			outcome = delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}
		}
		transition, err := finishAwaitingDelegation(ctx, tx, record, outcome, now)
		if err != nil {
			return err
		}
		transitions = append(transitions, transition)
		if outcome.Status == delegation.StatusInterrupted {
			report, created, err := insertApprovalReport(ctx, tx, delegationApprovalSource(record), reports.OutcomeInterrupted, now)
			if err != nil {
				return err
			}
			if created {
				recoveredReports = append(recoveredReports, report)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delegation approval recovery: %w", err)
	}
	for _, transition := range transitions {
		s.publishDelegationApproval(transition)
	}
	for _, report := range recoveredReports {
		s.publishConversationReport(report)
	}
	return nil
}

func awaitingDelegations(ctx context.Context, tx *sql.Tx) ([]delegation.Record, error) {
	rows, err := tx.QueryContext(ctx, selectDelegation+` WHERE status = ? ORDER BY sequence`, delegation.StatusAwaitingApproval)
	if err != nil {
		return nil, fmt.Errorf("list waiting delegations for recovery: %w", err)
	}
	defer rows.Close()
	var records []delegation.Record
	for rows.Next() {
		record, err := scanDelegation(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}
