package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

const delegationApprovalsSchema = `CREATE TABLE IF NOT EXISTS delegation_approvals (
	approval_id TEXT PRIMARY KEY REFERENCES approval_audits(approval_id) ON DELETE CASCADE,
	delegation_id TEXT NOT NULL REFERENCES delegations(delegation_id) ON DELETE CASCADE,
	hand_id TEXT NOT NULL,
	policy_version TEXT NOT NULL,
	step INTEGER NOT NULL CHECK(step > 0),
	UNIQUE(delegation_id, step)
)`

func (s *Store) createDelegationApproval(ctx context.Context, audit approval.AuditRecord) error {
	binding := audit.Delegation
	display := audit.Request.Delegation
	if binding.ID == "" || binding.HandID == "" || binding.Step <= 0 || binding.PolicyVersion == "" || len(binding.PolicyVersion) > 128 ||
		display == nil || display.DelegationID != binding.ID || display.HandID != binding.HandID ||
		display.Step != binding.Step || display.PolicyVersion != binding.PolicyVersion ||
		!isDelegationDigest(audit.Request.ArgsDigest) || audit.Request.RunID != "" || !audit.CreatedAt.Before(audit.Request.ExpiresAt) {
		return delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delegation approval: %w", err)
	}
	defer tx.Rollback()
	record, err := readDelegationTx(ctx, tx, binding.ID)
	if err != nil {
		return err
	}
	if record.Status != delegation.StatusRunning || !record.CancelRequestedAt.IsZero() {
		return delegation.ErrStateChanged
	}
	if record.WorkOrigin != nil {
		return delegation.ErrForbidden
	}
	if record.Parent.ConversationID != audit.Request.ConversationID || record.Parent.ChatID != audit.Request.RequestID ||
		record.Parent.GroupID != audit.Meta.GroupID || record.Parent.PrincipalID != audit.Meta.PrincipalID ||
		record.Grant.HandID != binding.HandID || binding.Step > record.Request.Budget.EvidenceReads {
		return delegation.ErrForbidden
	}
	if err := verifyDelegationClaim(ctx, tx, record); err != nil {
		return err
	}
	var waiting int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM delegations WHERE status = ?`, delegation.StatusAwaitingApproval).Scan(&waiting); err != nil {
		return fmt.Errorf("count waiting delegations: %w", err)
	}
	if waiting >= maxWaitingDelegations {
		return delegation.ErrQueueFull
	}
	if err := insertApproval(ctx, tx, audit); err != nil {
		return err
	}
	bound, err := tx.ExecContext(ctx, `INSERT INTO delegation_approvals (approval_id, delegation_id, hand_id, policy_version, step)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(delegation_id, step) DO NOTHING`,
		audit.Request.ApprovalID, binding.ID, binding.HandID, binding.PolicyVersion, binding.Step)
	if err := delegationUpdated(bound, err); err != nil {
		return fmt.Errorf("bind delegation approval: %w", err)
	}
	changed, err := tx.ExecContext(ctx, `UPDATE delegations SET status = ?, approval_id = ?, version = version + 1
		WHERE delegation_id = ? AND status = ? AND version = ? AND cancel_requested_at = 0`,
		delegation.StatusAwaitingApproval, audit.Request.ApprovalID, record.ID, record.Status, record.Version)
	if err := delegationUpdated(changed, err); err != nil {
		return fmt.Errorf("suspend delegation for approval: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delegation approval: %w", err)
	}
	record.Status, record.ApprovalID = delegation.StatusAwaitingApproval, audit.Request.ApprovalID
	record.ApprovalExpiresAt = delegationTime(audit.Request.ExpiresAt.UnixMilli())
	record.ApprovalState = delegation.ApprovalPending
	record.Version++
	s.publishDelegation(record)
	return nil
}

func delegationApprovalPending(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var status approval.Status
	err := tx.QueryRowContext(ctx, `SELECT status FROM approval_audits WHERE approval_id = ?`, id).Scan(&status)
	if err != nil {
		return false, fmt.Errorf("read delegation approval state: %w", err)
	}
	return status == approval.StatusPending, nil
}

func (s *Store) reconcilePendingDelegationApproval(ctx context.Context, tx *sql.Tx, record delegation.Record, now time.Time) (delegation.Record, error) {
	var status approval.Status
	switch {
	case !record.CancelRequestedAt.IsZero():
		status = approval.StatusCancelled
	case !record.ApprovalExpiresAt.IsZero() && !now.Before(record.ApprovalExpiresAt):
		status = approval.StatusExpired
	default:
		return delegation.Record{}, delegation.ErrStateChanged
	}
	transition, err := finishApprovalTx(ctx, tx, record.ApprovalID, status, approval.Resolution{ResolvedAt: now})
	if err != nil {
		return delegation.Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit pending delegation approval reconciliation: %w", err)
	}
	s.publishApprovalTransition(transition)
	return transition.delegation.record, nil
}

func delegationInvalidationSettled(ctx context.Context, tx *sql.Tx, approvalID string, status approval.Status) (bool, error) {
	var settled bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM approval_audits a
		JOIN delegation_approvals binding ON binding.approval_id = a.approval_id
		JOIN delegations d ON d.delegation_id = binding.delegation_id
		WHERE a.approval_id = ? AND (a.status = ? OR (a.status = ? AND d.status = ? AND d.cancel_requested_at <> 0)))`,
		approvalID, status, approval.StatusCancelled, delegation.StatusCancelled).Scan(&settled)
	if err != nil {
		return false, fmt.Errorf("check settled delegation approval: %w", err)
	}
	return settled, nil
}

func delegationApprovalReadSucceeded(ctx context.Context, tx *sql.Tx, record delegation.Record) (bool, error) {
	var completed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM security_decisions decision
		JOIN approval_audits approval ON approval.approval_id = decision.approval_id
		WHERE decision.approval_id = ? AND decision.approval_id <> '' AND decision.request_id = ?
		AND decision.conversation_id = ? AND decision.resource_name = approval.tool
		AND decision.action_kind = 'tool' AND decision.decision = 'succeeded')`,
		record.ApprovalID, record.ID, record.Parent.ConversationID).Scan(&completed)
	if err != nil {
		return false, fmt.Errorf("check delegation approval tool completion: %w", err)
	}
	return completed, nil
}

type delegationApprovalTransition struct {
	record  delegation.Record
	report  reports.Report
	created bool
}

func (s *Store) publishDelegationApproval(transition delegationApprovalTransition) {
	if transition.record.ID != "" {
		s.publishDelegation(transition.record)
	}
	if transition.created {
		s.publishConversationReport(transition.report)
	}
}

func finishDelegationApprovalTx(ctx context.Context, tx *sql.Tx, approvalID string, status approval.Status,
	resolution approval.Resolution) (delegationApprovalTransition, error) {
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT delegation_id FROM delegation_approvals WHERE approval_id = ?`, approvalID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return delegationApprovalTransition{}, nil
		}
		return delegationApprovalTransition{}, fmt.Errorf("find approved delegation: %w", err)
	}
	record, err := readDelegationTx(ctx, tx, id)
	if err != nil {
		return delegationApprovalTransition{}, err
	}
	if record.Status != delegation.StatusAwaitingApproval || record.ApprovalID != approvalID {
		return delegationApprovalTransition{}, delegation.ErrStateChanged
	}
	if status == approval.StatusResolved {
		if resolution.ApprovalID != approvalID || resolution.ConversationID != record.Parent.ConversationID {
			return delegationApprovalTransition{}, approval.ErrNotOwned
		}
		if resolution.Decision != protocol.FaceApprovalAllowOnce && resolution.Decision != protocol.FaceApprovalDenyOnce {
			return delegationApprovalTransition{}, delegation.ErrForbidden
		}
		switch resolution.Actor.Source {
		case "face":
			if err := verifyFaceDelegationApprover(ctx, tx, resolution.Actor); err != nil {
				return delegationApprovalTransition{}, err
			}
		case "repl":
			if resolution.Actor.ID != "repl" {
				return delegationApprovalTransition{}, approval.ErrNotOwned
			}
		default:
			return delegationApprovalTransition{}, approval.ErrNotOwned
		}
	}
	var outcome delegation.Outcome
	switch {
	case !record.CancelRequestedAt.IsZero():
		outcome = delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}
	case status == approval.StatusExpired:
		outcome = delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonApprovalExpired}
	case status == approval.StatusCancelled:
		outcome = delegation.Outcome{Status: delegation.StatusInterrupted, Reason: delegation.ReasonInterrupted}
	case resolution.Decision == protocol.FaceApprovalDenyOnce:
		outcome = delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonApprovalDenied}
	default:
		if err := verifyDelegationClaim(ctx, tx, record); err != nil {
			if !errors.Is(err, delegation.ErrForbidden) {
				return delegationApprovalTransition{}, err
			}
			outcome = delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonPermissionRevoked}
		}
	}
	if outcome.Status != "" {
		return finishAwaitingDelegation(ctx, tx, record, outcome, resolution.ResolvedAt)
	}
	changed, err := tx.ExecContext(ctx, `UPDATE delegations SET version = version + 1
		WHERE delegation_id = ? AND status = ? AND version = ? AND approval_id = ? AND cancel_requested_at = 0`,
		record.ID, record.Status, record.Version, approvalID)
	if err := delegationUpdated(changed, err); err != nil {
		return delegationApprovalTransition{}, fmt.Errorf("commit delegation approval decision: %w", err)
	}
	record.Version++
	return delegationApprovalTransition{record: record}, nil
}

func finishAwaitingDelegation(ctx context.Context, tx *sql.Tx, record delegation.Record, outcome delegation.Outcome,
	now time.Time) (delegationApprovalTransition, error) {
	committed, report, created, err := finishDelegationTx(ctx, tx, record, outcome, now)
	return delegationApprovalTransition{record: committed, report: report, created: created}, err
}

// ResumeDelegation 只为仍在等待指定已批准动作的委派重新占用执行槽。
func (s *Store) ResumeDelegation(ctx context.Context, id, approvalID string, version int64, now time.Time) (delegation.Record, error) {
	if id == "" || approvalID == "" || version < 1 || now.IsZero() {
		return delegation.Record{}, delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin delegation resume: %w", err)
	}
	defer tx.Rollback()
	record, err := readDelegationTx(ctx, tx, id)
	if err != nil {
		return delegation.Record{}, err
	}
	if record.Status != delegation.StatusAwaitingApproval || record.ApprovalID != approvalID ||
		record.Version != version || !record.CancelRequestedAt.IsZero() {
		return delegation.Record{}, delegation.ErrStateChanged
	}
	var expiresAt int64
	var actor approval.Actor
	err = tx.QueryRowContext(ctx, `SELECT a.expires_at, a.actor_id, a.actor_label, a.source FROM delegation_approvals d
		JOIN approval_audits a ON a.approval_id = d.approval_id
		WHERE d.approval_id = ? AND d.delegation_id = ? AND d.hand_id = ? AND a.conversation_id = ?
		AND a.request_id = ? AND a.principal_id = ? AND a.group_id = ? AND a.status = ? AND a.decision = ?`,
		approvalID, id, record.Grant.HandID, record.Parent.ConversationID, record.Parent.ChatID, record.Parent.PrincipalID,
		record.Parent.GroupID, approval.StatusResolved, protocol.FaceApprovalAllowOnce).Scan(&expiresAt, &actor.ID, &actor.Label, &actor.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return delegation.Record{}, delegation.ErrStateChanged
	}
	if err != nil {
		return delegation.Record{}, fmt.Errorf("verify resumed delegation approval: %w", err)
	}
	if now.UnixMilli() >= expiresAt {
		return s.finishDelegationResume(ctx, tx, record, delegation.ReasonApprovalExpired, now)
	}
	if actor.Source == "face" {
		if err := verifyFaceDelegationApprover(ctx, tx, actor); err != nil {
			if errors.Is(err, approval.ErrNotOwned) {
				return s.finishDelegationResume(ctx, tx, record, delegation.ReasonPermissionRevoked, now)
			}
			return delegation.Record{}, err
		}
	}
	if err := verifyDelegationClaim(ctx, tx, record); err != nil {
		if errors.Is(err, delegation.ErrForbidden) {
			return s.finishDelegationResume(ctx, tx, record, delegation.ReasonPermissionRevoked, now)
		}
		return delegation.Record{}, err
	}
	changed, err := tx.ExecContext(ctx, `UPDATE delegations SET status = ?, version = version + 1
		WHERE delegation_id = ? AND status = ? AND version = ? AND approval_id = ? AND cancel_requested_at = 0
		AND NOT EXISTS (SELECT 1 FROM delegations WHERE status = 'running' AND hand_id = ?)
		AND (SELECT COUNT(*) FROM delegations WHERE status = 'running') < ?`,
		delegation.StatusRunning, id, record.Status, version, approvalID, record.Grant.HandID, maxRunningDelegations)
	if err := delegationUpdated(changed, err); err != nil {
		return delegation.Record{}, fmt.Errorf("claim delegation after approval: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit delegation resume: %w", err)
	}
	record.Status = delegation.StatusRunning
	record.Version++
	s.publishDelegation(record)
	return record, nil
}

func (s *Store) finishDelegationResume(ctx context.Context, tx *sql.Tx, record delegation.Record,
	reason delegation.Reason, now time.Time) (delegation.Record, error) {
	transition, err := finishAwaitingDelegation(ctx, tx, record, delegation.Outcome{Status: delegation.StatusFailed, Reason: reason}, now)
	if err != nil {
		return delegation.Record{}, err
	}
	var report reports.Report
	var created bool
	if reason == delegation.ReasonApprovalExpired {
		report, created, err = insertApprovalReport(ctx, tx, delegationApprovalSource(record), reports.OutcomeExpired, now)
		if err != nil {
			return delegation.Record{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit expired or revoked delegation approval: %w", err)
	}
	s.publishDelegationApproval(transition)
	if created {
		s.publishConversationReport(report)
	}
	return transition.record, nil
}

func delegationApprovalSource(record delegation.Record) approvalReportSource {
	return approvalReportSource{approvalID: record.ApprovalID, conversationID: record.Parent.ConversationID,
		groupID: record.Parent.GroupID, requestID: record.Parent.ChatID}
}

func verifyFaceDelegationApprover(ctx context.Context, tx *sql.Tx, actor approval.Actor) error {
	id, err := strconv.ParseInt(actor.ID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != actor.ID || actor.Label == "" {
		return approval.ErrNotOwned
	}
	var encoded string
	err = tx.QueryRowContext(ctx, `SELECT scopes FROM face_tokens WHERE id = ? AND label = ?`, id, actor.Label).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return approval.ErrNotOwned
	}
	if err != nil {
		return fmt.Errorf("read Face delegation approver: %w", err)
	}
	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(encoded), &scopes); err != nil {
		return fmt.Errorf("decode Face delegation approver: %w", err)
	}
	_, canonical, err := encodeFaceScopes(scopes)
	if err != nil || canonical != encoded || !slices.Contains(scopes, protocol.FaceScopeApprove) ||
		!slices.Contains(scopes, protocol.FaceScopeSessionsRead) || !slices.Contains(scopes, protocol.FaceScopeTasksRead) {
		return approval.ErrNotOwned
	}
	return nil
}
