package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

const (
	// MaxToolOutputCaptureBytes 限制单次保留的工具证据正文。
	MaxToolOutputCaptureBytes   = 1 << 20
	toolOutputConversationQuota = 8 << 20
	toolOutputGlobalQuota       = 64 << 20
	toolOutputRetention         = 24 * time.Hour
)

var (
	// ErrToolOutputWrite 表示工具证据失败，消息事务未提交。
	ErrToolOutputWrite = errors.New("tool output write failed")
	// ErrToolOutputNotFound 对不可见和不存在的证据返回相同错误。
	ErrToolOutputNotFound = errors.New("tool output not found")
	// ErrToolOutputPosition 表示偏移越界、不是 UTF-8 边界或页长度不足。
	ErrToolOutputPosition = errors.New("invalid tool output position")
)

// ToolOutput 是与工具结果消息同事务写入的证据。
type ToolOutput struct {
	ID         string
	Content    []byte
	Digest     string
	CreatedAt  time.Time
	DetailMode protocol.FaceDetailMode
	Status     protocol.ToolOutputStatus
	RunID      string
	TaskID     string
}

// ToolOutputAccess 约束证据读取的会话、工作区和来源权限。
type ToolOutputAccess struct {
	GroupID        string
	ConversationID string
	TaskEvidence   bool
}

// ToolOutputPage 携带当前页及派发前需要复核的来源权限。
type ToolOutputPage struct {
	protocol.ToolOutputPage
	TaskEvidence bool
}

// NewToolOutput 生成稳定引用及可保留的脱敏正文。无法保留的内容只记录类型状态。
func NewToolOutput(content string, detailMode protocol.FaceDetailMode, now time.Time) (*ToolOutput, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, fmt.Errorf("generate tool output reference: %w", err)
	}
	if detailMode != protocol.FaceDetailModeTransparent {
		detailMode = protocol.FaceDetailModeSummary
	}
	output := &ToolOutput{
		ID: hex.EncodeToString(random[:]), CreatedAt: now.UTC(), DetailMode: detailMode,
		Status: protocol.ToolOutputUnavailable,
	}
	if len(content) > MaxToolOutputCaptureBytes {
		return output, nil
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		output.Status = protocol.ToolOutputUnsupported
		return output, nil
	}
	scan := security.RedactSensitiveText(content)
	if scan.Unsafe || len(scan.Text) > MaxToolOutputCaptureBytes {
		return output, nil
	}
	output.Content = []byte(scan.Text)
	output.Digest = toolOutputDigest(output.Content)
	output.Status = protocol.ToolOutputAvailable
	return output, nil
}

const toolOutputsSchema = `CREATE TABLE IF NOT EXISTS tool_outputs (
	output_id TEXT PRIMARY KEY,
	conversation_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	message_seq INTEGER NOT NULL,
	request_id TEXT NOT NULL,
	tool_call_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	detail_mode TEXT NOT NULL,
	status TEXT NOT NULL,
	byte_count INTEGER NOT NULL,
	digest TEXT NOT NULL,
	content BLOB,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	UNIQUE(conversation_id, message_seq)
)`

func insertToolOutput(tx *sql.Tx, sessionID string, message Message) error {
	output := message.ToolOutput
	if message.Role != "tool" || message.ToolID == "" || !protocol.ValidToolOutputID(output.ID) ||
		output.CreatedAt.IsZero() || output.DetailMode != protocol.FaceDetailModeTransparent {
		return fmt.Errorf("%w: invalid tool output metadata", ErrToolOutputWrite)
	}
	if output.Status == protocol.ToolOutputAvailable {
		if len(output.Content) == 0 || len(output.Content) > MaxToolOutputCaptureBytes ||
			!utf8.Valid(output.Content) || output.Digest != toolOutputDigest(output.Content) {
			return fmt.Errorf("%w: invalid tool output content", ErrToolOutputWrite)
		}
	} else if (output.Status != protocol.ToolOutputUnsupported && output.Status != protocol.ToolOutputUnavailable) ||
		len(output.Content) != 0 || output.Digest != "" {
		return fmt.Errorf("%w: invalid unavailable output metadata", ErrToolOutputWrite)
	}
	_, err := tx.Exec(`INSERT INTO tool_outputs
		(output_id, conversation_id, message_seq, request_id, tool_call_id, run_id, task_id, detail_mode,
		 status, byte_count, digest, content, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		output.ID, sessionID, message.Seq, message.RequestID, message.ToolID, output.RunID, output.TaskID,
		output.DetailMode, output.Status, len(output.Content), output.Digest, output.Content,
		output.CreatedAt.UnixMilli(), output.CreatedAt.Add(toolOutputRetention).UnixMilli())
	if err != nil {
		return fmt.Errorf("%w: insert tool output: %w", ErrToolOutputWrite, err)
	}
	return nil
}

const expireToolOutputsQuery = `UPDATE tool_outputs SET status = ?, content = NULL
	WHERE content IS NOT NULL AND expires_at <= ?`

// ExpireToolOutputs 回收已到期的证据正文，保留引用和审计元数据。
func (s *Store) ExpireToolOutputs(ctx context.Context, now time.Time) error {
	if _, err := s.db.ExecContext(ctx, expireToolOutputsQuery, protocol.ToolOutputExpired, now.UnixMilli()); err != nil {
		return fmt.Errorf("expire tool outputs: %w", err)
	}
	return nil
}

func trimToolOutputs(tx *sql.Tx, sessionID string, now time.Time) error {
	if _, err := tx.Exec(expireToolOutputsQuery, protocol.ToolOutputExpired, now.UnixMilli()); err != nil {
		return fmt.Errorf("%w: expire tool outputs: %w", ErrToolOutputWrite, err)
	}
	for _, quota := range []struct {
		filter string
		args   []any
	}{
		{filter: " AND conversation_id = ?", args: []any{sessionID, toolOutputConversationQuota}},
		{args: []any{toolOutputGlobalQuota}},
	} {
		_, err := tx.Exec(`UPDATE tool_outputs SET status = ?, content = NULL WHERE output_id IN (
			SELECT output_id FROM (
				SELECT output_id, SUM(byte_count) OVER (ORDER BY created_at DESC, output_id DESC) AS retained
				FROM tool_outputs WHERE content IS NOT NULL`+quota.filter+`
			) WHERE retained > ?)`, append([]any{protocol.ToolOutputExpired}, quota.args...)...)
		if err != nil {
			return fmt.Errorf("%w: trim tool outputs: %w", ErrToolOutputWrite, err)
		}
	}
	return nil
}

const toolOutputSourceFilter = `(o.task_id = '' OR (? AND EXISTS (
	SELECT 1 FROM remote_tasks t WHERE t.task_id = o.task_id AND t.session_id = o.conversation_id
	AND t.detail_mode = 'transparent'
)))`

// ReadToolOutput 读取指定会话和工作区中获准访问的透明工具证据。
// 调用者在每次读取前复核当前主体权限。到期正文不再读入内存。
func (s *Store) ReadToolOutput(ctx context.Context, access ToolOutputAccess, outputID string, offset, limit int) (ToolOutputPage, error) {
	page := ToolOutputPage{ToolOutputPage: protocol.ToolOutputPage{OutputID: outputID}}
	if access.GroupID == "" || access.ConversationID == "" || !protocol.ValidToolOutputID(outputID) {
		return ToolOutputPage{}, ErrToolOutputNotFound
	}
	if offset < 0 || limit < 0 || limit > protocol.MaxToolOutputPageBytes {
		return ToolOutputPage{}, ErrToolOutputPosition
	}
	if limit == 0 {
		limit = 4096
	}
	now := time.Now().UnixMilli()
	var content []byte
	err := s.db.QueryRowContext(ctx, `SELECT
		CASE WHEN o.status = 'available' AND o.expires_at <= ? THEN 'expired' ELSE o.status END,
		o.byte_count, o.digest, CASE WHEN o.expires_at > ? THEN o.content END, o.task_id <> ''
		FROM tool_outputs o JOIN sessions s ON s.id = o.conversation_id
		WHERE o.output_id = ? AND o.conversation_id = ? AND s.group_id = ? AND o.detail_mode = ? AND `+toolOutputSourceFilter,
		now, now, outputID, access.ConversationID, access.GroupID, protocol.FaceDetailModeTransparent, access.TaskEvidence).
		Scan(&page.Status, &page.TotalBytes, &page.Digest, &content, &page.TaskEvidence)
	if errors.Is(err, sql.ErrNoRows) {
		return ToolOutputPage{}, ErrToolOutputNotFound
	}
	if err != nil {
		return ToolOutputPage{}, fmt.Errorf("read tool output: %w", err)
	}
	if page.Status != protocol.ToolOutputAvailable {
		page.EOF = true
		return page, nil
	}
	if len(content) != page.TotalBytes || page.Digest != toolOutputDigest(content) || !utf8.Valid(content) {
		return ToolOutputPage{}, fmt.Errorf("invalid stored tool output")
	}
	if offset > len(content) || (offset != len(content) && !utf8.RuneStart(content[offset])) {
		return ToolOutputPage{}, ErrToolOutputPosition
	}
	end := min(len(content), offset+limit)
	for end < len(content) && end > offset && !utf8.RuneStart(content[end]) {
		end--
	}
	if end == offset && offset < len(content) {
		return ToolOutputPage{}, ErrToolOutputPosition
	}
	page.Offset, page.NextOffset, page.EOF = offset, end, end == len(content)
	page.Details = string(content[offset:end])
	return page, nil
}

// ListToolOutputs 分页列出透明接纳且和消息同事务提交的证据元数据。
func (s *Store) ListToolOutputs(ctx context.Context, access ToolOutputAccess, beforeSeq, limit int) (protocol.FaceToolOutputListResult, error) {
	result := protocol.FaceToolOutputListResult{Outputs: []protocol.ToolOutputReference{}}
	if access.GroupID == "" || access.ConversationID == "" || beforeSeq < 0 || limit < 0 || limit > protocol.MaxToolOutputListLimit {
		return result, ErrToolOutputPosition
	}
	if limit == 0 {
		limit = 32
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.output_id, o.message_seq, o.byte_count, o.digest,
		CASE WHEN o.status = 'available' AND o.expires_at <= ? THEN 'expired' ELSE o.status END
		FROM tool_outputs o JOIN sessions s ON s.id = o.conversation_id
		WHERE o.conversation_id = ? AND s.group_id = ? AND o.detail_mode = ? AND `+toolOutputSourceFilter+`
		  AND (? = 0 OR o.message_seq < ?) ORDER BY o.message_seq DESC LIMIT ?`,
		time.Now().UnixMilli(), access.ConversationID, access.GroupID, protocol.FaceDetailModeTransparent, access.TaskEvidence,
		beforeSeq, beforeSeq, limit+1)
	if err != nil {
		return result, fmt.Errorf("list tool outputs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if len(result.Outputs) == limit {
			result.NextBeforeSeq = result.Outputs[limit-1].MessageSeq
			break
		}
		var entry protocol.ToolOutputReference
		if err := rows.Scan(&entry.OutputID, &entry.MessageSeq, &entry.TotalBytes, &entry.Digest, &entry.Status); err != nil {
			return result, fmt.Errorf("read tool output reference: %w", err)
		}
		result.Outputs = append(result.Outputs, entry)
	}
	return result, rows.Err()
}

func toolOutputDigest(content []byte) string {
	digest := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(digest[:])
}
