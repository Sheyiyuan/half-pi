package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

// ExplicitRuleAnalysisReports 在 Chat 接纳水位内查询用户明确关联的分析报告。
func (s *Store) ExplicitRuleAnalysisReports(ctx context.Context, conversationID, groupID string, watermark int64, ids []string) ([]reports.Report, error) {
	if watermark <= 0 || len(ids) == 0 {
		return nil, nil
	}
	ids = ids[:min(len(ids), reports.MaxModelContextReports*2)]
	args := []any{conversationID, watermark, groupID}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, selectConversationReport+`
		WHERE conversation_id = ? AND sequence <= ? AND subject_kind = 'delegation' AND report_kind = 'delegation_terminal'
		AND EXISTS (SELECT 1 FROM delegations d
			JOIN sessions s ON s.id = d.conversation_id AND s.group_id = d.group_id
			WHERE d.group_id = ? AND d.conversation_id = conversation_reports.conversation_id
			AND d.delegation_id = conversation_reports.subject_id AND d.report_id = conversation_reports.report_id
			AND d.rule_origin <> '')
		AND report_id IN (`+strings.Repeat("?,", len(ids)-1)+`?) ORDER BY sequence DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("query explicit rule analysis reports: %w", err)
	}
	defer rows.Close()
	var result []reports.Report
	for rows.Next() {
		report, err := scanConversationReport(rows)
		if err != nil {
			return nil, fmt.Errorf("read explicit rule analysis report: %w", err)
		}
		result = append(result, report)
	}
	return result, rows.Err()
}

// RuleAnalysisConclusion 保存已核对持久授权的结论以及必须实时复核的设备绑定。
type RuleAnalysisConclusion struct {
	Summary                                       string
	NeedsAction                                   bool
	HandID, Tool, WorkspaceDigest, ContractDigest string
}

// ReadRuleAnalysisConclusion 以实际读取的证据复核结论，当前权限不足时仅保留报告状态。
func (s *Store) ReadRuleAnalysisConclusion(ctx context.Context, report reports.Report, groupID string, transparent bool, now time.Time) (*RuleAnalysisConclusion, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin rule analysis conclusion check: %w", err)
	}
	defer tx.Rollback()
	record, err := scanDelegation(tx.QueryRowContext(ctx, selectDelegation+faceDelegationOwnership+`
		AND delegation_id = ? AND report_id = ? AND rule_origin <> ''`, report.ConversationID, groupID, report.SubjectID, report.ReportID))
	if errors.Is(err, delegation.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if record.RuleOrigin == nil || !record.Status.Terminal() || record.Result == nil ||
		len(record.Grant.TaskIDs) != 1 || len(record.Result.ReadEvidence) == 0 {
		return nil, nil
	}
	if err := verifyRuleDelegation(ctx, tx, record, now); err != nil {
		if errors.Is(err, delegation.ErrForbidden) {
			return nil, nil
		}
		return nil, err
	}
	task, err := ruleAnalysisEvidenceTask(ctx, tx, record)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !task.ConfirmedTerminal() || task.WorkspaceDigest != "" && task.WorkspaceDigest != record.Grant.WorkspaceDigest ||
		(task.WorkspaceDigest == "") != (task.ContractDigest == "") {
		return nil, nil
	}
	for _, ref := range record.Result.ReadEvidence {
		if ref.TaskID != task.TaskID || !validDelegationResultRef(ref) {
			return nil, nil
		}
		switch ref.Kind {
		case delegation.EvidenceStatus:
		case delegation.EvidenceResult:
			if !transparent || !record.RuleOrigin.AllowResult || task.DetailMode != protocol.FaceDetailModeTransparent ||
				record.DetailMode != protocol.FaceDetailModeTransparent || !isDelegationDigest(task.ContractDigest) {
				return nil, nil
			}
		default:
			return nil, nil
		}
	}
	return &RuleAnalysisConclusion{
		Summary: record.Result.Summary, NeedsAction: record.Result.NeedsUser,
		HandID: task.HandID, Tool: task.Tool, WorkspaceDigest: record.Grant.WorkspaceDigest, ContractDigest: task.ContractDigest,
	}, nil
}

func ruleAnalysisEvidenceTask(ctx context.Context, tx *sql.Tx, record delegation.Record) (remoteexec.Task, error) {
	origin := record.RuleOrigin
	return scanRemoteTask(tx.QueryRowContext(ctx, remoteTaskSelect+`
		WHERE task_id = ? AND session_id = ? AND hand_id = ? AND status = 'failed' AND terminal_source = 'hand'
		AND EXISTS (SELECT 1 FROM rule_triggers rt JOIN conversation_reports r ON r.report_id = rt.source_report_id
			AND r.conversation_id = rt.conversation_id AND r.subject_kind = 'task' AND r.subject_id = rt.task_id
			AND r.report_kind = 'task_terminal' AND r.outcome = 'failed' AND r.finished_at = remote_tasks.finished_at
			WHERE rt.id = ? AND rt.rule_id = ? AND rt.rule_revision = ? AND rt.source_report_id = ?
			AND rt.task_id = remote_tasks.task_id AND rt.conversation_id = remote_tasks.session_id
			AND rt.group_id = ? AND rt.hand_id = remote_tasks.hand_id)`,
		record.Grant.TaskIDs[0], record.Parent.ConversationID, record.Grant.HandID,
		origin.TriggerID, origin.RuleID, origin.RuleRevision, origin.SourceReportID, record.Parent.GroupID))
}
