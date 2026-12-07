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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func (s *Store) migrateFaceDelegations() error {
	for _, statement := range []string{
		`CREATE INDEX IF NOT EXISTS idx_delegations_conversation_sequence ON delegations(conversation_id, sequence)`,
		`CREATE TABLE IF NOT EXISTS face_delegation_cancel_receipts (
			principal_id TEXT NOT NULL,
			request_id TEXT NOT NULL,
			delegation_id TEXT NOT NULL REFERENCES delegations(delegation_id) ON DELETE CASCADE,
			conversation_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (principal_id, request_id)
		)`,
	} {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("migrate Face delegations: %w", err)
		}
	}
	return nil
}

// SubscribeDelegations 订阅已提交的委派状态变化。权威状态通过查询恢复。
func (s *Store) SubscribeDelegations(subscriber func(delegation.Record)) func() {
	return s.delegationChanges.Subscribe(subscriber)
}

func (s *Store) publishDelegation(record delegation.Record) {
	s.delegationChanges.Publish(record)
}

const faceDelegationOwnership = ` WHERE conversation_id = ? AND group_id = ?
	AND EXISTS (SELECT 1 FROM sessions WHERE id = delegations.conversation_id AND group_id = delegations.group_id)`

// GetFaceDelegation 在指定会话和当前组内读取委派。
func (s *Store) GetFaceDelegation(ctx context.Context, conversationID, groupID, id string, includeRule ...bool) (delegation.Record, error) {
	return scanDelegation(s.db.QueryRowContext(ctx, selectDelegation+faceDelegationOwnership+` AND delegation_id = ? AND work_origin = '' AND (? OR rule_origin = '')`,
		conversationID, groupID, id, includesRule(includeRule)))
}

// ListFaceDelegations 从最新接纳序号向旧记录分页，可限定一个父 Chat。
func (s *Store) ListFaceDelegations(ctx context.Context, conversationID, groupID, parentChatID string,
	before int64, limit int, includeRule ...bool) ([]delegation.Record, bool, error) {
	if conversationID == "" || groupID == "" || before < 0 || limit < 1 || limit > protocol.MaxFaceDelegationListLimit {
		return nil, false, delegation.ErrInvalid
	}
	query := selectDelegation + faceDelegationOwnership + ` AND work_origin = '' AND (? OR rule_origin = '')`
	args := []any{conversationID, groupID, includesRule(includeRule) && parentChatID == ""}
	if parentChatID != "" {
		query += ` AND parent_chat_id = ?`
		args = append(args, parentChatID)
	}
	if before > 0 {
		query += ` AND sequence < ?`
		args = append(args, before)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY sequence DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, false, fmt.Errorf("list Face delegations: %w", err)
	}
	defer rows.Close()
	records := make([]delegation.Record, 0, limit)
	for rows.Next() {
		if len(records) == limit {
			return records, true, nil
		}
		record, err := scanDelegation(rows)
		if err != nil {
			return nil, false, err
		}
		records = append(records, record)
	}
	return records, false, rows.Err()
}

// CancelFaceDelegation 在一个事务内复核当前主体、按规范化命令去重并提交取消意图。
func (s *Store) CancelFaceDelegation(ctx context.Context, principalID, requestID, conversationID, groupID, id string,
	now time.Time, includeRule ...bool) (delegation.Record, error) {
	if requestID == "" || conversationID == "" || groupID == "" || id == "" || now.IsZero() {
		return delegation.Record{}, delegation.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin Face delegation cancellation: %w", err)
	}
	defer tx.Rollback()
	if err := verifyFaceDelegationCanceller(ctx, tx, principalID); err != nil {
		return delegation.Record{}, err
	}
	record, err := scanDelegation(tx.QueryRowContext(ctx, selectDelegation+faceDelegationOwnership+` AND delegation_id = ? AND work_origin = '' AND (? OR rule_origin = '')`,
		conversationID, groupID, id, includesRule(includeRule)))
	if err != nil {
		return delegation.Record{}, err
	}
	// Receipt 比较规范化命令的两个固定字段。operation 由独立表确定。
	var savedConversation, savedID string
	err = tx.QueryRowContext(ctx, `SELECT conversation_id, delegation_id FROM face_delegation_cancel_receipts
		WHERE principal_id = ? AND request_id = ?`, principalID, requestID).Scan(&savedConversation, &savedID)
	if err == nil {
		if savedConversation != conversationID || savedID != id {
			return delegation.Record{}, delegation.ErrConflict
		}
		return record, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return delegation.Record{}, fmt.Errorf("read Face delegation cancellation receipt: %w", err)
	}
	cancelled, report, created, err := requestDelegationCancelTx(ctx, tx, record, now)
	if err != nil {
		return delegation.Record{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO face_delegation_cancel_receipts
		(principal_id, request_id, delegation_id, conversation_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		principalID, requestID, id, conversationID, now.UnixMilli()); err != nil {
		return delegation.Record{}, fmt.Errorf("save Face delegation cancellation receipt: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit Face delegation cancellation: %w", err)
	}
	s.publishDelegationCancel(record, cancelled, report, created)
	return cancelled, nil
}

func includesRule(option []bool) bool {
	return len(option) > 0 && option[0]
}

func verifyFaceDelegationCanceller(ctx context.Context, tx *sql.Tx, principalID string) error {
	id, err := strconv.ParseInt(principalID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != principalID {
		return delegation.ErrForbidden
	}
	var encoded string
	if err := tx.QueryRowContext(ctx, `SELECT scopes FROM face_tokens WHERE id = ?`, id).Scan(&encoded); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return delegation.ErrForbidden
		}
		return fmt.Errorf("read Face delegation canceller: %w", err)
	}
	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(encoded), &scopes); err != nil {
		return fmt.Errorf("decode Face delegation canceller scopes: %w", err)
	}
	_, canonical, err := encodeFaceScopes(scopes)
	if err != nil || canonical != encoded || !slices.Contains(scopes, protocol.FaceScopeSessionsRead) ||
		!slices.Contains(scopes, protocol.FaceScopeTasksRead) || !slices.Contains(scopes, protocol.FaceScopeTasksCancel) {
		return delegation.ErrForbidden
	}
	return nil
}

func requestDelegationCancelTx(ctx context.Context, tx *sql.Tx, record delegation.Record, now time.Time) (delegation.Record, reports.Report, bool, error) {
	if record.Status.Terminal() || !record.CancelRequestedAt.IsZero() {
		return record, reports.Report{}, false, nil
	}
	record.CancelRequestedAt = delegationTime(now.UnixMilli())
	if record.Status == delegation.StatusQueued {
		return finishDelegationTx(ctx, tx, record, delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, now)
	}
	if record.Status == delegation.StatusAwaitingApproval {
		pending, err := delegationApprovalPending(ctx, tx, record.ApprovalID)
		if err != nil {
			return delegation.Record{}, reports.Report{}, false, err
		}
		if !pending {
			return finishDelegationTx(ctx, tx, record, delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, now)
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE delegations SET cancel_requested_at = ?, version = version + 1
		WHERE delegation_id = ? AND status = ? AND version = ? AND cancel_requested_at = 0`,
		record.CancelRequestedAt.UnixMilli(), record.ID, record.Status, record.Version)
	if err := delegationUpdated(result, err); err != nil {
		return delegation.Record{}, reports.Report{}, false, fmt.Errorf("request delegation cancellation: %w", err)
	}
	record.Version++
	return record, reports.Report{}, false, nil
}

func (s *Store) publishDelegationCancel(previous, committed delegation.Record, report reports.Report, created bool) {
	if previous.Version != committed.Version {
		s.publishDelegation(committed)
	}
	if created {
		s.publishConversationReport(report)
	}
}
