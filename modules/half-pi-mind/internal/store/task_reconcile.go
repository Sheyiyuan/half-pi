package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

// NextTaskReconciliation 返回某台已认证 Hand 主体上最先到期的待确认任务。
func (s *Store) NextTaskReconciliation(ctx context.Context, handID, handPrincipalID string) (remoteexec.TaskReconcileCandidate, bool, error) {
	if handID == "" || handPrincipalID == "" {
		return remoteexec.TaskReconcileCandidate{}, false, nil
	}
	var candidate remoteexec.TaskReconcileCandidate
	var dueAt int64
	err := s.db.QueryRowContext(ctx, `SELECT task_id, session_id, reconcile_failures, reconcile_at FROM remote_tasks
		WHERE hand_id = ? AND hand_principal_id = ? AND terminal_source = '' AND finished_at = 0
		ORDER BY reconcile_at, task_id LIMIT 1`, handID, handPrincipalID).Scan(&candidate.TaskID, &candidate.SessionID, &candidate.Failures, &dueAt)
	if errors.Is(err, sql.ErrNoRows) {
		return remoteexec.TaskReconcileCandidate{}, false, nil
	}
	if err != nil {
		return remoteexec.TaskReconcileCandidate{}, false, fmt.Errorf("read next task reconciliation: %w", err)
	}
	if dueAt > 0 {
		candidate.DueAt = time.UnixMilli(dueAt)
	}
	return candidate, true, nil
}

// ScheduleTaskReconciliation 记录未确认任务的下一次查询时刻和连续错误次数。
func (s *Store) ScheduleTaskReconciliation(ctx context.Context, taskID, handID, handPrincipalID string, next time.Time, failures int) error {
	if handID == "" || handPrincipalID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE remote_tasks SET reconcile_at = ?, reconcile_failures = ?
		WHERE task_id = ? AND hand_id = ? AND hand_principal_id = ? AND terminal_source = '' AND finished_at = 0`, millis(next), failures, taskID, handID, handPrincipalID)
	if err != nil {
		return fmt.Errorf("schedule next task reconciliation: %w", err)
	}
	return nil
}

// WakeTaskReconciliations 提前唤醒已重连 Hand 主体的待确认任务。
func (s *Store) WakeTaskReconciliations(ctx context.Context, handID, handPrincipalID string, now time.Time) error {
	if handID == "" || handPrincipalID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE remote_tasks SET reconcile_at = ?, reconcile_failures = 0
		WHERE hand_id = ? AND hand_principal_id = ? AND terminal_source = '' AND finished_at = 0 AND reconcile_at > ?`, millis(now), handID, handPrincipalID, millis(now))
	if err != nil {
		return fmt.Errorf("wake reconnect task reconciliation: %w", err)
	}
	return nil
}
