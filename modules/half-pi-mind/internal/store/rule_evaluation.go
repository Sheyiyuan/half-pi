package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

const ruleTriggersSchema = `CREATE TABLE IF NOT EXISTS rule_triggers (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	rule_id TEXT NOT NULL REFERENCES rule_configs(id),
	rule_revision INTEGER NOT NULL,
	source_report_id TEXT NOT NULL REFERENCES conversation_reports(report_id) ON DELETE CASCADE,
	task_id TEXT NOT NULL,
	conversation_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	group_id TEXT NOT NULL,
	hand_id TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	UNIQUE(rule_id, source_report_id)
)`

const ruleTriggerScopeJoin = ` FROM rule_triggers rt
	JOIN sessions s ON s.id = rt.conversation_id AND s.group_id = rt.group_id
	JOIN remote_tasks t ON t.task_id = rt.task_id AND t.session_id = rt.conversation_id AND t.hand_id = rt.hand_id`

// GetRuleTrigger 读取仍属于原会话组和来源任务的触发记录。
func (s *Store) GetRuleTrigger(ctx context.Context, id string) (rules.Trigger, error) {
	var trigger rules.Trigger
	var createdAt int64
	if err := s.db.QueryRowContext(ctx, `SELECT rt.sequence, rt.id, rt.rule_id, rt.rule_revision, rt.source_report_id,
		rt.task_id, rt.conversation_id, rt.group_id, rt.hand_id, rt.created_at`+ruleTriggerScopeJoin+` WHERE rt.id = ?`, id).
		Scan(&trigger.Sequence, &trigger.ID, &trigger.RuleID, &trigger.RuleRevision, &trigger.SourceReportID,
			&trigger.TaskID, &trigger.ConversationID, &trigger.GroupID, &trigger.HandID, &createdAt); err != nil {
		return rules.Trigger{}, fmt.Errorf("read rule trigger: %w", err)
	}
	trigger.CreatedAt = time.UnixMilli(createdAt).UTC()
	return trigger, nil
}

type ruleSource struct {
	sequence   int64
	reportID   string
	taskID     string
	finishedAt int64
	eligible   bool
}

// EvaluateRule 原子推进一批已提交的任务报告。返回处理的来源报告数，包括不匹配项。
func (s *Store) EvaluateRule(ctx context.Context, now time.Time, limit int) (int, error) {
	if now.IsZero() || limit < 1 || limit > rules.EvaluationBatch {
		return 0, fmt.Errorf("invalid rule evaluation window or batch size")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin rule evaluation: %w", err)
	}
	defer tx.Rollback()
	rule, err := scanRule(tx.QueryRowContext(ctx, ruleConfigSelect+` WHERE enabled = 1 AND expires_at > ?`, millis(now)))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read rule for evaluation: %w", err)
	}
	sources, err := listRuleSources(ctx, tx, rule, limit)
	if err != nil || len(sources) == 0 {
		return 0, err
	}
	permissionErr := verifyRulePrincipal(ctx, tx, rule.PrincipalID)
	if permissionErr != nil && !errors.Is(permissionErr, rules.ErrForbidden) {
		return 0, permissionErr
	}
	var notifications []reports.Report
	for _, source := range sources {
		if permissionErr != nil || !source.eligible || !slices.Contains(rule.TaskIDs, source.taskID) {
			continue
		}
		report, created, err := insertRuleTrigger(ctx, tx, rule.Rule, source, now)
		if err != nil {
			return 0, err
		}
		if created {
			notifications = append(notifications, report)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rule_configs SET cursor = ? WHERE id = ? AND revision = ?`,
		sources[len(sources)-1].sequence, rule.ID, rule.Revision); err != nil {
		return 0, fmt.Errorf("advance rule cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit rule evaluation: %w", err)
	}
	for _, report := range notifications {
		s.publishConversationReport(report)
	}
	return len(sources), nil
}

func listRuleSources(ctx context.Context, tx *sql.Tx, rule storedRule, limit int) ([]ruleSource, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.sequence, r.report_id, r.subject_id, r.finished_at,
		(r.outcome = ? AND r.created_at >= ? AND r.created_at < ? AND s.id IS NOT NULL AND t.task_id IS NOT NULL)
		FROM conversation_reports r
		LEFT JOIN sessions s ON s.id = r.conversation_id AND s.group_id = ?
		LEFT JOIN remote_tasks t ON t.task_id = r.subject_id AND t.session_id = r.conversation_id AND t.hand_id = ?
			AND t.status = ? AND t.terminal_source = ? AND t.finished_at = r.finished_at
		WHERE r.conversation_id = ? AND r.sequence > ? AND r.subject_kind = 'task' AND r.report_kind = 'task_terminal'
		ORDER BY r.sequence LIMIT ?`, reports.OutcomeFailed, millis(rule.EnabledAt), millis(rule.ExpiresAt), rule.GroupID,
		rule.HandID, protocol.TaskFailed, remoteexec.TaskObservationHand, rule.ConversationID, rule.Cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("query rule source reports: %w", err)
	}
	defer rows.Close()
	var sources []ruleSource
	for rows.Next() {
		var source ruleSource
		if err := rows.Scan(&source.sequence, &source.reportID, &source.taskID, &source.finishedAt, &source.eligible); err != nil {
			return nil, fmt.Errorf("read rule source report: %w", err)
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rule source reports: %w", err)
	}
	return sources, nil
}

func insertRuleTrigger(ctx context.Context, tx *sql.Tx, rule rules.Rule, source ruleSource, now time.Time) (reports.Report, bool, error) {
	id, err := protocol.NewMsgID()
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("generate rule trigger ID: %w", err)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO rule_triggers (
		id, rule_id, rule_revision, source_report_id, task_id, conversation_id, group_id, hand_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(rule_id, source_report_id) DO NOTHING`, id, rule.ID, rule.Revision,
		source.reportID, source.taskID, rule.ConversationID, rule.GroupID, rule.HandID, millis(now))
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("insert rule trigger: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return reports.Report{}, false, fmt.Errorf("count inserted rule triggers: %w", err)
	}
	if count == 0 {
		return reports.Report{}, false, nil
	}
	return insertConversationReport(ctx, tx, reports.Report{
		ConversationID: rule.ConversationID,
		SubjectKind:    reports.SubjectRuleTrigger,
		SubjectID:      id,
		ReportKind:     reports.KindRuleMatch,
		Outcome:        reports.OutcomeFailed,
		NeedsAction:    true,
		Evidence:       []reports.EvidenceRef{{Kind: reports.EvidenceTaskStatus, ID: source.taskID}},
		CreatedAt:      now,
		FinishedAt:     time.UnixMilli(source.finishedAt).UTC(),
	})
}
