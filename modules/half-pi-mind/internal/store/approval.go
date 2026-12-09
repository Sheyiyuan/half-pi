package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

const (
	maxApprovalActorIDBytes     = 128
	maxApprovalActorLabelBytes  = 64
	maxApprovalActorSourceBytes = 32
)

// CreateApproval 创建不含原始参数的待审批审计记录。
func (s *Store) CreateApproval(record approval.AuditRecord) error {
	request := record.Request
	if request.ApprovalID == "" || request.ConversationID == "" || request.Tool == "" ||
		request.Reason == "" || request.ArgsDigest == "" || record.CreatedAt.IsZero() || request.ExpiresAt.IsZero() ||
		len(request.Reason) > protocol.MaxFaceApprovalReasonBytes || record.Status != approval.StatusPending {
		return fmt.Errorf("approval audit fields are required")
	}
	ctx := context.Background()
	if record.Delegation != (approval.DelegationBinding{}) || request.Delegation != nil {
		return s.createDelegationApproval(ctx, record)
	}
	return insertApproval(ctx, s.db, record)
}

func insertApproval(ctx context.Context, writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, record approval.AuditRecord) error {
	request := record.Request
	_, err := writer.ExecContext(ctx, `INSERT INTO approval_audits
		(approval_id, conversation_id, request_id, run_id, target_node, trace_id, span_id, parent_span_id,
		 group_id, principal_id, lifecycle_source, node_id, tool, reason, args_digest, status, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		request.ApprovalID, request.ConversationID, request.RequestID, request.RunID, request.TargetNode,
		record.Meta.TraceID, record.Meta.SpanID, record.Meta.ParentSpanID, record.Meta.GroupID,
		record.Meta.PrincipalID, record.Meta.Source, record.Meta.NodeID,
		request.Tool, request.Reason, request.ArgsDigest, approval.StatusPending,
		record.CreatedAt.UnixMilli(), request.ExpiresAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("create approval audit: %w", err)
	}
	return nil
}

// FinishApproval 原子保存审批的首个终态。
func (s *Store) FinishApproval(approvalID string, status approval.Status, resolution approval.Resolution) error {
	if approvalID == "" || !terminalApprovalStatus(status) || resolution.ResolvedAt.IsZero() {
		return fmt.Errorf("terminal approval audit fields are required")
	}
	if status == approval.StatusResolved && (resolution.Decision == "" || resolution.Actor.ID == "" || resolution.Actor.Source == "") {
		return fmt.Errorf("resolved approval decision and actor are required")
	}
	if status == approval.StatusResolved && !validApprovalDecision(resolution.Decision) {
		return fmt.Errorf("invalid resolved approval decision %q", resolution.Decision)
	}
	if len(resolution.Actor.ID) > maxApprovalActorIDBytes || len(resolution.Actor.Label) > maxApprovalActorLabelBytes ||
		len(resolution.Actor.Source) > maxApprovalActorSourceBytes || len(resolution.Reason) > protocol.MaxFaceApprovalReasonBytes {
		return fmt.Errorf("terminal approval audit fields exceed size limits")
	}
	if status != approval.StatusResolved && (resolution.Decision != "" || resolution.Actor.ID != "" || resolution.Actor.Label != "" || resolution.Actor.Source != "") {
		return fmt.Errorf("non-resolved approval must not include a decision or actor")
	}
	if resolution.CancellationCause != "" &&
		(status != approval.StatusCancelled || resolution.CancellationCause != approval.CancellationProcessInterrupted || resolution.Reason != "") {
		return fmt.Errorf("invalid approval cancellation cause")
	}
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin approval finish: %w", err)
	}
	defer tx.Rollback()
	transition, err := finishApprovalTx(ctx, tx, approvalID, status, resolution)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit approval finish: %w", err)
	}
	s.publishApprovalTransition(transition)
	return nil
}

type approvalTransition struct {
	delegation delegationApprovalTransition
	report     reports.Report
	created    bool
}

func (s *Store) publishApprovalTransition(transition approvalTransition) {
	s.publishDelegationApproval(transition.delegation)
	if transition.created {
		s.publishConversationReport(transition.report)
	}
}

func finishApprovalTx(ctx context.Context, tx *sql.Tx, approvalID string, status approval.Status, resolution approval.Resolution) (approvalTransition, error) {
	reason := resolution.Reason
	var outcome reports.Outcome
	if status == approval.StatusExpired {
		outcome = reports.OutcomeExpired
	}
	if resolution.CancellationCause != "" {
		reason = string(resolution.CancellationCause)
		outcome = reports.OutcomeInterrupted
	}
	var source approvalReportSource
	err := source.scan(tx.QueryRowContext(ctx, `UPDATE approval_audits SET
		status = ?, decision = ?, actor_id = ?, actor_label = ?, source = ?, resolution_reason = ?, resolved_at = ?
		WHERE approval_id = ? AND status = ?
		RETURNING approval_id, conversation_id, group_id, request_id, run_id`,
		status, resolution.Decision, resolution.Actor.ID, resolution.Actor.Label,
		resolution.Actor.Source, reason, resolution.ResolvedAt.UnixMilli(),
		approvalID, approval.StatusPending))
	if err == sql.ErrNoRows {
		if status != approval.StatusResolved {
			settled, err := delegationInvalidationSettled(ctx, tx, approvalID, status)
			if err != nil || settled {
				return approvalTransition{}, err
			}
		}
		return approvalTransition{}, fmt.Errorf("approval audit %q is not pending", approvalID)
	}
	if err != nil {
		return approvalTransition{}, fmt.Errorf("finish approval audit: %w", err)
	}
	transition, err := finishDelegationApprovalTx(ctx, tx, approvalID, status, resolution)
	if err != nil {
		return approvalTransition{}, err
	}
	switch transition.record.Status {
	case delegation.StatusCancelled:
		outcome = ""
	case delegation.StatusInterrupted:
		outcome = reports.OutcomeInterrupted
	}
	result := approvalTransition{delegation: transition}
	if outcome != "" {
		result.report, result.created, err = insertApprovalReport(ctx, tx, source, outcome, resolution.ResolvedAt)
		if err != nil {
			return approvalTransition{}, err
		}
	}
	return result, nil
}

// LookupApproval 返回指定审批审计记录。
func (s *Store) LookupApproval(approvalID string) (approval.AuditRecord, bool, error) {
	row := s.db.QueryRow(`SELECT a.approval_id, conversation_id, request_id, run_id, target_node,
		trace_id, span_id, parent_span_id, group_id, principal_id, lifecycle_source, node_id,
		tool, reason, args_digest,
		status, decision, actor_id, actor_label, source, resolution_reason, created_at, expires_at, resolved_at,
		COALESCE(d.delegation_id, ''), COALESCE(d.hand_id, ''), COALESCE(d.policy_version, ''), COALESCE(d.step, 0)
		FROM approval_audits a LEFT JOIN delegation_approvals d ON d.approval_id = a.approval_id WHERE a.approval_id = ?`, approvalID)
	record, err := scanApproval(row)
	if err == sql.ErrNoRows {
		return approval.AuditRecord{}, false, nil
	}
	if err != nil {
		return approval.AuditRecord{}, false, err
	}
	return record, true, nil
}

type approvalScanner interface{ Scan(...any) error }

func scanApproval(row approvalScanner) (approval.AuditRecord, error) {
	var (
		record                                     approval.AuditRecord
		approvalID, conversationID                 string
		requestID, runID, targetNode, tool, reason string
		traceID, spanID, parentSpanID              string
		groupID, principalID, nodeID               string
		lifecycleSource                            string
		argsDigest, status, decision               string
		actorID, actorLabel, source                string
		resolutionReason                           string
		createdAt, expiresAt, resolvedAt           int64
	)
	if err := row.Scan(
		&approvalID, &conversationID, &requestID, &runID, &targetNode,
		&traceID, &spanID, &parentSpanID, &groupID, &principalID, &lifecycleSource, &nodeID,
		&tool, &reason, &argsDigest,
		&status, &decision, &actorID, &actorLabel, &source, &resolutionReason,
		&createdAt, &expiresAt, &resolvedAt, &record.Delegation.ID, &record.Delegation.HandID, &record.Delegation.PolicyVersion, &record.Delegation.Step,
	); err != nil {
		return approval.AuditRecord{}, err
	}
	record.Request = protocol.ApprovalRequest{
		ApprovalID: approvalID, ConversationID: conversationID, RequestID: requestID,
		RunID: runID, TargetNode: targetNode, Tool: tool, Reason: reason, ArgsDigest: argsDigest,
		ExpiresAt: time.UnixMilli(expiresAt).UTC(),
	}
	record.Meta.SchemaVersion = 1
	record.Meta.TraceID, record.Meta.SpanID, record.Meta.ParentSpanID = traceID, spanID, parentSpanID
	record.Meta.RequestID, record.Meta.ConversationID, record.Meta.GroupID = requestID, conversationID, groupID
	record.Meta.PrincipalID, record.Meta.Source, record.Meta.NodeID = principalID, lifecycleSource, nodeID
	record.Status = approval.Status(status)
	record.Decision = protocol.FaceApprovalDecision(decision)
	record.Actor = approval.Actor{ID: actorID, Label: actorLabel, Source: source}
	record.ResolutionReason = resolutionReason
	record.CreatedAt = time.UnixMilli(createdAt).UTC()
	if resolvedAt > 0 {
		record.ResolvedAt = time.UnixMilli(resolvedAt).UTC()
	}
	if binding := record.Delegation; binding.ID != "" {
		record.Request.Delegation = &protocol.DelegationApprovalBinding{
			DelegationID: binding.ID, HandID: binding.HandID, Step: binding.Step, PolicyVersion: binding.PolicyVersion,
		}
	}
	return record, nil
}

func terminalApprovalStatus(status approval.Status) bool {
	switch status {
	case approval.StatusResolved, approval.StatusExpired, approval.StatusCancelled:
		return true
	default:
		return false
	}
}

func validApprovalDecision(decision protocol.FaceApprovalDecision) bool {
	switch decision {
	case protocol.FaceApprovalAllowOnce, protocol.FaceApprovalDenyOnce,
		protocol.FaceApprovalAllowSession, protocol.FaceApprovalDenySession:
		return true
	default:
		return false
	}
}
