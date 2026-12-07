package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

const delegationStepsSchema = `CREATE TABLE IF NOT EXISTS delegation_steps (
	delegation_id TEXT NOT NULL REFERENCES delegations(delegation_id) ON DELETE CASCADE,
	step_sequence INTEGER NOT NULL CHECK (step_sequence > 0),
	run_id TEXT NOT NULL UNIQUE REFERENCES remote_runs(id),
	task_id TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (delegation_id, step_sequence)
)`

// insertDelegationStep 与远程 run/task 接纳共用调用者事务，且在 RPC 派发前完成。
func insertDelegationStep(ctx context.Context, tx *sql.Tx, binding delegation.StepBinding, conversationID, handID, runID, taskID string) error {
	if binding.DelegationID == "" || binding.Sequence <= 0 || !isDelegationDigest(binding.WorkspaceDigest) ||
		conversationID == "" || handID == "" || runID == "" ||
		(taskID != "" && taskID != runID) {
		return delegation.ErrInvalid
	}
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM delegations d
		JOIN sessions s ON s.id = d.conversation_id AND s.group_id = d.group_id
		JOIN remote_runs r ON r.id = ? AND r.session_id = d.conversation_id AND r.hand_id = d.hand_id
		WHERE d.delegation_id = ? AND d.conversation_id = ? AND d.hand_id = ? AND d.workspace_digest = ? AND d.status = 'running'
		AND d.cancel_requested_at = 0 AND r.status = 'created'
		AND (? = EXISTS (SELECT 1 FROM remote_tasks t
			WHERE t.task_id = r.id AND t.session_id = d.conversation_id AND t.hand_id = d.hand_id AND t.status = 'pending')))`,
		runID, binding.DelegationID, conversationID, handID, binding.WorkspaceDigest, taskID != "").Scan(&allowed); err != nil {
		return fmt.Errorf("verify delegation step: %w", err)
	}
	if !allowed {
		return delegation.ErrStateChanged
	}
	record, err := readDelegationTx(ctx, tx, binding.DelegationID)
	if err != nil {
		return err
	}
	if err := verifyDelegationClaim(ctx, tx, record); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO delegation_steps (delegation_id, step_sequence, run_id, task_id)
		VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, binding.DelegationID, binding.Sequence, runID, taskID)
	if err := delegationUpdated(result, err); errors.Is(err, delegation.ErrStateChanged) {
		return delegation.ErrConflict
	} else if err != nil {
		return fmt.Errorf("bind delegation step: %w", err)
	}
	return nil
}

// ListDelegationSteps 按此前持久绑定的步骤顺序读取子 run 和后台任务 ID。
func (s *Store) ListDelegationSteps(ctx context.Context, id string) ([]delegation.Step, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT step_sequence, run_id, task_id FROM delegation_steps
		WHERE delegation_id = ? ORDER BY step_sequence`, id)
	if err != nil {
		return nil, fmt.Errorf("list delegation steps: %w", err)
	}
	defer rows.Close()
	var steps []delegation.Step
	for rows.Next() {
		var step delegation.Step
		if err := rows.Scan(&step.Sequence, &step.RunID, &step.TaskID); err != nil {
			return nil, fmt.Errorf("read delegation step: %w", err)
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func delegationReportEvidence(ctx context.Context, tx *sql.Tx, record delegation.Record) ([]reports.EvidenceRef, error) {
	if record.DetailMode != protocol.FaceDetailModeTransparent {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT run_id, task_id FROM delegation_steps
		WHERE delegation_id = ? ORDER BY step_sequence LIMIT 2`, record.ID)
	if err != nil {
		return nil, fmt.Errorf("list delegation report evidence: %w", err)
	}
	defer rows.Close()
	var evidence []reports.EvidenceRef
	for rows.Next() {
		var runID, taskID string
		if err := rows.Scan(&runID, &taskID); err != nil {
			return nil, fmt.Errorf("read delegation report evidence: %w", err)
		}
		ref := reports.EvidenceRef{Kind: reports.EvidenceRun, ID: runID}
		if taskID != "" {
			ref = reports.EvidenceRef{Kind: reports.EvidenceTaskLog, ID: taskID}
		}
		evidence = append(evidence, ref)
	}
	return evidence, rows.Err()
}
