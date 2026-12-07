package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

const ruleAnalysisSchema = `CREATE TABLE IF NOT EXISTS rule_analysis_grants (
	rule_id TEXT PRIMARY KEY REFERENCES rule_configs(id) ON DELETE CASCADE,
	revision INTEGER NOT NULL, rule_revision INTEGER NOT NULL, principal_id TEXT NOT NULL,
	conversation_id TEXT NOT NULL, group_id TEXT NOT NULL, hand_id TEXT NOT NULL, workspace_digest TEXT NOT NULL,
	enabled INTEGER NOT NULL, allow_result INTEGER NOT NULL, expires_at INTEGER NOT NULL, cursor INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS rule_analysis_receipts (
	principal_id TEXT NOT NULL, request_id TEXT NOT NULL, digest TEXT NOT NULL, receipt TEXT NOT NULL,
	PRIMARY KEY (principal_id, request_id)
);
CREATE TABLE IF NOT EXISTS rule_analysis_runs (
	trigger_id TEXT PRIMARY KEY REFERENCES rule_triggers(id) ON DELETE CASCADE,
	rule_id TEXT NOT NULL REFERENCES rule_configs(id) ON DELETE CASCADE,
	delegation_id TEXT REFERENCES delegations(delegation_id) ON DELETE SET NULL,
	disposition TEXT NOT NULL, admitted_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rule_analysis_usage ON rule_analysis_runs(rule_id, admitted_at) WHERE disposition = 'queued';`

func (s *Store) migrateRuleAnalysis() error {
	if err := s.addColumnIfNotExists("delegations", "rule_origin", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("migrate delegation origin: %w", err)
	}
	if _, err := s.db.Exec(ruleAnalysisSchema); err != nil {
		return fmt.Errorf("migrate rule analysis: %w", err)
	}
	return nil
}

// DisableRuleAnalysis 停用本地生产端时撤回持久授权，保留历史分析和回执。
func (s *Store) DisableRuleAnalysis(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE rule_analysis_grants SET enabled = 0 WHERE enabled = 1`); err != nil {
		return fmt.Errorf("disable rule analysis grants: %w", err)
	}
	return nil
}

type analysisBinding struct {
	rules.AnalysisGrant
	ruleRevision, cursor                            int64
	principal, conversation, group, hand, workspace string
}

const selectAnalysisBinding = `SELECT rule_id, revision, rule_revision, principal_id, conversation_id, group_id,
	hand_id, workspace_digest, enabled, allow_result, expires_at, cursor FROM rule_analysis_grants WHERE rule_id = ?`

func readAnalysisBinding(ctx context.Context, tx *sql.Tx, id string) (analysisBinding, error) {
	var b analysisBinding
	var expires int64
	err := tx.QueryRowContext(ctx, selectAnalysisBinding, id).Scan(&b.RuleID, &b.Revision, &b.ruleRevision,
		&b.principal, &b.conversation, &b.group, &b.hand, &b.workspace, &b.Enabled, &b.AllowResult, &expires, &b.cursor)
	b.ExpiresAt = delegationTime(expires)
	return b, err
}

func verifyAnalysisPrincipal(ctx context.Context, tx *sql.Tx, principal string) error {
	if err := verifyDelegationPrincipal(ctx, tx, principal); err != nil {
		if errors.Is(err, delegation.ErrForbidden) {
			return rules.ErrAnalysisForbidden
		}
		return err
	}
	var encoded string
	if err := tx.QueryRowContext(ctx, `SELECT scopes FROM face_tokens WHERE id = ?`, principal).Scan(&encoded); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return rules.ErrAnalysisForbidden
		}
		return fmt.Errorf("read rule analysis scopes: %w", err)
	}
	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(encoded), &scopes); err != nil {
		return fmt.Errorf("decode rule analysis scopes: %w", err)
	}
	if !slices.Contains(scopes, protocol.FaceScopeRulesManage) {
		return rules.ErrAnalysisForbidden
	}
	return nil
}

// SetRuleAnalysis 复核当前主体并在同一事务保存规则授权、请求回执和审计。
func (s *Store) SetRuleAnalysis(ctx context.Context, input rules.AnalysisRequest) (rules.AnalysisGrant, error) {
	if input.RuleID == "" || input.PrincipalID == "" || input.RequestID == "" || input.ConversationID == "" ||
		input.GroupID == "" || input.ExpectedRevision < 0 || !input.Enabled && (input.AllowResult || !input.ExpiresAt.IsZero()) {
		return rules.AnalysisGrant{}, rules.ErrAnalysisInvalid
	}
	semantic := input
	semantic.HandID, semantic.WorkspaceDigest = "", ""
	payload, err := json.Marshal(semantic)
	if err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("encode analysis grant request: %w", err)
	}
	digest := lifecycle.HashDigest(payload)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("begin rule authorization: %w", err)
	}
	defer tx.Rollback()
	if err := verifyAnalysisPrincipal(ctx, tx, input.PrincipalID); err != nil {
		return rules.AnalysisGrant{}, err
	}
	var cachedDigest, cached string
	err = tx.QueryRowContext(ctx, `SELECT digest, receipt FROM rule_analysis_receipts WHERE principal_id = ? AND request_id = ?`,
		input.PrincipalID, input.RequestID).Scan(&cachedDigest, &cached)
	if err == nil {
		if cachedDigest != digest {
			return rules.AnalysisGrant{}, rules.ErrAnalysisConflict
		}
		var grant rules.AnalysisGrant
		if err := json.Unmarshal([]byte(cached), &grant); err != nil {
			return rules.AnalysisGrant{}, fmt.Errorf("decode analysis grant receipt: %w", err)
		}
		return grant, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return rules.AnalysisGrant{}, fmt.Errorf("read analysis grant receipt: %w", err)
	}
	now := time.Now()
	var ruleRevision, ruleExpiry int64
	var hand string
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT r.revision, r.expires_at, r.hand_id, r.enabled FROM rule_configs r
		JOIN sessions s ON s.id = r.conversation_id AND s.group_id = r.group_id
		WHERE r.id = ? AND r.conversation_id = ? AND r.group_id = ? AND r.principal_id = ?`,
		input.RuleID, input.ConversationID, input.GroupID, input.PrincipalID).Scan(&ruleRevision, &ruleExpiry, &hand, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return rules.AnalysisGrant{}, rules.ErrAnalysisForbidden
	}
	if err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("read rule for analysis grant: %w", err)
	}
	if input.Enabled && (!active || input.HandID != hand || !isDelegationDigest(input.WorkspaceDigest) ||
		!input.ExpiresAt.After(now) || input.ExpiresAt.UnixMilli() > ruleExpiry) {
		return rules.AnalysisGrant{}, rules.ErrAnalysisInvalid
	}
	previous, err := readAnalysisBinding(ctx, tx, input.RuleID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return rules.AnalysisGrant{}, fmt.Errorf("read previous rule authorization: %w", err)
	}
	if previous.Revision != input.ExpectedRevision {
		return rules.AnalysisGrant{}, rules.ErrAnalysisConflict
	}
	grant := rules.AnalysisGrant{RuleID: input.RuleID, Revision: previous.Revision + 1, Enabled: input.Enabled,
		AllowResult: input.AllowResult, ExpiresAt: delegationTime(millis(input.ExpiresAt))}
	receipt, err := json.Marshal(grant)
	if err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("encode analysis grant receipt: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rule_analysis_grants
		(rule_id, revision, rule_revision, principal_id, conversation_id, group_id, hand_id, workspace_digest, enabled, allow_result, expires_at, cursor)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(sequence), 0) FROM rule_triggers))
		ON CONFLICT(rule_id) DO UPDATE SET revision = excluded.revision, rule_revision = excluded.rule_revision,
		principal_id = excluded.principal_id, conversation_id = excluded.conversation_id, group_id = excluded.group_id,
		hand_id = excluded.hand_id, workspace_digest = excluded.workspace_digest, enabled = excluded.enabled,
		allow_result = excluded.allow_result, expires_at = excluded.expires_at, cursor = excluded.cursor`,
		input.RuleID, grant.Revision, ruleRevision, input.PrincipalID, input.ConversationID, input.GroupID, hand,
		input.WorkspaceDigest, input.Enabled, input.AllowResult, millis(grant.ExpiresAt)); err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("store rule authorization: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rule_analysis_receipts VALUES (?, ?, ?, ?)`,
		input.PrincipalID, input.RequestID, digest, string(receipt)); err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("store rule authorization receipt: %w", err)
	}
	meta := lifecycle.NewMeta(lifecycle.SourceFace).WithRequest(input.RequestID).
		WithConversation(input.ConversationID).WithGroup(input.GroupID).WithPrincipal(input.PrincipalID).EventMeta(0)
	reason, decision := "analysis_enabled", "allow"
	if !input.Enabled {
		reason, decision = "analysis_revoked", "deny"
	}
	if err := insertSecurityDecision(ctx, tx, lifecycle.AuditMutation{
		Meta: meta, ActionKind: "rule_analysis_authorization", ResourceName: input.RuleID, TargetNode: hand,
		InputDigest: digest, Decision: decision, ReasonCode: reason, RuleID: input.RuleID,
		PolicyVersion: fmt.Sprintf("%d/%d", ruleRevision, grant.Revision),
	}); err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("audit rule authorization: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return rules.AnalysisGrant{}, fmt.Errorf("commit rule authorization: %w", err)
	}
	return grant, nil
}

func verifyRuleDelegation(ctx context.Context, tx *sql.Tx, record delegation.Record, now time.Time) error {
	origin := record.RuleOrigin
	b, err := readAnalysisBinding(ctx, tx, origin.RuleID)
	if errors.Is(err, sql.ErrNoRows) {
		return delegation.ErrForbidden
	}
	if err != nil {
		return fmt.Errorf("read delegation rule authorization: %w", err)
	}
	if b.Revision != origin.GrantRevision || b.ruleRevision != origin.RuleRevision || b.principal != record.Parent.PrincipalID ||
		b.hand != record.Grant.HandID || b.workspace != record.Grant.WorkspaceDigest || b.conversation != record.Parent.ConversationID ||
		b.group != record.Parent.GroupID || origin.AllowResult && !b.AllowResult {
		return delegation.ErrForbidden
	}
	if err := verifyCurrentAnalysis(ctx, tx, b, now); err != nil {
		if errors.Is(err, rules.ErrAnalysisForbidden) {
			return delegation.ErrForbidden
		}
		return err
	}
	return verifyRuleDelegationSource(ctx, tx, record)
}

func verifyRuleDelegationSource(ctx context.Context, tx *sql.Tx, record delegation.Record) error {
	if len(record.Grant.TaskIDs) != 1 {
		return delegation.ErrForbidden
	}
	origin := record.RuleOrigin
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM rule_triggers rt
		JOIN remote_tasks t ON t.task_id = rt.task_id AND t.session_id = rt.conversation_id AND t.hand_id = rt.hand_id
		JOIN conversation_reports r ON r.report_id = rt.source_report_id AND r.conversation_id = rt.conversation_id
			AND r.subject_id = rt.task_id AND r.finished_at = t.finished_at
		WHERE rt.id = ? AND rt.rule_id = ? AND rt.rule_revision = ? AND rt.source_report_id = ?
		AND rt.conversation_id = ? AND rt.group_id = ? AND rt.hand_id = ? AND rt.task_id = ?
		AND t.status = ? AND t.terminal_source = ? AND r.subject_kind = 'task' AND r.report_kind = 'task_terminal'
		AND r.outcome = 'failed')`, origin.TriggerID, origin.RuleID, origin.RuleRevision, origin.SourceReportID,
		record.Parent.ConversationID, record.Parent.GroupID, record.Grant.HandID, record.Grant.TaskIDs[0],
		protocol.TaskFailed, remoteexec.TaskObservationHand).Scan(&valid)
	if err != nil {
		return fmt.Errorf("verify rule delegation source: %w", err)
	}
	if !valid {
		return delegation.ErrForbidden
	}
	return nil
}

func verifyCurrentAnalysis(ctx context.Context, tx *sql.Tx, b analysisBinding, now time.Time) error {
	if !b.Enabled || !now.Before(b.ExpiresAt) {
		return rules.ErrAnalysisForbidden
	}
	var enabled bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rule_configs r JOIN sessions s
		ON s.id = r.conversation_id AND s.group_id = r.group_id
		WHERE r.id = ? AND r.revision = ? AND r.enabled = 1 AND r.expires_at > ?
		AND r.principal_id = ? AND r.conversation_id = ? AND r.group_id = ? AND r.hand_id = ?)`,
		b.RuleID, b.ruleRevision, now.UnixMilli(), b.principal, b.conversation, b.group, b.hand).Scan(&enabled); err != nil {
		return fmt.Errorf("verify active analysis rule: %w", err)
	}
	if !enabled {
		return rules.ErrAnalysisForbidden
	}
	return verifyAnalysisPrincipal(ctx, tx, b.principal)
}
