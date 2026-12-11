package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

// CreateRemoteTask 创建不包含原始参数和 Hand 路径的后台任务元数据。
func (s *Store) CreateRemoteTask(task remoteexec.Task) error {
	return insertRemoteTask(s.db, task)
}

func insertRemoteTask(db interface {
	Exec(string, ...any) (sql.Result, error)
}, task remoteexec.Task) error {
	if task.DetailMode == "" {
		task.DetailMode = protocol.FaceDetailModeSummary
	}
	_, err := db.Exec(`INSERT INTO remote_tasks
		(task_id, session_id, hand_id, hand_principal_id, tool, args_digest, detail_mode, status, created_at, started_at, finished_at, updated_at, log_bytes, truncated, stale, error, workspace_digest, contract_digest)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, task.TaskID, task.SessionID, task.HandID, task.HandPrincipalID,
		task.Tool, task.ArgsDigest, task.DetailMode, task.Status, millis(task.CreatedAt), millis(task.StartedAt), millis(task.FinishedAt),
		millis(task.UpdatedAt), task.LogBytes, task.Truncated, task.Stale, task.Error, task.WorkspaceDigest, task.ContractDigest)
	if err != nil {
		return fmt.Errorf("insert remote task: %w", err)
	}
	return nil
}

// UpdateRemoteTask 更新 Hand 返回的任务快照。
func (s *Store) UpdateRemoteTask(task remoteexec.Task) error {
	result, err := s.db.Exec(`UPDATE remote_tasks SET status = ?, started_at = ?, finished_at = ?, updated_at = ?,
		log_bytes = ?, truncated = ?, stale = ?, error = ? WHERE task_id = ? AND session_id = ? AND hand_id = ? AND tool = ?
		AND updated_at <= ? AND (status NOT IN ('succeeded','failed','cancelled','timed_out','lost') OR status = ?)`,
		task.Status, millis(task.StartedAt), millis(task.FinishedAt), millis(task.UpdatedAt), task.LogBytes,
		task.Truncated, task.Stale, task.Error, task.TaskID, task.SessionID, task.HandID, task.Tool,
		millis(task.UpdatedAt), task.Status)
	if err != nil {
		return fmt.Errorf("update remote task: %w", err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("remote task %q update is stale, terminal, or identity mismatched", task.TaskID)
	}
	return nil
}

// CommitRemoteTask 原子提交任务快照和首次确认的终态报告。
func (s *Store) CommitRemoteTask(ctx context.Context, task remoteexec.Task, observation remoteexec.TaskObservation) (remoteexec.Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return remoteexec.Task{}, fmt.Errorf("begin remote task commit: %w", err)
	}
	defer tx.Rollback()
	current, err := scanRemoteTask(tx.QueryRowContext(ctx, remoteTaskSelect+` WHERE task_id = ?`, task.TaskID))
	if err != nil {
		return remoteexec.Task{}, fmt.Errorf("read remote task before commit: %w", err)
	}
	if current.SessionID != task.SessionID || current.HandID != task.HandID || current.HandPrincipalID != task.HandPrincipalID || current.Tool != task.Tool {
		return remoteexec.Task{}, fmt.Errorf("remote task %q identity changed", task.TaskID)
	}
	next, err := mergeRemoteTask(current, task, observation)
	if err != nil {
		return remoteexec.Task{}, err
	}
	if next == current {
		return current, nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE remote_tasks SET status = ?, started_at = ?, finished_at = ?, updated_at = ?,
		log_bytes = ?, truncated = ?, stale = ?, error = ?, terminal_source = ?
		WHERE task_id = ? AND session_id = ? AND hand_id = ? AND status = ? AND updated_at = ? AND terminal_source = ?`,
		next.Status, millis(next.StartedAt), millis(next.FinishedAt), millis(next.UpdatedAt), next.LogBytes, next.Truncated,
		next.Stale, next.Error, next.TerminalSource, current.TaskID, current.SessionID, current.HandID, current.Status,
		millis(current.UpdatedAt), current.TerminalSource)
	if err != nil {
		return remoteexec.Task{}, fmt.Errorf("update reconciled task: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return remoteexec.Task{}, fmt.Errorf("count reconciled task update: %w", err)
	}
	if changed != 1 {
		return remoteexec.Task{}, fmt.Errorf("task changed during reconciliation")
	}
	var report reports.Report
	var created bool
	if !current.ConfirmedTerminal() && next.ConfirmedTerminal() {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id = ?)`, next.SessionID).Scan(&exists); err != nil {
			return remoteexec.Task{}, fmt.Errorf("verify task report conversation: %w", err)
		}
		if exists {
			report, created, err = insertConversationReport(ctx, tx, taskReport(next))
			if err != nil {
				return remoteexec.Task{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return remoteexec.Task{}, fmt.Errorf("commit remote task and report: %w", err)
	}
	if created {
		s.publishConversationReport(report)
	}
	return next, nil
}

func mergeRemoteTask(current, next remoteexec.Task, observation remoteexec.TaskObservation) (remoteexec.Task, error) {
	if observation != remoteexec.TaskObservationLocal && observation != remoteexec.TaskObservationHand &&
		observation != remoteexec.TaskObservationNotAdmitted {
		return remoteexec.Task{}, fmt.Errorf("unknown task observation source")
	}
	if current.ConfirmedTerminal() {
		if observation == remoteexec.TaskObservationHand && current.TerminalSource != remoteexec.TaskObservationNotAdmitted {
			if current.Status != next.Status {
				return remoteexec.Task{}, fmt.Errorf("Hand status conflicts with committed task terminal state")
			}
			next.StartedAt, next.FinishedAt = current.StartedAt, current.FinishedAt
		} else {
			if observation == remoteexec.TaskObservationLocal && next.Stale && !current.Stale {
				current.Stale, current.UpdatedAt = true, next.UpdatedAt
			}
			return current, nil
		}
	} else {
		switch observation {
		case remoteexec.TaskObservationLocal:
			if next.ConfirmedTerminal() {
				return remoteexec.Task{}, fmt.Errorf("task terminal state lacks confirmation")
			}
			if protocol.IsTerminalTaskStatus(current.Status) && current.Status != next.Status {
				return current, nil
			}
		case remoteexec.TaskObservationNotAdmitted:
			if next.Status != protocol.TaskLost || next.FinishedAt.IsZero() || current.Status == protocol.TaskRunning || !current.StartedAt.IsZero() {
				return remoteexec.Task{}, fmt.Errorf("invalid task start rejection")
			}
		case remoteexec.TaskObservationHand:
			if protocol.IsTerminalTaskStatus(next.Status) != !next.FinishedAt.IsZero() {
				return remoteexec.Task{}, fmt.Errorf("invalid Hand task terminal state")
			}
		}
		if next.Status == protocol.TaskPending && current.Status == protocol.TaskRunning {
			return current, nil
		}
	}
	next.CreatedAt, next.DetailMode, next.ArgsDigest = current.CreatedAt, current.DetailMode, current.ArgsDigest
	next.HandPrincipalID = current.HandPrincipalID
	next.WorkspaceDigest, next.ContractDigest = current.WorkspaceDigest, current.ContractDigest
	next.TerminalSource = current.TerminalSource
	if !current.ConfirmedTerminal() && next.ConfirmedTerminal() {
		next.TerminalSource = observation
	}
	if next.UpdatedAt.Before(current.UpdatedAt) {
		next.UpdatedAt = current.UpdatedAt
	}
	return next, nil
}

func taskReport(task remoteexec.Task) reports.Report {
	outcome := reports.Outcome(task.Status)
	if task.TerminalSource == remoteexec.TaskObservationNotAdmitted {
		outcome = reports.OutcomeStartNotAdmitted
	}
	report := reports.Report{
		ConversationID: task.SessionID, SubjectKind: reports.SubjectTask, SubjectID: task.TaskID,
		ReportKind: reports.KindTaskTerminal, Outcome: outcome, FinishedAt: task.FinishedAt,
		NeedsAction: outcome != reports.OutcomeSucceeded && outcome != reports.OutcomeCancelled,
	}
	if task.TerminalSource == remoteexec.TaskObservationHand && task.DetailMode == protocol.FaceDetailModeTransparent {
		report.Evidence = append(report.Evidence, reports.EvidenceRef{Kind: reports.EvidenceTaskLog, ID: task.TaskID})
		if task.Status != protocol.TaskLost {
			report.Evidence = append(report.Evidence, reports.EvidenceRef{Kind: reports.EvidenceTaskResult, ID: task.TaskID})
		}
	}
	return report
}

// GetRemoteTask 查询任务元数据。
func (s *Store) GetRemoteTask(taskID string) (remoteexec.Task, error) {
	return s.GetRemoteTaskContext(context.Background(), taskID)
}

// GetRemoteTaskContext 在调用预算内查询任务元数据。
func (s *Store) GetRemoteTaskContext(ctx context.Context, taskID string) (remoteexec.Task, error) {
	return scanRemoteTask(s.db.QueryRowContext(ctx, remoteTaskSelect+` WHERE task_id = ?`, taskID))
}

// ListRemoteTasksBySession 查询会话拥有的任务，按创建时间倒序返回。
func (s *Store) ListRemoteTasksBySession(sessionID string) ([]remoteexec.Task, error) {
	rows, err := s.db.Query(remoteTaskSelect+` WHERE session_id = ? ORDER BY created_at DESC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []remoteexec.Task
	for rows.Next() {
		task, err := scanRemoteTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

// ListRemoteProtectionTasks 返回重启后仍需保护的 durable task 与其原始 request 绑定。
func (s *Store) ListRemoteProtectionTasks() ([]remoteexec.ProtectionSeed, error) {
	rows, err := s.db.Query(`SELECT t.session_id, t.task_id, COALESCE(r.request_id, ''), t.created_at, t.stale
		FROM remote_tasks t LEFT JOIN remote_runs r ON r.id = t.task_id
		WHERE t.stale = 1 OR t.status NOT IN ('succeeded','failed','cancelled','timed_out','lost')
		ORDER BY t.session_id, t.task_id`)
	if err != nil {
		return nil, fmt.Errorf("list remote protection tasks: %w", err)
	}
	defer rows.Close()
	var result []remoteexec.ProtectionSeed
	for rows.Next() {
		var seed remoteexec.ProtectionSeed
		var stale bool
		if err := rows.Scan(&seed.SessionID, &seed.Record.ID, &seed.Record.RequestID, &seed.Record.LegacyCreatedAt, &stale); err != nil {
			return nil, fmt.Errorf("scan remote protection task: %w", err)
		}
		seed.Record.Kind = "task"
		seed.Record.StateUnknown = stale
		result = append(result, seed)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read remote protection tasks: %w", err)
	}
	return result, nil
}

// DeleteRemoteTask 删除指定任务元数据。
func (s *Store) DeleteRemoteTask(taskID string) error {
	result, err := s.db.Exec(`DELETE FROM remote_tasks WHERE task_id = ?`, taskID)
	if err != nil {
		return fmt.Errorf("delete remote task: %w", err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("remote task %q not found", taskID)
	}
	return nil
}

// RecoverRemoteTasks 将遗留非终态快照标记为 stale，保留合法协议状态以便重连对账。
func (s *Store) RecoverRemoteTasks() (int, error) {
	result, err := s.db.Exec(`UPDATE remote_tasks SET stale = 1, updated_at = ?
		WHERE stale = 0 AND status NOT IN ('succeeded','failed','cancelled','timed_out','lost')`, time.Now().UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("recover remote tasks: %w", err)
	}
	n, err := result.RowsAffected()
	return int(n), err
}

const remoteTaskSelect = `SELECT task_id, session_id, hand_id, hand_principal_id, tool, args_digest, detail_mode, status, created_at,
	started_at, finished_at, updated_at, log_bytes, truncated, stale, error, terminal_source, workspace_digest, contract_digest FROM remote_tasks`

func scanRemoteTask(row scanner) (remoteexec.Task, error) {
	var task remoteexec.Task
	var created, started, finished, updated int64
	err := row.Scan(&task.TaskID, &task.SessionID, &task.HandID, &task.HandPrincipalID, &task.Tool, &task.ArgsDigest, &task.DetailMode, &task.Status,
		&created, &started, &finished, &updated, &task.LogBytes, &task.Truncated, &task.Stale, &task.Error, &task.TerminalSource,
		&task.WorkspaceDigest, &task.ContractDigest)
	if err != nil {
		return remoteexec.Task{}, err
	}
	task.CreatedAt = time.UnixMilli(created)
	task.UpdatedAt = time.UnixMilli(updated)
	if task.DetailMode == "" {
		task.DetailMode = protocol.FaceDetailModeSummary
	}
	if started > 0 {
		task.StartedAt = time.UnixMilli(started)
	}
	if finished > 0 {
		task.FinishedAt = time.UnixMilli(finished)
	}
	return task, nil
}

func millis(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UnixMilli()
}

var _ remoteexec.TaskStore = (*Store)(nil)
