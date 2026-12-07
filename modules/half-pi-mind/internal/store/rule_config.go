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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
)

const ruleConfigsSchema = `CREATE TABLE IF NOT EXISTS rule_configs (
	id TEXT PRIMARY KEY,
	revision INTEGER NOT NULL,
	conversation_id TEXT NOT NULL,
	group_id TEXT NOT NULL,
	hand_id TEXT NOT NULL,
	principal_id TEXT NOT NULL,
	task_ids TEXT NOT NULL,
	enabled_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	cursor INTEGER NOT NULL,
	enabled INTEGER NOT NULL,
	disabled_at INTEGER NOT NULL DEFAULT 0
)`

const ruleConfigSelect = `SELECT id, revision, conversation_id, group_id, hand_id, principal_id, task_ids,
	enabled_at, expires_at, cursor, enabled FROM rule_configs`

type storedRule struct {
	rules.Rule
	EnabledAt time.Time
	Cursor    int64
	Enabled   bool
}

// ConfigureRule 启用指定修订。已启用的同一配置在重启时保留原水位。
func (s *Store) ConfigureRule(ctx context.Context, rule rules.Rule, now time.Time) error {
	if err := validateRule(rule, now); err != nil {
		return err
	}
	rule.TaskIDs = slices.Clone(rule.TaskIDs)
	slices.Sort(rule.TaskIDs)
	if len(slices.Compact(rule.TaskIDs)) != len(rule.TaskIDs) {
		return fmt.Errorf("rule task IDs must be unique")
	}
	encodedTasks, err := json.Marshal(rule.TaskIDs)
	if err != nil {
		return fmt.Errorf("encode rule task IDs: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin rule configuration: %w", err)
	}
	defer tx.Rollback()
	current, err := scanRule(tx.QueryRowContext(ctx, ruleConfigSelect+` WHERE id = ?`, rule.ID))
	switch {
	case err == nil:
		if rule.Revision < current.Revision || (rule.Revision == current.Revision && !sameRule(rule, current.Rule)) {
			return rules.ErrRevisionConflict
		}
		if rule.Revision == current.Revision && current.Enabled {
			return nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("read current rule configuration: %w", err)
	}
	if !rule.ExpiresAt.After(now) {
		return fmt.Errorf("rule activation has already expired")
	}
	if err := verifyRulePrincipal(ctx, tx, rule.PrincipalID); err != nil {
		return err
	}
	for _, taskID := range rule.TaskIDs {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM remote_tasks t JOIN sessions s ON s.id = t.session_id
			WHERE t.task_id = ? AND t.hand_id = ? AND s.id = ? AND s.group_id = ?
		)`, taskID, rule.HandID, rule.ConversationID, rule.GroupID).Scan(&exists); err != nil {
			return fmt.Errorf("verify rule task scope: %w", err)
		}
		if !exists {
			return rules.ErrForbidden
		}
	}
	var watermark int64
	if err := tx.QueryRowContext(ctx, conversationReportWatermarkQuery, rule.ConversationID).Scan(&watermark); err != nil {
		return fmt.Errorf("read rule activation watermark: %w", err)
	}
	if err := disableRule(ctx, tx, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rule_configs (
		id, revision, conversation_id, group_id, hand_id, principal_id, task_ids, enabled_at, expires_at, cursor, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT(id) DO UPDATE SET revision = excluded.revision, conversation_id = excluded.conversation_id,
		group_id = excluded.group_id, hand_id = excluded.hand_id, principal_id = excluded.principal_id,
		task_ids = excluded.task_ids, enabled_at = excluded.enabled_at, expires_at = excluded.expires_at,
		cursor = excluded.cursor, enabled = 1, disabled_at = 0`, rule.ID, rule.Revision, rule.ConversationID, rule.GroupID,
		rule.HandID, rule.PrincipalID, string(encodedTasks), millis(now), millis(rule.ExpiresAt), watermark); err != nil {
		return fmt.Errorf("enable rule: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rule configuration: %w", err)
	}
	return nil
}

// DisableRule 停止当前报告规则并保留既有触发记录与报告。
func (s *Store) DisableRule(ctx context.Context, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin rule disable: %w", err)
	}
	defer tx.Rollback()
	if err := disableRule(ctx, tx, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rule disable: %w", err)
	}
	return nil
}

func disableRule(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE rule_analysis_grants SET enabled = 0
		WHERE enabled = 1 AND rule_id IN (SELECT id FROM rule_configs WHERE enabled = 1)`); err != nil {
		return fmt.Errorf("disable current rule analysis grant: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rule_configs SET enabled = 0, disabled_at = ? WHERE enabled = 1`, millis(now)); err != nil {
		return fmt.Errorf("disable current rule: %w", err)
	}
	return nil
}

// GetRule 读取指定 ID 的启用规则，包含供调用方复核的有效期。
func (s *Store) GetRule(ctx context.Context, id string) (rules.Rule, error) {
	current, err := scanRule(s.db.QueryRowContext(ctx, ruleConfigSelect+` WHERE id = ? AND enabled = 1`, id))
	if err != nil {
		return rules.Rule{}, fmt.Errorf("read enabled rule: %w", err)
	}
	return current.Rule, nil
}

func scanRule(row scanner) (storedRule, error) {
	var rule storedRule
	var enabledAt, expiresAt int64
	var encodedTasks string
	if err := row.Scan(&rule.ID, &rule.Revision, &rule.ConversationID, &rule.GroupID, &rule.HandID, &rule.PrincipalID,
		&encodedTasks, &enabledAt, &expiresAt, &rule.Cursor, &rule.Enabled); err != nil {
		return storedRule{}, err
	}
	if err := json.Unmarshal([]byte(encodedTasks), &rule.TaskIDs); err != nil {
		return storedRule{}, fmt.Errorf("decode rule task IDs: %w", err)
	}
	rule.EnabledAt, rule.ExpiresAt = time.UnixMilli(enabledAt).UTC(), time.UnixMilli(expiresAt).UTC()
	return rule, nil
}

func validateRule(rule rules.Rule, now time.Time) error {
	if !validReportEvidenceID(rule.ID) || len(rule.ID) > 128 || rule.Revision <= 0 || !validReportEvidenceID(rule.ConversationID) ||
		!validReportEvidenceID(rule.GroupID) || !validReportEvidenceID(rule.HandID) || !validReportEvidenceID(rule.PrincipalID) ||
		rule.ExpiresAt.IsZero() || now.IsZero() || len(rule.TaskIDs) == 0 || len(rule.TaskIDs) > rules.MaxTasks {
		return fmt.Errorf("invalid rule configuration")
	}
	for _, taskID := range rule.TaskIDs {
		if !validReportEvidenceID(taskID) {
			return fmt.Errorf("invalid rule task ID")
		}
	}
	return nil
}

func sameRule(left, right rules.Rule) bool {
	return left.ConversationID == right.ConversationID && left.GroupID == right.GroupID && left.HandID == right.HandID &&
		left.PrincipalID == right.PrincipalID && millis(left.ExpiresAt) == millis(right.ExpiresAt) && slices.Equal(left.TaskIDs, right.TaskIDs)
}

func verifyRulePrincipal(ctx context.Context, tx *sql.Tx, principalID string) error {
	id, err := strconv.ParseInt(principalID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != principalID {
		return rules.ErrForbidden
	}
	var encoded string
	if err := tx.QueryRowContext(ctx, `SELECT scopes FROM face_tokens WHERE id = ?`, id).Scan(&encoded); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return rules.ErrForbidden
		}
		return fmt.Errorf("read rule principal permissions: %w", err)
	}
	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(encoded), &scopes); err != nil {
		return fmt.Errorf("decode rule principal permissions: %w", err)
	}
	_, canonical, err := encodeFaceScopes(scopes)
	if err != nil || canonical != encoded || !slices.Contains(scopes, protocol.FaceScopeSessionsRead) ||
		!slices.Contains(scopes, protocol.FaceScopeTasksRead) {
		return rules.ErrForbidden
	}
	return nil
}
