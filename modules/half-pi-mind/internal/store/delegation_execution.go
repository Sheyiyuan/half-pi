package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

const (
	maxQueuedDelegations    = 32
	maxRunningDelegations   = 4
	maxWaitingDelegations   = 16
	maxPrincipalDelegations = 2
)

func (s *Store) migrateDelegationExecution() error {
	for _, column := range []struct{ name, definition string }{
		{"version", "INTEGER NOT NULL DEFAULT 1"},
		{"started_at", "INTEGER NOT NULL DEFAULT 0"},
		{"cancel_requested_at", "INTEGER NOT NULL DEFAULT 0"},
		{"finished_at", "INTEGER NOT NULL DEFAULT 0"},
		{"finish_reason", "TEXT NOT NULL DEFAULT ''"},
		{"report_id", "TEXT NOT NULL DEFAULT ''"},
		{"worker_result", "TEXT NOT NULL DEFAULT ''"},
		{"approval_id", "TEXT NOT NULL DEFAULT ''"},
		{"work_origin", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.addColumnIfNotExists("delegations", column.name, column.definition); err != nil {
			return fmt.Errorf("migrate delegation %s: %w", column.name, err)
		}
	}
	for _, statement := range []string{
		`CREATE INDEX IF NOT EXISTS idx_delegations_status_sequence ON delegations(status, sequence)`,
		`CREATE INDEX IF NOT EXISTS idx_delegations_queued_hand ON delegations(hand_id, sequence) WHERE status = 'queued'`,
		`DROP INDEX IF EXISTS idx_delegations_unfinished_principal`,
		`CREATE INDEX IF NOT EXISTS idx_delegations_active_principal ON delegations(principal_id)
			WHERE status IN ('queued', 'running', 'awaiting_approval')`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_delegations_running_hand ON delegations(hand_id)
			WHERE status = 'running'`,
		`CREATE INDEX IF NOT EXISTS idx_security_decisions_approval ON security_decisions(approval_id)
			WHERE approval_id <> ''`,
		delegationStepsSchema,
		delegationApprovalsSchema,
	} {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("migrate delegation execution: %w", err)
		}
	}
	return nil
}

func delegationTime(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

func checkDelegationCapacity(ctx context.Context, tx *sql.Tx, principalID string) error {
	var queued, principalActive int
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM delegations WHERE status = 'queued'),
		(SELECT COUNT(*) FROM delegations WHERE principal_id = ? AND status IN ('queued', 'running', 'awaiting_approval'))`,
		principalID).Scan(&queued, &principalActive); err != nil {
		return fmt.Errorf("read delegation capacity: %w", err)
	}
	if principalActive >= maxPrincipalDelegations {
		return delegation.ErrPrincipalQuota
	}
	if queued >= maxQueuedDelegations {
		return delegation.ErrQueueFull
	}
	return nil
}

// GetDelegation 读取委派的持久调度状态，外部入口负责检查会话权限。
func (s *Store) GetDelegation(ctx context.Context, id string) (delegation.Record, error) {
	return scanDelegation(s.db.QueryRowContext(ctx, selectDelegation+` WHERE delegation_id = ?`, id))
}

// ListQueuedDelegations 按接纳顺序返回有界的排队候选。
func (s *Store) ListQueuedDelegations(ctx context.Context) ([]delegation.Record, error) {
	return s.listDelegationsByStatus(ctx, delegation.StatusQueued, maxQueuedDelegations)
}

// ListRunningDelegations 返回需要由当前调度器管理或恢复的委派。
func (s *Store) ListRunningDelegations(ctx context.Context) ([]delegation.Record, error) {
	return s.listDelegationsByStatus(ctx, delegation.StatusRunning, maxRunningDelegations)
}

func (s *Store) listDelegationsByStatus(ctx context.Context, status delegation.Status, limit int) ([]delegation.Record, error) {
	rows, err := s.db.QueryContext(ctx, selectDelegation+` WHERE status = ? ORDER BY sequence LIMIT ?`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("list delegations: %w", err)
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

// ClaimDelegation 在事务内复核授权和设备槽位，再按状态版本领取任务。
func (s *Store) ClaimDelegation(ctx context.Context, id string, version int64, now time.Time) (delegation.Record, error) {
	if now.IsZero() {
		return delegation.Record{}, delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin delegation claim: %w", err)
	}
	defer tx.Rollback()
	record, err := readDelegationTx(ctx, tx, id)
	if err != nil {
		return delegation.Record{}, err
	}
	if record.Status != delegation.StatusQueued || record.Version != version || !record.CancelRequestedAt.IsZero() ||
		!now.Before(record.CreatedAt.Add(delegation.QueueTTL)) {
		return delegation.Record{}, delegation.ErrStateChanged
	}
	if err := verifyDelegationClaim(ctx, tx, record); err != nil {
		return delegation.Record{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE delegations SET status = 'running', version = version + 1, started_at = ?
		WHERE delegation_id = ? AND status = 'queued' AND version = ? AND cancel_requested_at = 0
		AND NOT EXISTS (SELECT 1 FROM delegations active WHERE active.status = 'running' AND active.hand_id = ?)
		AND NOT EXISTS (SELECT 1 FROM delegations ahead WHERE ahead.status = 'queued' AND ahead.hand_id = ? AND ahead.sequence < ?)
		AND (SELECT COUNT(*) FROM delegations active WHERE active.status = 'running') < ?`,
		now.UnixMilli(), id, version, record.Grant.HandID, record.Grant.HandID, record.Sequence, maxRunningDelegations)
	if err := delegationUpdated(result, err); err != nil {
		return delegation.Record{}, fmt.Errorf("claim delegation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit delegation claim: %w", err)
	}
	record.Status, record.StartedAt = delegation.StatusRunning, delegationTime(now.UnixMilli())
	record.Version++
	s.publishDelegation(record)
	return record, nil
}

func verifyDelegationClaim(ctx context.Context, tx *sql.Tx, record delegation.Record) error {
	if record.WorkOrigin != nil {
		return verifyWorkDelegation(ctx, tx, record, false)
	}
	if record.RuleOrigin != nil {
		return verifyRuleDelegation(ctx, tx, record, time.Now())
	}
	if err := verifyDelegationPrincipal(ctx, tx, record.Parent.PrincipalID); err != nil {
		return err
	}
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id = ? AND group_id = ?)`,
		record.Parent.ConversationID, record.Parent.GroupID).Scan(&owned); err != nil {
		return fmt.Errorf("verify delegation conversation: %w", err)
	}
	if !owned {
		return delegation.ErrForbidden
	}
	return verifyDelegationTasks(ctx, tx, record.Parent.ConversationID, record.Grant)
}

// RequestDelegationCancel 保存独立取消意图；排队取消同事务结束并写入报告。
func (s *Store) RequestDelegationCancel(ctx context.Context, conversationID, id string, now time.Time) (delegation.Record, error) {
	if conversationID == "" || now.IsZero() {
		return delegation.Record{}, delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin delegation cancellation: %w", err)
	}
	defer tx.Rollback()
	record, err := readDelegationTx(ctx, tx, id)
	if err != nil {
		return delegation.Record{}, err
	}
	if record.Parent.ConversationID != conversationID {
		return delegation.Record{}, delegation.ErrNotFound
	}
	cancelled, report, created, err := requestDelegationCancelTx(ctx, tx, record, now)
	if err != nil {
		return delegation.Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit delegation cancellation: %w", err)
	}
	s.publishDelegationCancel(record, cancelled, report, created)
	return cancelled, nil
}

// FinishDelegation 保存确定的终态和唯一会话报告，重复提交读取先前裁决。
func (s *Store) FinishDelegation(ctx context.Context, id string, expected delegation.Status, outcome delegation.Outcome, now time.Time) (delegation.Record, error) {
	if now.IsZero() || !validDelegationOutcome(outcome) ||
		(expected != delegation.StatusQueued && expected != delegation.StatusRunning && expected != delegation.StatusAwaitingApproval) ||
		(expected == delegation.StatusQueued && outcome.Status != delegation.StatusFailed) {
		return delegation.Record{}, delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin delegation completion: %w", err)
	}
	defer tx.Rollback()
	record, err := readDelegationTx(ctx, tx, id)
	if err != nil {
		return delegation.Record{}, err
	}
	if record.Status.Terminal() {
		return record, nil
	}
	if record.Status != expected || (outcome.Status == delegation.StatusCancelled && record.CancelRequestedAt.IsZero()) {
		return delegation.Record{}, delegation.ErrStateChanged
	}
	if expected == delegation.StatusAwaitingApproval {
		if outcome.Status == delegation.StatusSucceeded {
			return delegation.Record{}, delegation.ErrStateChanged
		}
		pending, err := delegationApprovalPending(ctx, tx, record.ApprovalID)
		if err != nil {
			return delegation.Record{}, err
		}
		if pending {
			// Broker 失效写入失败后，继续用持久过期时间和取消意图对账。
			return s.reconcilePendingDelegationApproval(ctx, tx, record, now)
		}
	}
	record, report, created, err := finishDelegationTx(ctx, tx, record, outcome, now)
	if err != nil {
		return delegation.Record{}, err
	}
	var approvalReport reports.Report
	var approvalReportCreated bool
	if record.ApprovalID != "" {
		var approvalOutcome reports.Outcome
		if record.Status == delegation.StatusInterrupted {
			approvalOutcome = reports.OutcomeInterrupted
		} else if record.Reason == delegation.ReasonApprovalExpired {
			approvalOutcome = reports.OutcomeExpired
		}
		if approvalOutcome != "" {
			completed, err := delegationApprovalReadSucceeded(ctx, tx, record)
			if err != nil {
				return delegation.Record{}, err
			}
			if !completed {
				approvalReport, approvalReportCreated, err = insertApprovalReport(ctx, tx, delegationApprovalSource(record), approvalOutcome, now)
				if err != nil {
					return delegation.Record{}, err
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit delegation completion: %w", err)
	}
	s.publishDelegation(record)
	if created {
		s.publishConversationReport(report)
	}
	if approvalReportCreated {
		s.publishConversationReport(approvalReport)
	}
	return record, nil
}

func validDelegationOutcome(outcome delegation.Outcome) bool {
	switch outcome.Status {
	case delegation.StatusSucceeded:
		return outcome.Reason == delegation.ReasonCompleted
	case delegation.StatusCancelled:
		return outcome.Reason == delegation.ReasonCancelled
	case delegation.StatusFailed:
		switch outcome.Reason {
		case delegation.ReasonWorkerFailed, delegation.ReasonExpired, delegation.ReasonPermissionRevoked,
			delegation.ReasonDeviceChanged, delegation.ReasonDeadlineExceeded, delegation.ReasonBudgetExceeded,
			delegation.ReasonEvidenceUnavailable, delegation.ReasonApprovalRequired, delegation.ReasonDeviceUnavailable,
			delegation.ReasonApprovalDenied, delegation.ReasonApprovalExpired:
			return true
		}
	case delegation.StatusInterrupted:
		switch outcome.Reason {
		case delegation.ReasonInterrupted, delegation.ReasonCancellationUnconfirmed, delegation.ReasonDeadlineExceeded:
			return true
		}
	}
	return false
}

func finishDelegationTx(ctx context.Context, tx *sql.Tx, record delegation.Record, outcome delegation.Outcome, now time.Time) (delegation.Record, reports.Report, bool, error) {
	encoded, outcome, err := prepareDelegationResult(ctx, tx, record, outcome)
	if err != nil {
		return delegation.Record{}, reports.Report{}, false, err
	}
	finishedAt := delegationTime(now.UnixMilli())
	evidence, err := delegationReportEvidence(ctx, tx, record)
	if err != nil {
		return delegation.Record{}, reports.Report{}, false, err
	}
	needsAction := outcome.Status == delegation.StatusFailed || outcome.Status == delegation.StatusInterrupted
	if outcome.Result != nil {
		evidence = delegationResultReferences(outcome.Result.Evidence)
		needsAction = needsAction || outcome.Result.NeedsUser
	}
	report, created, err := insertConversationReport(ctx, tx, reports.Report{
		ConversationID: record.Parent.ConversationID, SubjectKind: reports.SubjectDelegation,
		SubjectID: record.ID, ReportKind: reports.KindDelegationTerminal, Outcome: reports.Outcome(outcome.Status),
		NeedsAction: needsAction,
		Evidence:    evidence, CreatedAt: finishedAt, FinishedAt: finishedAt,
	})
	if err != nil {
		return delegation.Record{}, reports.Report{}, false, fmt.Errorf("write delegation report: %w", err)
	}
	if report.Outcome != reports.Outcome(outcome.Status) || !report.FinishedAt.Equal(finishedAt) {
		return delegation.Record{}, reports.Report{}, false, delegation.ErrConflict
	}
	result, err := tx.ExecContext(ctx, `UPDATE delegations SET status = ?, version = version + 1,
		cancel_requested_at = ?, finished_at = ?, finish_reason = ?, report_id = ?, worker_result = ?
		WHERE delegation_id = ? AND status = ? AND version = ?`, outcome.Status, millis(record.CancelRequestedAt),
		finishedAt.UnixMilli(), outcome.Reason, report.ReportID, encoded, record.ID, record.Status, record.Version)
	if err := delegationUpdated(result, err); err != nil {
		return delegation.Record{}, reports.Report{}, false, fmt.Errorf("finish delegation: %w", err)
	}
	record.Status, record.Reason, record.ReportID, record.FinishedAt = outcome.Status, outcome.Reason, report.ReportID, finishedAt
	record.Result = outcome.Result
	record.Version++
	return record, report, created, nil
}

func readDelegationTx(ctx context.Context, tx *sql.Tx, id string) (delegation.Record, error) {
	return scanDelegation(tx.QueryRowContext(ctx, selectDelegation+` WHERE delegation_id = ?`, id))
}

func delegationUpdated(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return delegation.ErrStateChanged
	}
	return nil
}
