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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

const analysisInterval = 15 * time.Minute
const analysisDailyLimit = 4

type analysisSource struct {
	sequence              int64
	trigger, report, task string
	valid, resultEligible bool
}

// EvaluateRuleAnalysis 在同一事务消费规则触发、预留额度并提交只读委派与审计。
func (s *Store) EvaluateRuleAnalysis(ctx context.Context, now time.Time, limit int) (int, error) {
	if now.IsZero() || limit < 1 || limit > rules.EvaluationBatch {
		return 0, rules.ErrAnalysisInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin rule analysis evaluation: %w", err)
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM rule_configs WHERE enabled = 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read active rule for analysis: %w", err)
	}
	b, err := readAnalysisBinding(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !b.Enabled {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read analysis grant: %w", err)
	}
	permissionErr := verifyCurrentAnalysis(ctx, tx, b, now)
	if permissionErr != nil && !errors.Is(permissionErr, rules.ErrAnalysisForbidden) {
		return 0, permissionErr
	}
	sources, err := listAnalysisSources(ctx, tx, b, limit)
	if err != nil || len(sources) == 0 {
		return 0, err
	}
	var notifications []delegation.Record
	for _, source := range sources {
		disposition := "permission_revoked"
		var record delegation.Record
		if permissionErr == nil {
			record, disposition, err = admitRuleAnalysis(ctx, tx, b, source, now)
			if err != nil {
				return 0, err
			}
		}
		var delegationID any
		if record.ID != "" {
			delegationID = record.ID
			notifications = append(notifications, record)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rule_analysis_runs
			(trigger_id, rule_id, delegation_id, disposition, admitted_at) VALUES (?, ?, ?, ?, ?)`,
			source.trigger, b.RuleID, delegationID, disposition, millis(now)); err != nil {
			return 0, fmt.Errorf("store rule analysis disposition: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rule_analysis_grants SET cursor = ? WHERE rule_id = ? AND revision = ?`,
		sources[len(sources)-1].sequence, b.RuleID, b.Revision); err != nil {
		return 0, fmt.Errorf("advance analysis cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit rule analysis evaluation: %w", err)
	}
	for _, record := range notifications {
		s.publishDelegation(record)
	}
	return len(sources), nil
}

func listAnalysisSources(ctx context.Context, tx *sql.Tx, b analysisBinding, limit int) ([]analysisSource, error) {
	rows, err := tx.QueryContext(ctx, `SELECT rt.sequence, rt.id, rt.source_report_id, rt.task_id,
		t.task_id IS NOT NULL AND r.report_id IS NOT NULL AND rt.created_at < ?,
		COALESCE(t.detail_mode = ? AND t.workspace_digest = ? AND t.contract_digest <> '', 0)
		FROM rule_triggers rt
		LEFT JOIN remote_tasks t ON t.task_id = rt.task_id AND t.session_id = rt.conversation_id
			AND t.hand_id = rt.hand_id AND t.status = ? AND t.terminal_source = ?
		LEFT JOIN conversation_reports r ON r.report_id = rt.source_report_id AND r.conversation_id = rt.conversation_id
			AND r.subject_id = rt.task_id AND r.subject_kind = 'task' AND r.report_kind = 'task_terminal'
			AND r.outcome = 'failed' AND r.finished_at = t.finished_at
		WHERE rt.rule_id = ? AND rt.rule_revision = ? AND rt.conversation_id = ? AND rt.group_id = ? AND rt.hand_id = ?
			AND rt.sequence > ? AND NOT EXISTS (SELECT 1 FROM rule_analysis_runs a WHERE a.trigger_id = rt.id)
		ORDER BY rt.sequence LIMIT ?`, millis(b.ExpiresAt), protocol.FaceDetailModeTransparent, b.workspace, protocol.TaskFailed,
		remoteexec.TaskObservationHand, b.RuleID, b.ruleRevision, b.conversation, b.group, b.hand, b.cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("query rule analysis sources: %w", err)
	}
	defer rows.Close()
	var sources []analysisSource
	for rows.Next() {
		var source analysisSource
		if err := rows.Scan(&source.sequence, &source.trigger, &source.report, &source.task, &source.valid, &source.resultEligible); err != nil {
			return nil, fmt.Errorf("read rule analysis source: %w", err)
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rule analysis sources: %w", err)
	}
	return sources, nil
}

func admitRuleAnalysis(ctx context.Context, tx *sql.Tx, b analysisBinding, source analysisSource, now time.Time) (delegation.Record, string, error) {
	if !source.valid {
		return delegation.Record{}, "source_unavailable", nil
	}
	disposition, err := ruleAnalysisCapacity(ctx, tx, b, now)
	if err != nil || disposition != "" {
		return delegation.Record{}, disposition, err
	}
	origin := &delegation.RuleOrigin{RuleID: b.RuleID, TriggerID: source.trigger, SourceReportID: source.report,
		RuleRevision: b.ruleRevision, GrantRevision: b.Revision, AllowResult: b.AllowResult && source.resultEligible}
	detail := protocol.FaceDetailModeSummary
	if origin.AllowResult {
		detail = protocol.FaceDetailModeTransparent
	}
	meta := lifecycle.NewMeta(lifecycle.SourceMind).WithRequest(source.trigger).
		WithConversation(b.conversation).WithGroup(b.group).WithPrincipal(b.principal)
	input := delegation.Admission{
		Parent: delegation.Parent{ConversationID: b.conversation, GroupID: b.group, PrincipalID: b.principal, CallSeq: 1},
		Grant:  delegation.Grant{HandID: b.hand, WorkspaceDigest: b.workspace, TaskIDs: []string{source.task}},
		Request: delegation.Request{Brief: "分析本次规则触发所关联的失败任务。只使用已授权的证据，说明已观察事实和未知原因。",
			Budget: delegation.Budget{ModelRequests: 4, EvidenceReads: 8, TimeoutMS: 90000, Tokens: 24000}},
		IntentDigest: lifecycle.HashString(source.trigger), CatalogVersion: delegation.RuleWorkerCatalogVersion(origin.AllowResult),
		DetailMode: detail, Meta: meta,
	}
	queued, err := insertQueuedDelegation(ctx, tx, input, origin)
	if err != nil {
		return delegation.Record{}, "", err
	}
	if err := insertSecurityDecision(ctx, tx, lifecycle.AuditMutation{
		Meta: meta.EventMeta(0), ActionKind: "rule_analysis_admission", ResourceName: queued.ID,
		TargetNode: b.hand, InputDigest: queued.IntentDigest, Decision: "allow", ReasonCode: "delegation_queued",
		RuleID: b.RuleID, PolicyVersion: fmt.Sprintf("%d/%d", b.ruleRevision, b.Revision),
		Details: map[string]any{"tool_catalog_revision": queued.CatalogVersion.Revision, "tool_catalog_digest": queued.CatalogVersion.Digest},
	}); err != nil {
		return delegation.Record{}, "", fmt.Errorf("audit rule analysis admission: %w", err)
	}
	return queued, "queued", nil
}

func ruleAnalysisCapacity(ctx context.Context, tx *sql.Tx, b analysisBinding, now time.Time) (string, error) {
	var active bool
	var last int64
	var today int
	dayStart := now.UTC().Truncate(24 * time.Hour)
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM rule_analysis_runs a JOIN delegations d ON d.delegation_id = a.delegation_id
			WHERE a.rule_id = ? AND d.status IN ('queued', 'running', 'awaiting_approval')),
		COALESCE(MAX(admitted_at), 0), COUNT(CASE WHEN admitted_at >= ? THEN 1 END)
		FROM rule_analysis_runs WHERE rule_id = ? AND disposition = 'queued'`, b.RuleID, millis(dayStart), b.RuleID).
		Scan(&active, &last, &today); err != nil {
		return "", fmt.Errorf("read rule analysis capacity: %w", err)
	}
	switch {
	case active:
		return "rule_active", nil
	case today >= analysisDailyLimit:
		return "daily_budget", nil
	case last != 0 && now.Sub(delegationTime(last)) < analysisInterval:
		return "rate_limit", nil
	}
	err := checkDelegationCapacity(ctx, tx, b.principal)
	switch {
	case errors.Is(err, delegation.ErrPrincipalQuota):
		return "principal_quota", nil
	case errors.Is(err, delegation.ErrQueueFull):
		return "queue_full", nil
	default:
		return "", err
	}
}

// ListRevokedRuleDelegations 找出需沿调度器取消路径收束的规则委派。
func (s *Store) ListRevokedRuleDelegations(ctx context.Context, now time.Time, enabled bool) ([]delegation.Record, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin query for revoked rule delegations: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, selectDelegation+` WHERE rule_origin <> ''
		AND status IN ('queued', 'running', 'awaiting_approval') AND cancel_requested_at = 0 ORDER BY sequence LIMIT ?`, maxQueuedDelegations+32)
	if err != nil {
		return nil, fmt.Errorf("list active rule delegations: %w", err)
	}
	var active []delegation.Record
	for rows.Next() {
		record, err := scanDelegation(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		active = append(active, record)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active rule delegations: %w", err)
	}
	var revoked []delegation.Record
	for _, record := range active {
		if !enabled {
			revoked = append(revoked, record)
			continue
		}
		err := verifyRuleDelegation(ctx, tx, record, now)
		if errors.Is(err, delegation.ErrForbidden) {
			revoked = append(revoked, record)
		} else if err != nil {
			return nil, err
		}
	}
	return revoked, nil
}
