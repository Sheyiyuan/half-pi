package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

const (
	maxActiveWorksPerPrincipal = 2
	maxActiveWorks             = 32
)

const workRecordsSchema = `
CREATE TABLE IF NOT EXISTS works (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	work_id TEXT NOT NULL UNIQUE,
	conversation_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	group_id TEXT NOT NULL,
	principal_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	intent_digest TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'interrupted', 'cancelled')),
	version INTEGER NOT NULL CHECK (version >= 1),
	report_id TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	finished_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(principal_id, request_id),
	CHECK ((status IN ('queued', 'running') AND finished_at = 0 AND report_id = '') OR
		(status IN ('succeeded', 'failed', 'interrupted', 'cancelled') AND finished_at >= created_at AND report_id <> ''))
);`

const workSchema = workRecordsSchema + `
CREATE INDEX IF NOT EXISTS idx_works_active ON works(sequence) WHERE status IN ('queued', 'running');
CREATE TABLE IF NOT EXISTS work_steps (
	work_id TEXT NOT NULL REFERENCES works(work_id) ON DELETE CASCADE,
	ordinal INTEGER NOT NULL CHECK (ordinal IN (1, 2)),
	task_id TEXT NOT NULL,
	hand_id TEXT NOT NULL,
	tool TEXT NOT NULL,
	workspace_digest TEXT NOT NULL,
	contract_digest TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'interrupted', 'skipped')),
	PRIMARY KEY(work_id, ordinal),
	UNIQUE(work_id, hand_id),
	UNIQUE(work_id, task_id)
);
CREATE TABLE IF NOT EXISTS work_attempts (
	attempt_id TEXT PRIMARY KEY,
	work_id TEXT NOT NULL,
	step_ordinal INTEGER NOT NULL,
	attempt_no INTEGER NOT NULL CHECK (attempt_no >= 1),
	delegation_id TEXT NOT NULL UNIQUE REFERENCES delegations(delegation_id),
	status TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'interrupted')),
	version INTEGER NOT NULL CHECK (version >= 1),
	report_id TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	finished_at INTEGER NOT NULL DEFAULT 0,
	FOREIGN KEY(work_id, step_ordinal) REFERENCES work_steps(work_id, ordinal) ON DELETE CASCADE,
	UNIQUE(work_id, step_ordinal, attempt_no),
	CHECK ((status = 'running' AND finished_at = 0 AND report_id = '') OR
		(status IN ('succeeded', 'failed', 'interrupted') AND finished_at >= created_at AND report_id <> ''))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_work_attempts_active
	ON work_attempts(work_id, step_ordinal) WHERE status = 'running';
` + workControlsSchema + workReceiptsSchema + `
CREATE INDEX IF NOT EXISTS idx_works_conversation_sequence ON works(conversation_id, sequence DESC);`

const workControlsSchema = `
CREATE TABLE IF NOT EXISTS work_controls (
	work_id TEXT PRIMARY KEY REFERENCES works(work_id) ON DELETE CASCADE,
	control_state TEXT NOT NULL CHECK (control_state IN ('stopping', 'paused', 'cancelling'))
);`

const workReceiptsSchema = `
CREATE TABLE IF NOT EXISTS work_control_receipts (
	principal_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	work_id TEXT NOT NULL REFERENCES works(work_id) ON DELETE CASCADE,
	action TEXT NOT NULL CHECK (action IN ('takeover', 'resume', 'cancel')),
	expected_version INTEGER NOT NULL CHECK (expected_version >= 1),
	digest TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY(principal_id, request_id)
);`

const selectWork = `SELECT works.work_id, conversation_id, works.group_id, principal_id, request_id, intent_digest,
	status, version, report_id, works.created_at, works.updated_at, finished_at, COALESCE(c.control_state, '') FROM works
	JOIN sessions ON sessions.id = works.conversation_id AND sessions.group_id = works.group_id
	LEFT JOIN work_controls c ON c.work_id = works.work_id`

// AdmitWork 原子验证主体及两台设备的持久证据，绑定请求并接纳固定的诊断步骤。
func (s *Store) AdmitWork(ctx context.Context, input work.Admission) (work.Record, error) {
	for _, id := range []string{input.ConversationID, input.GroupID, input.PrincipalID, input.RequestID, input.FailedTaskID, input.BaselineTaskID} {
		if !validReportEvidenceID(id) {
			return work.Record{}, work.ErrInvalid
		}
	}
	if input.FailedTaskID == input.BaselineTaskID {
		return work.Record{}, work.ErrInvalid
	}
	digest := input.CanonicalDigest()
	if input.IntentDigest != "" && input.IntentDigest != digest {
		return work.Record{}, work.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return work.Record{}, fmt.Errorf("begin work admission: %w", err)
	}
	defer tx.Rollback()
	if err := verifyWorkPrincipal(ctx, tx, input.PrincipalID, input.ConversationID, input.GroupID); err != nil {
		return work.Record{}, err
	}
	var priorID, priorDigest string
	err = tx.QueryRowContext(ctx, `SELECT work_id, intent_digest FROM works WHERE principal_id = ? AND request_id = ?`,
		input.PrincipalID, input.RequestID).Scan(&priorID, &priorDigest)
	if err == nil {
		if priorDigest != digest {
			return work.Record{}, work.ErrConflict
		}
		return getWork(ctx, tx, input.ConversationID, priorID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return work.Record{}, fmt.Errorf("read work admission key: %w", err)
	}
	failed, err := readWorkSource(ctx, tx, input.ConversationID, input.FailedTaskID, protocol.TaskFailed, work.FailedStepOrdinal)
	if err != nil {
		return work.Record{}, err
	}
	baseline, err := readWorkSource(ctx, tx, input.ConversationID, input.BaselineTaskID, protocol.TaskSucceeded, work.BaselineStepOrdinal)
	if err != nil {
		return work.Record{}, err
	}
	if failed.HandID == baseline.HandID {
		return work.Record{}, work.ErrForbidden
	}
	if err := checkWorkCapacity(ctx, tx, input.PrincipalID); err != nil {
		return work.Record{}, err
	}
	id, err := protocol.NewMsgID()
	if err != nil {
		return work.Record{}, fmt.Errorf("generate work ID: %w", err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	record := work.Record{
		ID: id, ConversationID: input.ConversationID, GroupID: input.GroupID, PrincipalID: input.PrincipalID,
		RequestID: input.RequestID, IntentDigest: digest, Status: work.StatusQueued, Version: 1,
		CreatedAt: now, UpdatedAt: now, Steps: []work.Step{failed, baseline},
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO works (work_id, conversation_id, group_id, principal_id, request_id,
		intent_digest, status, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.ConversationID, record.GroupID, record.PrincipalID, record.RequestID,
		record.IntentDigest, record.Status, record.Version, millis(now), millis(now)); err != nil {
		return work.Record{}, fmt.Errorf("insert work: %w", err)
	}
	for _, step := range record.Steps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO work_steps (work_id, ordinal, task_id, hand_id, tool, workspace_digest, contract_digest, status)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, step.Ordinal, step.TaskID, step.HandID, step.Tool,
			step.WorkspaceDigest, step.ContractDigest, step.Status); err != nil {
			return work.Record{}, fmt.Errorf("insert work step: %w", err)
		}
	}
	meta := lifecycle.NewMeta(lifecycle.SourceFace).WithConversation(record.ConversationID).WithGroup(record.GroupID).
		WithPrincipal(record.PrincipalID).WithRequest(record.RequestID).WithNode("mind").EventMeta(0)
	meta.OccurredAt = now
	if err := insertSecurityDecision(ctx, tx, lifecycle.AuditMutation{
		Meta: meta, ActionKind: "work_admission", ResourceName: record.ID,
		InputDigest: record.IntentDigest, Decision: "allow", ReasonCode: "work_queued",
	}); err != nil {
		return work.Record{}, fmt.Errorf("audit work admission: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return work.Record{}, fmt.Errorf("commit work admission: %w", err)
	}
	return record, nil
}

func checkWorkCapacity(ctx context.Context, tx *sql.Tx, principalID string) error {
	var total, principal int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE principal_id = ?)
		FROM works WHERE status IN ('queued', 'running')`, principalID).Scan(&total, &principal); err != nil {
		return fmt.Errorf("count active works: %w", err)
	}
	if total >= maxActiveWorks || principal >= maxActiveWorksPerPrincipal {
		return work.ErrCapacity
	}
	return nil
}

func verifyWorkPrincipal(ctx context.Context, tx *sql.Tx, principalID, conversationID, groupID string) error {
	if err := verifyDelegationPrincipal(ctx, tx, principalID); err != nil {
		if errors.Is(err, delegation.ErrForbidden) {
			return work.ErrForbidden
		}
		return err
	}
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id = ? AND group_id = ?)`,
		conversationID, groupID).Scan(&owned); err != nil {
		return fmt.Errorf("verify work conversation: %w", err)
	}
	if !owned {
		return work.ErrForbidden
	}
	return nil
}

func readWorkSource(ctx context.Context, tx *sql.Tx, conversationID, taskID string, status protocol.TaskStatus, ordinal int) (work.Step, error) {
	task, err := scanRemoteTask(tx.QueryRowContext(ctx, remoteTaskSelect+` WHERE task_id = ? AND session_id = ?`, taskID, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return work.Step{}, work.ErrForbidden
	}
	if err != nil {
		return work.Step{}, fmt.Errorf("read work source task: %w", err)
	}
	if task.Status != status || !task.ConfirmedTerminal() || task.TerminalSource != remoteexec.TaskObservationHand ||
		task.DetailMode != protocol.FaceDetailModeTransparent || !validReportEvidenceID(task.HandID) || !validReportEvidenceID(task.Tool) ||
		!isDelegationDigest(task.WorkspaceDigest) || !isDelegationDigest(task.ContractDigest) {
		return work.Step{}, work.ErrForbidden
	}
	return work.Step{
		Ordinal: ordinal, TaskID: task.TaskID, HandID: task.HandID, Tool: task.Tool,
		WorkspaceDigest: task.WorkspaceDigest, ContractDigest: task.ContractDigest, Status: work.StepPending,
	}, nil
}

// GetWork 从一致的快照读取指定会话的工作和步骤。
func (s *Store) GetWork(ctx context.Context, conversationID, id string) (work.Record, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return work.Record{}, fmt.Errorf("begin work lookup: %w", err)
	}
	defer tx.Rollback()
	return getWork(ctx, tx, conversationID, id)
}

func getWork(ctx context.Context, tx *sql.Tx, conversationID, id string) (work.Record, error) {
	record, err := scanWork(tx.QueryRowContext(ctx, selectWork+` WHERE conversation_id = ? AND works.work_id = ?`, conversationID, id))
	if err != nil {
		return work.Record{}, err
	}
	return loadWorkSteps(ctx, tx, record)
}

func scanWork(row scanner) (work.Record, error) {
	var record work.Record
	var createdAt, updatedAt, finishedAt int64
	if err := row.Scan(&record.ID, &record.ConversationID, &record.GroupID, &record.PrincipalID,
		&record.RequestID, &record.IntentDigest, &record.Status, &record.Version, &record.ReportID,
		&createdAt, &updatedAt, &finishedAt, &record.ControlState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return work.Record{}, work.ErrNotFound
		}
		return work.Record{}, fmt.Errorf("read work: %w", err)
	}
	record.CreatedAt, record.UpdatedAt, record.FinishedAt = delegationTime(createdAt), delegationTime(updatedAt), delegationTime(finishedAt)
	return record, nil
}

func loadWorkSteps(ctx context.Context, tx *sql.Tx, record work.Record) (work.Record, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.ordinal, s.task_id, s.hand_id, s.tool, s.workspace_digest, s.contract_digest, s.status,
		COALESCE(a.attempt_id, ''), COALESCE(a.attempt_no, 0), COALESCE(a.delegation_id, ''),
		COALESCE(a.status, ''), COALESCE(d.status = 'queued', 0), COALESCE(a.version, 0),
		COALESCE(a.report_id, ''), COALESCE(a.created_at, 0), COALESCE(a.finished_at, 0)
		FROM work_steps s LEFT JOIN work_attempts a ON a.work_id = s.work_id AND a.step_ordinal = s.ordinal
		AND a.attempt_no = (SELECT MAX(prior.attempt_no) FROM work_attempts prior WHERE prior.work_id = s.work_id AND prior.step_ordinal = s.ordinal)
		LEFT JOIN delegations d ON d.delegation_id = a.delegation_id
		WHERE s.work_id = ? ORDER BY s.ordinal`, record.ID)
	if err != nil {
		return work.Record{}, fmt.Errorf("query work steps: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var step work.Step
		var attempt work.Attempt
		var createdAt, finishedAt int64
		if err := rows.Scan(&step.Ordinal, &step.TaskID, &step.HandID, &step.Tool, &step.WorkspaceDigest, &step.ContractDigest, &step.Status,
			&attempt.ID, &attempt.Number, &attempt.DelegationID, &attempt.Status, &attempt.Queued, &attempt.Version,
			&attempt.ReportID, &createdAt, &finishedAt); err != nil {
			return work.Record{}, fmt.Errorf("read work step: %w", err)
		}
		if attempt.ID != "" {
			attempt.CreatedAt, attempt.FinishedAt = delegationTime(createdAt), delegationTime(finishedAt)
			step.Attempt = &attempt
		}
		record.Steps = append(record.Steps, step)
	}
	if err := rows.Err(); err != nil {
		return work.Record{}, fmt.Errorf("iterate work steps: %w", err)
	}
	if len(record.Steps) != work.BaselineStepOrdinal {
		return work.Record{}, fmt.Errorf("work %q has incomplete steps", record.ID)
	}
	return record, nil
}

// ListActiveWorks 以稳定接纳顺序读取有界批次的活跃工作供协调器恢复。
func (s *Store) ListActiveWorks(ctx context.Context, limit int) ([]work.Record, error) {
	if limit < 1 || limit > 128 {
		return nil, work.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin active work lookup: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, selectWork+` WHERE status IN ('queued', 'running') ORDER BY sequence LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query active works: %w", err)
	}
	records, err := readWorkRows(rows)
	if err != nil {
		return nil, err
	}
	for i, record := range records {
		withSteps, err := loadWorkSteps(ctx, tx, record)
		if err != nil {
			return nil, err
		}
		records[i] = withSteps
	}
	return records, nil
}

// startWorkAttempt 与子委派接纳共用事务，确保失败诊断成功后才允许领取基线。
func startWorkAttempt(ctx context.Context, tx *sql.Tx, record work.Record, ordinal int, attemptID, delegationID string, now time.Time) error {
	if !validReportEvidenceID(attemptID) || !validReportEvidenceID(delegationID) || now.IsZero() {
		return work.ErrInvalid
	}
	if ordinal != work.FailedStepOrdinal && ordinal != work.BaselineStepOrdinal {
		return work.ErrInvalid
	}
	if record.ControlState != "" {
		return work.ErrStateChanged
	}
	if err := advanceWorkVersion(ctx, tx, record, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO work_attempts (attempt_id, work_id, step_ordinal, attempt_no,
		delegation_id, status, version, created_at)
		SELECT ?, w.work_id, s.ordinal, 1 + COALESCE((
			SELECT MAX(p.attempt_no) FROM work_attempts p WHERE p.work_id = w.work_id AND p.step_ordinal = s.ordinal
		), 0), d.delegation_id, 'running', 1, w.updated_at
		FROM work_steps s JOIN works w ON w.work_id = s.work_id
		JOIN delegations d ON d.delegation_id = ? AND d.status = 'queued'
			AND d.conversation_id = w.conversation_id AND d.group_id = w.group_id AND d.principal_id = w.principal_id
			AND d.hand_id = s.hand_id AND d.workspace_digest = s.workspace_digest AND d.detail_mode = 'transparent'
			AND json_array_length(d.task_ids) = 1 AND json_extract(d.task_ids, '$[0]') = s.task_id
			AND json_extract(NULLIF(d.work_origin, ''), '$.WorkID') = w.work_id
			AND json_extract(NULLIF(d.work_origin, ''), '$.AttemptID') = ?
			AND json_extract(NULLIF(d.work_origin, ''), '$.Step') = s.ordinal
		WHERE w.work_id = ? AND s.ordinal = ? AND s.status = 'pending'
		AND NOT EXISTS (SELECT 1 FROM work_steps prior WHERE prior.work_id = w.work_id
			AND prior.ordinal < s.ordinal AND prior.status <> 'succeeded')`, attemptID, delegationID, attemptID, record.ID, ordinal)
	if err := requireWorkUpdate(result, err, "bind work attempt"); err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx, `UPDATE work_steps SET status = 'running'
		WHERE work_id = ? AND ordinal = ? AND status = 'pending'`, record.ID, ordinal)
	return requireWorkUpdate(result, err, "start work step")
}

// finishWorkAttempt 仅从已持久化的绑定委派终态收束相应尝试。
func finishWorkAttempt(ctx context.Context, tx *sql.Tx, record work.Record, ordinal int, attemptID string, status work.StepStatus, childReportID string, now time.Time) error {
	if !validReportEvidenceID(childReportID) || now.IsZero() {
		return work.ErrInvalid
	}
	var childStatus, alternateStatus delegation.Status
	switch status {
	case work.StepSucceeded:
		childStatus = delegation.StatusSucceeded
	case work.StepFailed:
		childStatus = delegation.StatusFailed
	case work.StepInterrupted:
		childStatus, alternateStatus = delegation.StatusInterrupted, delegation.StatusCancelled
	default:
		return work.ErrInvalid
	}
	if ordinal < work.FailedStepOrdinal || ordinal > len(record.Steps) || record.Steps[ordinal-1].Ordinal != ordinal {
		return work.ErrStateChanged
	}
	attempt := record.Steps[ordinal-1].Attempt
	if attempt == nil || attempt.ID != attemptID || attempt.Status != work.StepRunning {
		return work.ErrStateChanged
	}
	if err := advanceWorkVersion(ctx, tx, record, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE work_attempts SET status = ?, report_id = ?, version = version + 1,
		finished_at = (SELECT updated_at FROM works WHERE work_id = ?)
		WHERE work_id = ? AND step_ordinal = ? AND attempt_id = ? AND version = ? AND status = 'running'
		AND EXISTS (SELECT 1 FROM delegations d JOIN conversation_reports r ON r.report_id = d.report_id
			AND r.conversation_id = d.conversation_id AND r.subject_id = d.delegation_id AND r.outcome = d.status
			WHERE d.delegation_id = work_attempts.delegation_id AND d.status IN (?, ?) AND d.report_id = ?
			AND r.subject_kind = ? AND r.report_kind = ?)`, status, childReportID, record.ID,
		record.ID, ordinal, attemptID, attempt.Version, childStatus, alternateStatus, childReportID,
		reports.SubjectDelegation, reports.KindDelegationTerminal)
	if err := requireWorkUpdate(result, err, "complete work attempt"); err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx, `UPDATE work_steps SET status = ?
		WHERE work_id = ? AND ordinal = ? AND status = 'running'`, status, record.ID, ordinal)
	return requireWorkUpdate(result, err, "complete work step")
}

// finishWork 与最终工作报告共用事务，终态不再允许领取其他步骤。
func finishWork(ctx context.Context, tx *sql.Tx, record work.Record, status work.Status, reportID string, now time.Time) error {
	if !status.Terminal() || !validReportEvidenceID(reportID) || now.IsZero() {
		return work.ErrInvalid
	}
	stamp := max(millis(now), millis(record.UpdatedAt))
	result, err := tx.ExecContext(ctx, `UPDATE works SET status = ?, report_id = ?, version = version + 1, updated_at = ?, finished_at = ?
		WHERE work_id = ? AND version = ? AND status IN ('queued', 'running')
		AND NOT EXISTS (SELECT 1 FROM work_steps s WHERE s.work_id = works.work_id AND s.status = 'running')
		AND ((SELECT COUNT(*) FROM work_steps s WHERE s.work_id = works.work_id AND s.status = 'succeeded') = 2) IS ?
		AND EXISTS (SELECT 1 FROM conversation_reports r WHERE r.report_id = ? AND r.conversation_id = works.conversation_id
			AND r.subject_kind = ? AND r.subject_id = works.work_id AND r.report_kind = ? AND r.outcome = ?)`,
		status, reportID, stamp, stamp, record.ID, record.Version, status == work.StatusSucceeded, reportID,
		reports.SubjectWork, reports.KindWorkTerminal, reports.Outcome(status))
	if err := requireWorkUpdate(result, err, "complete work"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_steps SET status = 'skipped' WHERE work_id = ? AND status = 'pending'`, record.ID); err != nil {
		return fmt.Errorf("skip pending work steps: %w", err)
	}
	if record.ControlState != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM work_controls WHERE work_id = ?`, record.ID); err != nil {
			return fmt.Errorf("clear terminal work control: %w", err)
		}
	}
	return nil
}

func advanceWorkVersion(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE works SET status = 'running', version = version + 1, updated_at = MAX(updated_at, ?)
		WHERE work_id = ? AND version = ? AND status IN ('queued', 'running')`, millis(now), record.ID, record.Version)
	return requireWorkUpdate(result, err, "advance work version")
}

func requireWorkUpdate(result sql.Result, err error, action string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s count: %w", action, err)
	}
	if count != 1 {
		return work.ErrStateChanged
	}
	return nil
}
