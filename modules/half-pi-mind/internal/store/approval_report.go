package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

const approvalRecoveryBatch = 64

// RecoverApprovals 将遗留审批标记为 cancelled 并保存进程中断报告。
func (s *Store) RecoverApprovals(now time.Time) (int, error) {
	var total int
	for {
		count, err := s.recoverApprovalBatch(now)
		total += count
		if err != nil || count < approvalRecoveryBatch {
			return total, err
		}
	}
}

func (s *Store) recoverApprovalBatch(now time.Time) (int, error) {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin approval recovery: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `UPDATE approval_audits
		SET status = ?, resolution_reason = ?, resolved_at = ?
		WHERE approval_id IN (SELECT approval_id FROM approval_audits WHERE status = ?
			ORDER BY approval_id LIMIT ?)
		RETURNING approval_id, conversation_id, group_id, request_id, run_id`,
		approval.StatusCancelled, approval.CancellationProcessInterrupted, now.UnixMilli(),
		approval.StatusPending, approvalRecoveryBatch)
	if err != nil {
		return 0, fmt.Errorf("recover approval audits: %w", err)
	}
	defer rows.Close()
	sources := make([]approvalReportSource, 0, approvalRecoveryBatch)
	for rows.Next() {
		var source approvalReportSource
		if err := source.scan(rows); err != nil {
			return 0, fmt.Errorf("scan recovered approval: %w", err)
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read recovered approvals: %w", err)
	}
	committed := make([]reports.Report, 0, len(sources))
	delegations := make([]delegationApprovalTransition, 0, len(sources))
	for _, source := range sources {
		transition, err := finishDelegationApprovalTx(ctx, tx, source.approvalID, approval.StatusCancelled,
			approval.Resolution{ResolvedAt: now, CancellationCause: approval.CancellationProcessInterrupted})
		if err != nil {
			return 0, err
		}
		if transition.record.ID != "" {
			delegations = append(delegations, transition)
		}
		if transition.record.Status == delegation.StatusCancelled {
			continue
		}
		report, created, err := insertApprovalReport(ctx, tx, source, reports.OutcomeInterrupted, now)
		if err != nil {
			return 0, err
		}
		if created {
			committed = append(committed, report)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit approval recovery: %w", err)
	}
	for _, transition := range delegations {
		s.publishDelegationApproval(transition)
	}
	for _, report := range committed {
		s.publishConversationReport(report)
	}
	return len(sources), nil
}

type approvalReportSource struct {
	approvalID     string
	conversationID string
	groupID        string
	requestID      string
	runID          string
}

func (a *approvalReportSource) scan(row approvalScanner) error {
	return row.Scan(&a.approvalID, &a.conversationID, &a.groupID, &a.requestID, &a.runID)
}

func insertApprovalReport(ctx context.Context, tx *sql.Tx, source approvalReportSource, outcome reports.Outcome, finishedAt time.Time) (reports.Report, bool, error) {
	var conversationExists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sessions WHERE id = ? AND (? = '' OR group_id = ?)
	)`, source.conversationID, source.groupID, source.groupID).Scan(&conversationExists)
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("verify approval report conversation: %w", err)
	}
	if !conversationExists {
		return reports.Report{}, false, nil
	}
	var evidence []reports.EvidenceRef
	if validApprovalEvidenceID(source.requestID) {
		evidence = append(evidence, reports.EvidenceRef{Kind: reports.EvidenceChat, ID: source.requestID})
	}
	if validApprovalEvidenceID(source.runID) {
		evidence = append(evidence, reports.EvidenceRef{Kind: reports.EvidenceRun, ID: source.runID})
	}
	return insertConversationReport(ctx, tx, reports.Report{
		ConversationID: source.conversationID,
		SubjectKind:    reports.SubjectApproval,
		SubjectID:      source.approvalID,
		ReportKind:     reports.KindApprovalActionRequired,
		Outcome:        outcome,
		NeedsAction:    true,
		Evidence:       evidence,
		FinishedAt:     finishedAt,
	})
}

func validApprovalEvidenceID(id string) bool {
	return id != "" && len(id) <= 256 && utf8.ValidString(id) && strings.IndexFunc(id, unicode.IsControl) < 0
}
