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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

// AdvanceWorkDelegations 对账撤权与取消，启用时推进其余工作，并在提交后发布委派与报告。
func (s *Store) AdvanceWorkDelegations(ctx context.Context, now time.Time, limit int, enabled bool,
	allowed func(context.Context, string, string) bool) error {
	if now.IsZero() || limit < 1 || limit > 128 || allowed == nil {
		return work.ErrInvalid
	}
	type key struct{ conversation, work string }
	rows, err := s.db.QueryContext(ctx, `SELECT w.conversation_id, w.work_id, w.principal_id,
		COALESCE(c.control_state, ''), face.scopes, EXISTS (
			SELECT 1 FROM work_attempts a JOIN delegations d ON d.delegation_id = a.delegation_id
			WHERE a.work_id = w.work_id AND a.status = 'running' AND d.status IN ('queued', 'running', 'awaiting_approval'))
		FROM works w LEFT JOIN work_controls c ON c.work_id = w.work_id
		LEFT JOIN face_tokens face ON face.id = CAST(w.principal_id AS INTEGER) AND CAST(face.id AS TEXT) = w.principal_id
		WHERE w.status IN ('queued', 'running') ORDER BY w.sequence LIMIT ?`, maxActiveWorks)
	if err != nil {
		return fmt.Errorf("query advanceable works: %w", err)
	}
	defer rows.Close()
	candidates := make([]key, 0, limit)
	for len(candidates) < limit && rows.Next() {
		var candidate key
		var principal string
		var control work.ControlState
		var scopes sql.NullString
		var childActive bool
		if err := rows.Scan(&candidate.conversation, &candidate.work, &principal, &control, &scopes, &childActive); err != nil {
			return fmt.Errorf("read advanceable work: %w", err)
		}
		// 只为需要推进或权限可能变化的记录开启事务，事务内重新检查当前状态。
		switch control {
		case work.ControlCancelling:
			if childActive {
				continue
			}
		default:
			permissionsCurrent := scopes.Valid && verifyDelegationScopes(scopes.String) == nil &&
				(!enabled || allowed(ctx, candidate.conversation, principal))
			progressAllowed := control == work.ControlStopping || enabled && control != work.ControlPaused
			if permissionsCurrent && (childActive || !progressAllowed) {
				continue
			}
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate advanceable works: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close advanceable works: %w", err)
	}
	var advanceErr error
	for _, candidate := range candidates {
		queued, stopped, err := s.advanceWorkDelegations(ctx, candidate.conversation, candidate.work, now, enabled, allowed)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			advanceErr = errors.Join(advanceErr, err)
			continue
		}
		if queued.ID != "" {
			s.publishDelegation(queued)
		}
		s.publishWorkStop(stopped)
	}
	return advanceErr
}

func (s *Store) advanceWorkDelegations(ctx context.Context, conversationID, workID string, now time.Time, enabled bool,
	allowed func(context.Context, string, string) bool) (delegation.Record, workStopResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, workStopResult{}, fmt.Errorf("begin work advance: %w", err)
	}
	defer tx.Rollback()
	record, err := getWork(ctx, tx, conversationID, workID)
	if errors.Is(err, work.ErrNotFound) || err == nil && record.Status.Terminal() {
		return delegation.Record{}, workStopResult{}, nil
	}
	if err != nil {
		return delegation.Record{}, workStopResult{}, err
	}
	now = now.UTC().Truncate(time.Millisecond)
	if now.Before(record.UpdatedAt) {
		now = record.UpdatedAt
	}
	var queued delegation.Record
	var stopped workStopResult
	if record.ControlState == work.ControlCancelling {
		stopped.workReport, err = settleWorkStop(ctx, tx, record, now)
	} else {
		permissionErr := verifyWorkPrincipal(ctx, tx, record.PrincipalID, record.ConversationID, record.GroupID)
		switch {
		case permissionErr != nil && !errors.Is(permissionErr, work.ErrForbidden):
			return delegation.Record{}, workStopResult{}, permissionErr
		case permissionErr != nil || enabled && !allowed(ctx, record.ConversationID, record.PrincipalID):
			stopped, err = revokeWorkTx(ctx, tx, record, now)
		case record.ControlState == work.ControlStopping:
			stopped.workReport, err = settleWorkStop(ctx, tx, record, now)
		case enabled && record.ControlState != work.ControlPaused:
			queued, stopped.workReport, err = advanceWorkTx(ctx, tx, record, now)
		default:
			return delegation.Record{}, workStopResult{}, nil
		}
	}
	if err != nil {
		return delegation.Record{}, workStopResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, workStopResult{}, fmt.Errorf("commit work advance: %w", err)
	}
	return queued, stopped, nil
}

func revokeWorkTx(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) (workStopResult, error) {
	result, err := requestWorkStopTx(ctx, tx, record, work.ControlCancelling, now)
	if err != nil {
		return workStopResult{}, err
	}
	meta := lifecycle.NewMeta(lifecycle.SourceMind).WithConversation(record.ConversationID).WithGroup(record.GroupID).
		WithPrincipal(record.PrincipalID).WithRequest(record.RequestID).WithNode("mind").EventMeta(0)
	meta.OccurredAt = now
	err = insertSecurityDecision(ctx, tx, lifecycle.AuditMutation{
		Meta: meta, ActionKind: "work_control", ResourceName: record.ID,
		InputDigest: record.IntentDigest, Decision: "allow", ReasonCode: "permission_revoked",
	})
	if err != nil {
		return workStopResult{}, fmt.Errorf("audit work revocation: %w", err)
	}
	return result, nil
}

func advanceWorkTx(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) (delegation.Record, reports.Report, error) {
	record, child, err := settleWorkAttempt(ctx, tx, record, now)
	if err != nil || child.ID != "" && !child.Status.Terminal() {
		return delegation.Record{}, reports.Report{}, err
	}
	for _, step := range record.Steps {
		switch step.Status {
		case work.StepSucceeded:
			continue
		case work.StepFailed:
			report, err := finishWorkReport(ctx, tx, record, work.StatusFailed, now)
			return delegation.Record{}, report, err
		case work.StepInterrupted:
			report, err := finishWorkReport(ctx, tx, record, work.StatusInterrupted, now)
			return delegation.Record{}, report, err
		case work.StepPending:
			queued, err := enqueueWorkStep(ctx, tx, record, step, now)
			switch {
			case errors.Is(err, delegation.ErrQueueFull), errors.Is(err, delegation.ErrPrincipalQuota):
				return delegation.Record{}, reports.Report{}, nil
			case errors.Is(err, work.ErrForbidden):
				report, err := finishWorkReport(ctx, tx, record, work.StatusFailed, now)
				return delegation.Record{}, report, err
			default:
				return queued, reports.Report{}, err
			}
		default:
			return delegation.Record{}, reports.Report{}, work.ErrStateChanged
		}
	}
	report, err := finishWorkReport(ctx, tx, record, work.StatusSucceeded, now)
	return delegation.Record{}, report, err
}

// settleWorkAttempt 对账当前尝试，结束时只使用已写入子委派报告的结果。
func settleWorkAttempt(ctx context.Context, tx *sql.Tx, record work.Record, now time.Time) (work.Record, delegation.Record, error) {
	for _, step := range record.Steps {
		if step.Status != work.StepRunning {
			continue
		}
		child, err := readWorkAttemptDelegation(ctx, tx, record, step)
		if err != nil {
			return work.Record{}, delegation.Record{}, err
		}
		if !child.Status.Terminal() {
			return record, child, nil
		}
		result := work.StepFailed
		switch child.Status {
		case delegation.StatusSucceeded:
			result = work.StepSucceeded
		case delegation.StatusInterrupted, delegation.StatusCancelled:
			result = work.StepInterrupted
		}
		if err := finishWorkAttempt(ctx, tx, record, step.Ordinal, step.Attempt.ID, result, child.ReportID, now); err != nil {
			return work.Record{}, delegation.Record{}, err
		}
		record, err = getWork(ctx, tx, record.ConversationID, record.ID)
		return record, child, err
	}
	return record, delegation.Record{}, nil
}

func enqueueWorkStep(ctx context.Context, tx *sql.Tx, record work.Record, step work.Step, now time.Time) (delegation.Record, error) {
	if err := verifyWorkPrincipal(ctx, tx, record.PrincipalID, record.ConversationID, record.GroupID); err != nil {
		return delegation.Record{}, err
	}
	if err := verifyWorkStepSource(ctx, tx, record, step); err != nil {
		return delegation.Record{}, err
	}
	if err := checkDelegationCapacity(ctx, tx, record.PrincipalID); err != nil {
		return delegation.Record{}, err
	}
	attemptID, err := protocol.NewMsgID()
	if err != nil {
		return delegation.Record{}, fmt.Errorf("generate work attempt ID: %w", err)
	}
	brief := "检查本设备已成功的基线任务。读取该任务的有界日志并引用实际使用的日志证据，说明观察到的成功条件与仍未知的事实。"
	if step.Ordinal == work.FailedStepOrdinal {
		brief = "诊断本设备已失败的任务。读取该任务的有界日志并引用实际使用的日志证据，说明观察到的失败现象与仍未知的原因。"
	}
	meta := lifecycle.NewMeta(lifecycle.SourceMind).WithRequest(record.RequestID).
		WithConversation(record.ConversationID).WithGroup(record.GroupID).WithPrincipal(record.PrincipalID).WithNode("mind")
	input := delegation.Admission{
		Parent: delegation.Parent{ConversationID: record.ConversationID, GroupID: record.GroupID, PrincipalID: record.PrincipalID, CallSeq: 1},
		Grant:  delegation.Grant{HandID: step.HandID, WorkspaceDigest: step.WorkspaceDigest, TaskIDs: []string{step.TaskID}},
		Request: delegation.Request{Brief: brief,
			Budget: delegation.Budget{ModelRequests: 4, EvidenceReads: 8, TimeoutMS: 90000, Tokens: 24000}},
		IntentDigest: lifecycle.HashString(record.IntentDigest + "\x00" + attemptID), CatalogVersion: delegation.WorkWorkerCatalogVersion(),
		DetailMode: protocol.FaceDetailModeTransparent, Meta: meta,
		WorkOrigin: &delegation.WorkOrigin{WorkID: record.ID, AttemptID: attemptID, Step: step.Ordinal},
	}
	queued, err := insertQueuedDelegation(ctx, tx, input, nil)
	if err != nil {
		return delegation.Record{}, err
	}
	if err := startWorkAttempt(ctx, tx, record, step.Ordinal, attemptID, queued.ID, now); err != nil {
		return delegation.Record{}, err
	}
	audit := meta.EventMeta(0)
	audit.OccurredAt = queued.CreatedAt
	if err := insertSecurityDecision(ctx, tx, lifecycle.AuditMutation{
		Meta: audit, ActionKind: "work_delegation_admission", ResourceName: queued.ID, TargetNode: queued.Grant.HandID,
		InputDigest: queued.IntentDigest, Decision: "allow", ReasonCode: "delegation_queued",
		Details: map[string]any{
			"work_id": record.ID, "attempt_id": attemptID, "step": step.Ordinal,
			"tool_catalog_revision": queued.CatalogVersion.Revision, "tool_catalog_digest": queued.CatalogVersion.Digest,
		},
	}); err != nil {
		return delegation.Record{}, fmt.Errorf("audit work delegation admission: %w", err)
	}
	return queued, nil
}

func verifyWorkStepSource(ctx context.Context, tx *sql.Tx, record work.Record, step work.Step) error {
	status := protocol.TaskFailed
	if step.Ordinal == work.BaselineStepOrdinal {
		status = protocol.TaskSucceeded
	}
	source, err := readWorkSource(ctx, tx, record.ConversationID, step.TaskID, status, step.Ordinal)
	if err != nil {
		return err
	}
	if source.HandID != step.HandID || source.Tool != step.Tool || source.WorkspaceDigest != step.WorkspaceDigest ||
		source.ContractDigest != step.ContractDigest {
		return work.ErrForbidden
	}
	return nil
}

func verifyWorkDelegation(ctx context.Context, tx *sql.Tx, child delegation.Record, finishing bool) error {
	record, err := getWork(ctx, tx, child.Parent.ConversationID, child.WorkOrigin.WorkID)
	if errors.Is(err, work.ErrNotFound) {
		return delegation.ErrForbidden
	}
	if err != nil {
		return err
	}
	stopped := record.ControlState == work.ControlStopping || record.ControlState == work.ControlCancelling
	if record.Status != work.StatusRunning || (record.ControlState != "" && !(finishing && stopped)) ||
		child.WorkOrigin.Step < work.FailedStepOrdinal ||
		child.WorkOrigin.Step > work.BaselineStepOrdinal {
		return delegation.ErrForbidden
	}
	step := record.Steps[child.WorkOrigin.Step-1]
	if step.Status != work.StepRunning || !matchesWorkAttempt(record, step, child) {
		return delegation.ErrForbidden
	}
	if err := verifyWorkPrincipal(ctx, tx, record.PrincipalID, record.ConversationID, record.GroupID); err != nil {
		if errors.Is(err, work.ErrForbidden) {
			return delegation.ErrForbidden
		}
		return err
	}
	if err := verifyWorkStepSource(ctx, tx, record, step); err != nil {
		if errors.Is(err, work.ErrForbidden) {
			return delegation.ErrForbidden
		}
		return err
	}
	return nil
}

func matchesWorkAttempt(record work.Record, step work.Step, child delegation.Record) bool {
	return step.Attempt != nil && child.WorkOrigin != nil && child.RuleOrigin == nil &&
		child.ID == step.Attempt.DelegationID && child.WorkOrigin.WorkID == record.ID &&
		child.WorkOrigin.AttemptID == step.Attempt.ID && child.WorkOrigin.Step == step.Ordinal &&
		child.Parent.ConversationID == record.ConversationID && child.Parent.GroupID == record.GroupID &&
		child.Parent.PrincipalID == record.PrincipalID && child.Grant.HandID == step.HandID &&
		child.Grant.WorkspaceDigest == step.WorkspaceDigest && child.DetailMode == protocol.FaceDetailModeTransparent &&
		len(child.Grant.TaskIDs) == 1 && child.Grant.TaskIDs[0] == step.TaskID
}

func readWorkAttemptDelegation(ctx context.Context, tx *sql.Tx, record work.Record, step work.Step) (delegation.Record, error) {
	if step.Attempt == nil {
		return delegation.Record{}, work.ErrStateChanged
	}
	child, err := readDelegationTx(ctx, tx, step.Attempt.DelegationID)
	if err != nil {
		return delegation.Record{}, err
	}
	if !matchesWorkAttempt(record, step, child) {
		return delegation.Record{}, work.ErrForbidden
	}
	return child, nil
}

// GetWorkDelegation 仅向当前仍有权限的工作原始主体读取该步骤已提交的证据。
func (s *Store) GetWorkDelegation(ctx context.Context, principalID string, owner work.Record, step work.Step) (delegation.Record, error) {
	if principalID == "" || principalID != owner.PrincipalID || step.Attempt == nil ||
		step.Ordinal < work.FailedStepOrdinal || step.Ordinal > work.BaselineStepOrdinal ||
		(step.Status != work.StepSucceeded && step.Status != work.StepFailed && step.Status != work.StepInterrupted) {
		return delegation.Record{}, work.ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin work evidence lookup: %w", err)
	}
	defer tx.Rollback()
	record, err := getWork(ctx, tx, owner.ConversationID, owner.ID)
	if err != nil {
		return delegation.Record{}, err
	}
	current := record.Steps[step.Ordinal-1]
	if record.PrincipalID != principalID || current.Attempt == nil || current.Attempt.ID != step.Attempt.ID ||
		current.Status != step.Status || current.Attempt.ReportID != step.Attempt.ReportID {
		return delegation.Record{}, work.ErrForbidden
	}
	if err := verifyWorkPrincipal(ctx, tx, record.PrincipalID, record.ConversationID, record.GroupID); err != nil {
		return delegation.Record{}, err
	}
	if err := verifyWorkStepSource(ctx, tx, record, current); err != nil {
		return delegation.Record{}, err
	}
	return readWorkAttemptDelegation(ctx, tx, record, current)
}

func finishWorkReport(ctx context.Context, tx *sql.Tx, record work.Record, status work.Status, now time.Time) (reports.Report, error) {
	report := reports.Report{
		ConversationID: record.ConversationID, SubjectKind: reports.SubjectWork, SubjectID: record.ID,
		ReportKind: reports.KindWorkTerminal, Outcome: reports.Outcome(status), NeedsAction: status != work.StatusSucceeded && status != work.StatusCancelled,
		CreatedAt: now, FinishedAt: now,
	}
	for _, step := range record.Steps {
		if step.Status != work.StepSucceeded {
			continue
		}
		child, err := readWorkAttemptDelegation(ctx, tx, record, step)
		if err != nil {
			return reports.Report{}, err
		}
		if child.Result == nil {
			return reports.Report{}, work.ErrStateChanged
		}
		report.NeedsAction = report.NeedsAction || child.Result.NeedsUser
		report.Evidence = append(report.Evidence, reports.EvidenceRef{Kind: reports.EvidenceTaskStatus, ID: step.TaskID})
	}
	stored, created, err := insertConversationReport(ctx, tx, report)
	if err != nil {
		return reports.Report{}, fmt.Errorf("write work report: %w", err)
	}
	if !created || stored.Outcome != report.Outcome {
		return reports.Report{}, work.ErrConflict
	}
	if err := finishWork(ctx, tx, record, status, stored.ReportID, now); err != nil {
		return reports.Report{}, err
	}
	return stored, nil
}
