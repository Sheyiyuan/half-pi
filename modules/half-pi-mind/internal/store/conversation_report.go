package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

const selectConversationReport = `SELECT sequence, report_id, conversation_id, subject_kind, subject_id,
	report_kind, outcome, needs_action, evidence, created_at, finished_at FROM conversation_reports`
const conversationReportWatermarkQuery = `SELECT COALESCE(MAX(sequence), 0) FROM conversation_reports WHERE conversation_id = ?`

func validReportEvidenceID(id string) bool {
	return id != "" && len(id) <= 512 && utf8.ValidString(id) && !strings.ContainsFunc(id, unicode.IsControl)
}

func insertConversationReport(ctx context.Context, tx *sql.Tx, report reports.Report) (reports.Report, bool, error) {
	if err := validateConversationReport(report); err != nil {
		return reports.Report{}, false, err
	}
	id, err := protocol.NewMsgID()
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("generate report ID: %w", err)
	}
	if report.CreatedAt.IsZero() {
		report.CreatedAt = time.Now().UTC()
	}
	if report.Evidence == nil {
		report.Evidence = []reports.EvidenceRef{}
	}
	evidence, err := json.Marshal(report.Evidence)
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("encode report evidence: %w", err)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO conversation_reports (
		report_id, conversation_id, subject_kind, subject_id, report_kind, outcome, needs_action, evidence, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(subject_kind, subject_id, report_kind) DO NOTHING`,
		id, report.ConversationID, report.SubjectKind, report.SubjectID, report.ReportKind, report.Outcome, report.NeedsAction,
		string(evidence), millis(report.CreatedAt), millis(report.FinishedAt))
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("insert conversation report: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("count report insert: %w", err)
	}
	stored, err := scanConversationReport(tx.QueryRowContext(ctx, selectConversationReport+`
		WHERE subject_kind = ? AND subject_id = ? AND report_kind = ?`, report.SubjectKind, report.SubjectID, report.ReportKind))
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("read committed report candidate: %w", err)
	}
	if stored.ConversationID != report.ConversationID {
		return reports.Report{}, false, fmt.Errorf("report subject already belongs to another conversation")
	}
	return stored, changed == 1, nil
}

func validateConversationReport(report reports.Report) error {
	if report.ConversationID == "" || len(report.SubjectID) > 128 || !validReportEvidenceID(report.SubjectID) || report.FinishedAt.IsZero() {
		return fmt.Errorf("report conversation, subject and finished time are required")
	}
	switch report.SubjectKind {
	case reports.SubjectTask:
		if report.ReportKind != reports.KindTaskTerminal || !taskReportOutcome(report.Outcome) {
			return fmt.Errorf("invalid task report kind or outcome")
		}
	case reports.SubjectApproval:
		if report.ReportKind != reports.KindApprovalActionRequired || !report.NeedsAction ||
			(report.Outcome != reports.OutcomeExpired && report.Outcome != reports.OutcomeInterrupted) {
			return fmt.Errorf("invalid approval report kind or outcome")
		}
	case reports.SubjectDelegation:
		if report.ReportKind != reports.KindDelegationTerminal || !delegationReportOutcome(report.Outcome) {
			return fmt.Errorf("invalid delegation report kind or outcome")
		}
	case reports.SubjectRuleTrigger:
		if report.ReportKind != reports.KindRuleMatch || report.Outcome != reports.OutcomeFailed || !report.NeedsAction ||
			len(report.Evidence) != 1 || report.Evidence[0].Kind != reports.EvidenceTaskStatus {
			return fmt.Errorf("invalid rule match report")
		}
	case reports.SubjectWork:
		if report.ReportKind != reports.KindWorkTerminal || !work.Status(report.Outcome).Terminal() {
			return fmt.Errorf("invalid work report")
		}
	default:
		return fmt.Errorf("invalid report subject kind")
	}
	if len(report.Evidence) > 2 {
		return fmt.Errorf("too many report evidence references")
	}
	for _, ref := range report.Evidence {
		if !validReportEvidenceID(ref.ID) {
			return fmt.Errorf("invalid report evidence ID")
		}
		if report.SubjectKind == reports.SubjectTask && ref.ID == report.SubjectID &&
			(ref.Kind == reports.EvidenceTaskResult || ref.Kind == reports.EvidenceTaskLog) {
			continue
		}
		if report.SubjectKind == reports.SubjectApproval && (ref.Kind == reports.EvidenceChat || ref.Kind == reports.EvidenceRun) {
			continue
		}
		if report.SubjectKind == reports.SubjectDelegation &&
			(ref.Kind == reports.EvidenceRun || ref.Kind == reports.EvidenceTaskLog || ref.Kind == reports.EvidenceTaskResult || ref.Kind == reports.EvidenceTaskStatus) {
			continue
		}
		if (report.SubjectKind == reports.SubjectRuleTrigger || report.SubjectKind == reports.SubjectWork) && ref.Kind == reports.EvidenceTaskStatus {
			continue
		}
		return fmt.Errorf("invalid report evidence type")
	}
	return nil
}

func delegationReportOutcome(outcome reports.Outcome) bool {
	switch outcome {
	case reports.OutcomeSucceeded, reports.OutcomeFailed, reports.OutcomeCancelled, reports.OutcomeInterrupted:
		return true
	default:
		return false
	}
}

func taskReportOutcome(outcome reports.Outcome) bool {
	switch outcome {
	case reports.OutcomeSucceeded, reports.OutcomeFailed, reports.OutcomeCancelled,
		reports.OutcomeTimedOut, reports.OutcomeLost, reports.OutcomeStartNotAdmitted:
		return true
	default:
		return false
	}
}

// SubscribeConversationReports 注册已提交报告的有界通知订阅。
func (s *Store) SubscribeConversationReports(subscriber func(reports.Report)) func() {
	return s.reportChanges.Subscribe(subscriber)
}

func (s *Store) publishConversationReport(report reports.Report) {
	s.reportChanges.Publish(report)
}

// ConversationReportWatermark 返回指定会话已提交报告的持久序号上界。
func (s *Store) ConversationReportWatermark(ctx context.Context, conversationID string) (int64, error) {
	var watermark int64
	if err := s.db.QueryRowContext(ctx, conversationReportWatermarkQuery, conversationID).Scan(&watermark); err != nil {
		return 0, fmt.Errorf("read report watermark: %w", err)
	}
	return watermark, nil
}

// ChatReportCandidates 优先返回待处理事项，然后返回相关终态和最新可见报告。
func (s *Store) ChatReportCandidates(ctx context.Context, query reports.ChatQuery) (reports.Page, error) {
	const candidateLimit = reports.MaxModelContextReports * 4
	page := reports.Page{}
	if query.Watermark <= 0 || len(query.VisibleKinds) == 0 {
		return page, nil
	}
	mentioned := "|" + strings.Join(query.MentionedIDs, "|") + "|"
	rows, err := s.db.QueryContext(ctx, selectConversationReport+`
		WHERE conversation_id = ? AND sequence <= ?
		AND ((? AND subject_kind = 'task') OR (? AND subject_kind = 'approval'))
		ORDER BY needs_action DESC, (
			instr(?, '|' || report_id || '|') > 0 OR instr(?, '|' || subject_id || '|') > 0
			OR (? <> '' AND subject_kind = 'task' AND EXISTS (
				SELECT 1 FROM remote_tasks
				WHERE task_id = conversation_reports.subject_id AND session_id = conversation_reports.conversation_id AND hand_id = ?
			))
		) DESC, sequence DESC LIMIT ?`, query.ConversationID, query.Watermark,
		slices.Contains(query.VisibleKinds, reports.SubjectTask), slices.Contains(query.VisibleKinds, reports.SubjectApproval),
		mentioned, mentioned, query.ActiveHand, query.ActiveHand, candidateLimit+1)
	if err != nil {
		return reports.Page{}, fmt.Errorf("query Chat reports: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Reports) == candidateLimit {
			page.HasMore = true
			break
		}
		report, err := scanConversationReport(rows)
		if err != nil {
			return reports.Page{}, fmt.Errorf("read Chat report: %w", err)
		}
		page.Reports = append(page.Reports, report)
	}
	if err := rows.Err(); err != nil {
		return reports.Page{}, fmt.Errorf("iterate Chat reports: %w", err)
	}
	return page, nil
}

// ListConversationReports 按已授权主体过滤并使用稳定报告 ID 分页。
func (s *Store) ListConversationReports(ctx context.Context, query reports.Query) (reports.Page, error) {
	page := reports.Page{Reports: []reports.Report{}}
	if query.ConversationID == "" || query.Limit < 1 || query.Limit > 500 {
		return reports.Page{}, fmt.Errorf("invalid conversation report query")
	}
	if query.Before != "" && query.After != "" {
		return reports.Page{}, reports.ErrInvalidCursor
	}
	if len(query.VisibleKinds) == 0 && query.Before == "" && query.After == "" {
		return page, nil
	}
	const filter = ` WHERE conversation_id = ? AND
		((? AND subject_kind = 'task') OR (? AND subject_kind = 'approval')
		OR (? AND subject_kind = 'delegation' AND (? = '' OR EXISTS (
			SELECT 1 FROM delegations d JOIN sessions s ON s.id = d.conversation_id AND s.group_id = d.group_id
			WHERE d.delegation_id = conversation_reports.subject_id AND d.conversation_id = conversation_reports.conversation_id
			AND d.group_id = ?)) AND (? OR NOT EXISTS (
				SELECT 1 FROM delegations d WHERE d.delegation_id = conversation_reports.subject_id AND d.rule_origin <> ''))
			AND NOT EXISTS (SELECT 1 FROM delegations d WHERE d.delegation_id = conversation_reports.subject_id AND d.work_origin <> ''))
		OR (? AND subject_kind = 'rule_trigger' AND EXISTS (
			SELECT 1` + ruleTriggerScopeJoin + `
			WHERE rt.id = conversation_reports.subject_id AND rt.conversation_id = conversation_reports.conversation_id
			AND rt.group_id = ?)) OR (? AND subject_kind = 'work' AND EXISTS (
			SELECT 1 FROM works w JOIN sessions s ON s.id = w.conversation_id AND s.group_id = w.group_id
			WHERE w.work_id = conversation_reports.subject_id AND w.conversation_id = conversation_reports.conversation_id
			AND (? = '' OR w.group_id = ?))))`
	args := []any{query.ConversationID, slices.Contains(query.VisibleKinds, reports.SubjectTask),
		slices.Contains(query.VisibleKinds, reports.SubjectApproval), slices.Contains(query.VisibleKinds, reports.SubjectDelegation),
		query.DelegationGroupID, query.DelegationGroupID, query.IncludeRuleDelegations,
		slices.Contains(query.VisibleKinds, reports.SubjectRuleTrigger), query.RuleGroupID,
		slices.Contains(query.VisibleKinds, reports.SubjectWork), query.WorkGroupID, query.WorkGroupID}
	sqlQuery := selectConversationReport + filter
	anchor := query.Before
	comparison, ordering := " AND sequence < ?", " ORDER BY sequence DESC LIMIT ?"
	if query.After != "" {
		anchor, comparison, ordering = query.After, " AND sequence > ?", " ORDER BY sequence ASC LIMIT ?"
	}
	if anchor != "" {
		var sequence int64
		err := s.db.QueryRowContext(ctx, `SELECT sequence FROM conversation_reports`+filter+` AND report_id = ?`, append(args, anchor)...).Scan(&sequence)
		if errors.Is(err, sql.ErrNoRows) {
			return reports.Page{}, reports.ErrInvalidCursor
		}
		if err != nil {
			return reports.Page{}, fmt.Errorf("read conversation report cursor: %w", err)
		}
		sqlQuery += comparison
		args = append(args, sequence)
	}
	rows, err := s.db.QueryContext(ctx, sqlQuery+ordering, append(args, query.Limit+1)...)
	if err != nil {
		return reports.Page{}, fmt.Errorf("list conversation reports: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Reports) == query.Limit {
			page.HasMore = true
			break
		}
		report, err := scanConversationReport(rows)
		if err != nil {
			return reports.Page{}, fmt.Errorf("scan conversation report: %w", err)
		}
		page.Reports = append(page.Reports, report)
	}
	if err := rows.Err(); err != nil {
		return reports.Page{}, fmt.Errorf("read conversation reports: %w", err)
	}
	if query.After == "" {
		slices.Reverse(page.Reports)
	}
	return page, nil
}

func scanConversationReport(row scanner) (reports.Report, error) {
	var report reports.Report
	var evidence string
	var createdAt, finishedAt int64
	if err := row.Scan(&report.Sequence, &report.ReportID, &report.ConversationID, &report.SubjectKind, &report.SubjectID,
		&report.ReportKind, &report.Outcome, &report.NeedsAction, &evidence, &createdAt, &finishedAt); err != nil {
		return reports.Report{}, err
	}
	if err := json.Unmarshal([]byte(evidence), &report.Evidence); err != nil {
		return reports.Report{}, fmt.Errorf("decode report evidence: %w", err)
	}
	report.CreatedAt, report.FinishedAt = time.UnixMilli(createdAt).UTC(), time.UnixMilli(finishedAt).UTC()
	return report, nil
}

// GetConversationReport 查找属于指定会话的报告，供模型历史重新核对证据权限。
func (s *Store) GetConversationReport(ctx context.Context, conversationID, reportID string) (reports.Report, error) {
	report, err := scanConversationReport(s.db.QueryRowContext(ctx, selectConversationReport+
		` WHERE conversation_id = ? AND report_id = ?`, conversationID, reportID))
	if err != nil {
		return reports.Report{}, fmt.Errorf("read conversation report: %w", err)
	}
	return report, nil
}
