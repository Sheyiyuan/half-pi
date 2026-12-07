package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
)

const delegationsSchema = `CREATE TABLE IF NOT EXISTS delegations (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	delegation_id TEXT NOT NULL UNIQUE,
	conversation_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	group_id TEXT NOT NULL,
	parent_chat_id TEXT NOT NULL,
	parent_request_id TEXT NOT NULL,
	principal_id TEXT NOT NULL,
	call_seq INTEGER NOT NULL CHECK (call_seq > 0),
	status TEXT NOT NULL,
	intent_digest TEXT NOT NULL,
	hand_id TEXT NOT NULL,
	workspace_digest TEXT NOT NULL,
	task_ids TEXT NOT NULL,
	brief TEXT NOT NULL,
	budget TEXT NOT NULL,
	catalog_revision INTEGER NOT NULL,
	catalog_digest TEXT NOT NULL,
	detail_mode TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	UNIQUE(conversation_id, parent_chat_id)
)`

const selectDelegation = `SELECT delegation_id, status, conversation_id, group_id, parent_chat_id,
	parent_request_id, principal_id, call_seq, intent_digest, hand_id, workspace_digest, task_ids, brief, budget,
	catalog_revision, catalog_digest, detail_mode, created_at, sequence, version, started_at, cancel_requested_at,
	finished_at, finish_reason, report_id, worker_result, approval_id,
	COALESCE((SELECT expires_at FROM approval_audits WHERE approval_audits.approval_id = delegations.approval_id), 0),
	COALESCE((SELECT CASE WHEN status = 'pending' THEN 'pending'
		WHEN status = 'resolved' AND decision = 'allow_once' THEN 'granted' ELSE '' END
		FROM approval_audits WHERE approval_audits.approval_id = delegations.approval_id), ''), rule_origin, work_origin FROM delegations`

const selectDelegationByParent = selectDelegation + ` WHERE conversation_id = ? AND parent_chat_id = ? AND group_id = ? AND principal_id = ? AND parent_request_id = ? AND rule_origin = '' AND work_origin = ''`

// GetDelegationByParent 按原 Chat 主体和已持久化的会话关联 ID 读取委派。
func (s *Store) GetDelegationByParent(ctx context.Context, parent delegation.Parent) (delegation.Record, error) {
	return scanDelegation(s.db.QueryRowContext(ctx, selectDelegationByParent, parent.ConversationID, parent.ChatID,
		parent.GroupID, parent.PrincipalID, parent.RequestID))
}

// AdmitDelegation 原子接纳一条排队委派及其必需审计和待投递事实。
func (s *Store) AdmitDelegation(ctx context.Context, input delegation.Admission) (delegation.Record, error) {
	if err := validateDelegationStorageInput(input); err != nil {
		return delegation.Record{}, err
	}
	parent := input.Parent
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("begin delegation admission: %w", err)
	}
	defer tx.Rollback()
	if err := verifyDelegationPrincipal(ctx, tx, parent.PrincipalID); err != nil {
		return delegation.Record{}, err
	}
	stored, err := scanDelegation(tx.QueryRowContext(ctx, selectDelegationByParent, parent.ConversationID, parent.ChatID,
		parent.GroupID, parent.PrincipalID, parent.RequestID))
	if err == nil {
		if stored.Parent.CallSeq != parent.CallSeq {
			return delegation.Record{}, delegation.ErrParentQuota
		}
		if stored.IntentDigest != input.IntentDigest {
			return delegation.Record{}, delegation.ErrConflict
		}
		return stored, nil
	}
	if !errors.Is(err, delegation.ErrNotFound) {
		return delegation.Record{}, err
	}
	if err := verifyDelegationSources(ctx, tx, input); err != nil {
		return delegation.Record{}, err
	}
	if err := checkDelegationCapacity(ctx, tx, parent.PrincipalID); err != nil {
		return delegation.Record{}, err
	}
	queued, err := insertQueuedDelegation(ctx, tx, input, nil)
	if err != nil {
		return delegation.Record{}, err
	}
	meta := input.Meta.EventMeta(0).WithRequest(parent.ChatID).
		WithConversation(parent.ConversationID).WithGroup(parent.GroupID).WithPrincipal(parent.PrincipalID).WithNode("mind")
	meta.OccurredAt = queued.CreatedAt
	if err := insertSecurityDecision(ctx, tx, corelifecycle.AuditMutation{
		Meta: meta, ActionKind: "delegation_admission", ResourceName: queued.ID, TargetNode: queued.Grant.HandID,
		InputDigest: queued.IntentDigest, Decision: "allow", ReasonCode: "delegation_queued",
		Details: map[string]any{
			"tool_catalog_revision": queued.CatalogVersion.Revision,
			"tool_catalog_digest":   queued.CatalogVersion.Digest,
		},
	}); err != nil {
		return delegation.Record{}, fmt.Errorf("audit delegation admission: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return delegation.Record{}, fmt.Errorf("commit delegation admission: %w", err)
	}
	s.publishDelegation(queued)
	return queued, nil
}

func validateDelegationStorageInput(input delegation.Admission) error {
	parent := input.Parent
	if input.WorkOrigin != nil || parent.ConversationID == "" || parent.GroupID == "" || parent.ChatID == "" || parent.RequestID == "" ||
		parent.PrincipalID == "" || parent.CallSeq < 1 || input.Grant.HandID == "" || len(input.Grant.TaskIDs) == 0 ||
		input.Request.Brief == "" || len(input.Request.Brief) > delegation.MaxBriefBytes || !utf8.ValidString(input.Request.Brief) ||
		input.Meta.TraceID == "" || input.Meta.SpanID == "" {
		return delegation.ErrInvalid
	}
	if input.DetailMode != protocol.FaceDetailModeSummary && input.DetailMode != protocol.FaceDetailModeTransparent {
		return delegation.ErrInvalid
	}
	if !isDelegationDigest(input.IntentDigest) || !isDelegationDigest(input.Grant.WorkspaceDigest) ||
		!isDelegationDigest(input.CatalogVersion.Digest) {
		return delegation.ErrInvalid
	}
	return nil
}

func isDelegationDigest(value string) bool {
	digest, tagged := strings.CutPrefix(value, "sha256:")
	if !tagged || len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func verifyDelegationPrincipal(ctx context.Context, tx *sql.Tx, principalID string) error {
	id, err := strconv.ParseInt(principalID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != principalID {
		return delegation.ErrForbidden
	}
	var encoded string
	if err := tx.QueryRowContext(ctx, `SELECT scopes FROM face_tokens WHERE id = ?`, id).Scan(&encoded); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return delegation.ErrForbidden
		}
		return fmt.Errorf("read delegation principal permissions: %w", err)
	}
	return verifyDelegationScopes(encoded)
}

func verifyDelegationScopes(encoded string) error {
	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(encoded), &scopes); err != nil {
		return fmt.Errorf("decode delegation principal permissions: %w", err)
	}
	_, canonical, err := encodeFaceScopes(scopes)
	if err != nil || canonical != encoded || !slices.Contains(scopes, protocol.FaceScopeChat) ||
		!slices.Contains(scopes, protocol.FaceScopeSessionsRead) || !slices.Contains(scopes, protocol.FaceScopeTasksRead) {
		return delegation.ErrForbidden
	}
	return nil
}

func verifyDelegationSources(ctx context.Context, tx *sql.Tx, input delegation.Admission) error {
	parent := input.Parent
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM face_chat_receipts r
		JOIN sessions s ON s.id = r.conversation_id
		WHERE r.conversation_id = ? AND s.group_id = ? AND r.chat_id = ? AND r.request_id = ? AND r.principal_id = ?
		AND r.completed_at = 0 AND r.history_seq = 0)`, parent.ConversationID, parent.GroupID,
		parent.ChatID, parent.RequestID, parent.PrincipalID).Scan(&active); err != nil {
		return fmt.Errorf("verify delegation parent receipt: %w", err)
	}
	if !active {
		return delegation.ErrForbidden
	}
	return verifyDelegationTasks(ctx, tx, parent.ConversationID, input.Grant)
}

func verifyDelegationTasks(ctx context.Context, tx *sql.Tx, conversationID string, grant delegation.Grant) error {
	for _, taskID := range grant.TaskIDs {
		var authorized bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_tasks
			WHERE task_id = ? AND session_id = ? AND hand_id = ?)`, taskID, conversationID,
			grant.HandID).Scan(&authorized); err != nil {
			return fmt.Errorf("verify delegation source task: %w", err)
		}
		if !authorized {
			return delegation.ErrForbidden
		}
	}
	return nil
}

func insertQueuedDelegation(ctx context.Context, tx *sql.Tx, input delegation.Admission, origin *delegation.RuleOrigin) (delegation.Record, error) {
	if origin != nil && input.WorkOrigin != nil {
		return delegation.Record{}, delegation.ErrInvalid
	}
	id, err := protocol.NewMsgID()
	if err != nil {
		return delegation.Record{}, fmt.Errorf("generate delegation ID: %w", err)
	}
	taskIDs, err := json.Marshal(input.Grant.TaskIDs)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("encode delegation source tasks: %w", err)
	}
	budget, err := json.Marshal(input.Request.Budget)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("encode delegation budget: %w", err)
	}
	createdAt := time.Now().UTC().Truncate(time.Millisecond)
	parent := input.Parent
	parentKey, requestKey, ruleJSON, workJSON := parent.ChatID, parent.RequestID, "", ""
	if origin != nil {
		// 控制字符保留给数据库键，规则来源对 Face 从独立字段投影。
		parentKey, requestKey = "\x01rule/"+origin.TriggerID, origin.TriggerID
		encoded, err := json.Marshal(origin)
		if err != nil {
			return delegation.Record{}, fmt.Errorf("encode rule origin: %w", err)
		}
		ruleJSON = string(encoded)
	}
	if origin := input.WorkOrigin; origin != nil {
		parentKey, requestKey = "\x00work/"+origin.AttemptID, origin.AttemptID
		encoded, err := json.Marshal(origin)
		if err != nil {
			return delegation.Record{}, fmt.Errorf("encode work origin: %w", err)
		}
		workJSON = string(encoded)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO delegations (
		delegation_id, status, conversation_id, group_id, parent_chat_id, parent_request_id, principal_id, call_seq,
		intent_digest, hand_id, workspace_digest, task_ids, brief, budget, catalog_revision, catalog_digest, detail_mode, created_at, rule_origin, work_origin
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, delegation.StatusQueued, parent.ConversationID, parent.GroupID, parentKey, requestKey,
		parent.PrincipalID, parent.CallSeq, input.IntentDigest, input.Grant.HandID, input.Grant.WorkspaceDigest,
		string(taskIDs), input.Request.Brief, string(budget), input.CatalogVersion.Revision, input.CatalogVersion.Digest,
		input.DetailMode, createdAt.UnixMilli(), ruleJSON, workJSON)
	if err != nil {
		return delegation.Record{}, fmt.Errorf("insert queued delegation: %w", err)
	}
	sequence, err := result.LastInsertId()
	if err != nil {
		return delegation.Record{}, fmt.Errorf("read delegation admission sequence: %w", err)
	}
	return delegation.Record{
		ID: id, Status: delegation.StatusQueued, Parent: parent, Grant: input.Grant,
		Request: input.Request, IntentDigest: input.IntentDigest, CatalogVersion: input.CatalogVersion,
		DetailMode: input.DetailMode, CreatedAt: createdAt, Sequence: sequence, Version: 1, RuleOrigin: origin, WorkOrigin: input.WorkOrigin,
	}, nil
}

func scanDelegation(row scanner) (delegation.Record, error) {
	var result delegation.Record
	var taskIDs, budget, workerResult, ruleJSON, workJSON string
	var createdAt, startedAt, cancelRequestedAt, finishedAt, approvalExpiresAt int64
	err := row.Scan(&result.ID, &result.Status, &result.Parent.ConversationID, &result.Parent.GroupID,
		&result.Parent.ChatID, &result.Parent.RequestID, &result.Parent.PrincipalID, &result.Parent.CallSeq,
		&result.IntentDigest, &result.Grant.HandID, &result.Grant.WorkspaceDigest, &taskIDs, &result.Request.Brief,
		&budget, &result.CatalogVersion.Revision, &result.CatalogVersion.Digest, &result.DetailMode, &createdAt,
		&result.Sequence, &result.Version, &startedAt, &cancelRequestedAt, &finishedAt, &result.Reason, &result.ReportID, &workerResult,
		&result.ApprovalID, &approvalExpiresAt, &result.ApprovalState, &ruleJSON, &workJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return delegation.Record{}, delegation.ErrNotFound
	}
	if err != nil {
		return delegation.Record{}, fmt.Errorf("read delegation: %w", err)
	}
	if err := json.Unmarshal([]byte(taskIDs), &result.Grant.TaskIDs); err != nil {
		return delegation.Record{}, fmt.Errorf("decode delegation source tasks: %w", err)
	}
	if err := json.Unmarshal([]byte(budget), &result.Request.Budget); err != nil {
		return delegation.Record{}, fmt.Errorf("decode delegation budget: %w", err)
	}
	if workerResult != "" {
		if err := json.Unmarshal([]byte(workerResult), &result.Result); err != nil {
			return delegation.Record{}, fmt.Errorf("decode delegation worker result: %w", err)
		}
	}
	if ruleJSON != "" {
		if err := json.Unmarshal([]byte(ruleJSON), &result.RuleOrigin); err != nil || result.RuleOrigin == nil {
			return delegation.Record{}, fmt.Errorf("decode rule delegation origin")
		}
		result.Parent.ChatID, result.Parent.RequestID = "", ""
	}
	if workJSON != "" {
		if err := json.Unmarshal([]byte(workJSON), &result.WorkOrigin); err != nil || result.WorkOrigin == nil || result.RuleOrigin != nil {
			return delegation.Record{}, fmt.Errorf("decode work delegation origin")
		}
		result.Parent.ChatID, result.Parent.RequestID = "", ""
	}
	result.CreatedAt = time.UnixMilli(createdAt).UTC()
	result.StartedAt = delegationTime(startedAt)
	result.CancelRequestedAt = delegationTime(cancelRequestedAt)
	result.FinishedAt = delegationTime(finishedAt)
	result.ApprovalExpiresAt = delegationTime(approvalExpiresAt)
	return result, nil
}
