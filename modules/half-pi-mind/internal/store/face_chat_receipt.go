package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// FaceChatReceipt 保存 Face Chat 的接纳绑定、历史检查点和命令终态。
type FaceChatReceipt struct {
	PrincipalID    string
	RequestID      string
	ConversationID string
	ChatID         string
	Digest         [sha256.Size]byte
	AcceptedAt     time.Time
	HistorySeq     int
	HistoryAborted bool
	ResultStatus   protocol.FaceResultStatus
	ResultCode     protocol.FaceErrorCode
	ResultError    string
	CompletedAt    time.Time
}

// CreateFaceChatReceipt 仅在身份与请求标识首次组合时提交接纳。
func (s *Store) CreateFaceChatReceipt(receipt FaceChatReceipt) (bool, error) {
	return insertFaceChatReceipt(s.db, receipt)
}

// CreateFaceChatReceiptWithReportWatermark 在接纳事务内固定会话关联 ID 和报告序号上界。
func (s *Store) CreateFaceChatReceiptWithReportWatermark(receipt FaceChatReceipt) (string, int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", 0, fmt.Errorf("begin Face Chat receipt: %w", err)
	}
	defer tx.Rollback()
	receipt.ChatID = receipt.RequestID
	for {
		var inUse bool
		err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM face_chat_receipts WHERE conversation_id = ? AND chat_id = ? AND chat_id <> '') OR
			EXISTS(SELECT 1 FROM face_chat_receipts WHERE conversation_id = ? AND request_id = ? AND chat_id = '') OR
			EXISTS(SELECT 1 FROM messages WHERE session_id = ? AND request_id = ?) OR
			EXISTS(SELECT 1 FROM tool_display_projections WHERE conversation_id = ? AND request_id = ?)`,
			receipt.ConversationID, receipt.ChatID, receipt.ConversationID, receipt.ChatID,
			receipt.ConversationID, receipt.ChatID, receipt.ConversationID, receipt.ChatID).Scan(&inUse)
		if err != nil {
			return "", 0, fmt.Errorf("reserve Face Chat correlation ID: %w", err)
		}
		if !inUse && !strings.HasPrefix(receipt.ChatID, "\x00") {
			break
		}
		receipt.ChatID, err = protocol.NewMsgID()
		if err != nil {
			return "", 0, fmt.Errorf("create Face Chat correlation ID: %w", err)
		}
	}
	inserted, err := insertFaceChatReceipt(tx, receipt)
	if err != nil || !inserted {
		return "", 0, err
	}
	var watermark int64
	if err := tx.QueryRow(conversationReportWatermarkQuery, receipt.ConversationID).Scan(&watermark); err != nil {
		return "", 0, fmt.Errorf("read Face Chat report watermark: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", 0, fmt.Errorf("commit Face Chat receipt: %w", err)
	}
	return receipt.ChatID, watermark, nil
}

func insertFaceChatReceipt(db interface {
	Exec(string, ...any) (sql.Result, error)
}, receipt FaceChatReceipt) (bool, error) {
	result, err := db.Exec(`INSERT INTO face_chat_receipts
		(principal_id, request_id, conversation_id, request_digest, accepted_at, chat_id)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(principal_id, request_id) DO NOTHING`,
		receipt.PrincipalID, receipt.RequestID, receipt.ConversationID, receipt.Digest[:], receipt.AcceptedAt.UnixMilli(), receipt.ChatID)
	if err != nil {
		return false, fmt.Errorf("create Face Chat receipt: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count created Face Chat receipts: %w", err)
	}
	return affected == 1, nil
}

// GetFaceChatReceipt 按稳定身份与请求标识读取回执。
func (s *Store) GetFaceChatReceipt(principalID, requestID string) (*FaceChatReceipt, error) {
	receipt := FaceChatReceipt{PrincipalID: principalID, RequestID: requestID}
	var digest []byte
	var acceptedAt, completedAt int64
	err := s.db.QueryRow(`SELECT r.conversation_id, r.request_digest, r.accepted_at, r.history_seq, COALESCE(NULLIF(r.chat_id, ''), r.request_id),
		r.result_status, r.result_code, r.result_error, r.completed_at,
		EXISTS(SELECT 1 FROM messages m WHERE m.session_id = r.conversation_id AND m.seq = r.history_seq
			AND m.request_id = COALESCE(NULLIF(r.chat_id, ''), r.request_id) AND m.role = 'assistant' AND m.aborted <> 0)
		FROM face_chat_receipts r WHERE r.principal_id = ? AND r.request_id = ?`, principalID, requestID).
		Scan(&receipt.ConversationID, &digest, &acceptedAt, &receipt.HistorySeq, &receipt.ChatID,
			&receipt.ResultStatus, &receipt.ResultCode, &receipt.ResultError, &completedAt, &receipt.HistoryAborted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Face Chat receipt: %w", err)
	}
	if len(digest) != len(receipt.Digest) {
		return nil, fmt.Errorf("invalid stored Face Chat request digest length")
	}
	copy(receipt.Digest[:], digest)
	receipt.AcceptedAt = time.UnixMilli(acceptedAt).UTC()
	if completedAt != 0 {
		receipt.CompletedAt = time.UnixMilli(completedAt).UTC()
	}
	return &receipt, nil
}

// CompleteFaceChatReceipt 提交命令终态，并确认随中断回复一同提交的取消回执。
func (s *Store) CompleteFaceChatReceipt(principalID string, result protocol.FaceResult, completedAt time.Time) error {
	update, err := s.db.Exec(`UPDATE face_chat_receipts
		SET result_status = ?, result_code = ?, result_error = ?, completed_at = ?
		WHERE principal_id = ? AND request_id = ? AND conversation_id = ?
		AND completed_at = 0 AND (? <> ? OR (history_seq > 0 AND EXISTS(SELECT 1 FROM messages m
			WHERE m.session_id = conversation_id AND m.seq = history_seq
			AND m.request_id = COALESCE(NULLIF(chat_id, ''), face_chat_receipts.request_id)
			AND m.role = 'assistant' AND m.aborted = 0)))`,
		result.Status, result.ErrorCode, result.Error, completedAt.UnixMilli(),
		principalID, result.RequestID, result.ConversationID, result.Status, protocol.FaceResultSucceeded)
	err = requireFaceChatReceiptUpdate(update, err)
	if err == nil || result.Status != protocol.FaceResultCancelled {
		return err
	}
	receipt, lookupErr := s.GetFaceChatReceipt(principalID, result.RequestID)
	if lookupErr != nil {
		return errors.Join(err, lookupErr)
	}
	if receipt != nil && receipt.ConversationID == result.ConversationID && receipt.HistoryAborted && !receipt.CompletedAt.IsZero() &&
		receipt.ResultStatus == result.Status && receipt.ResultCode == result.ErrorCode && receipt.ResultError == result.Error {
		return nil
	}
	return err
}

// ReadFaceChatReply 读取受回执绑定的最终 assistant 消息。
func (s *Store) ReadFaceChatReply(receipt FaceChatReceipt) (string, error) {
	var reply string
	err := s.db.QueryRow(`SELECT content FROM messages
		WHERE session_id = ? AND seq = ? AND request_id = ? AND role = 'assistant'`,
		receipt.ConversationID, receipt.HistorySeq, receipt.ChatID).Scan(&reply)
	if err != nil {
		return "", fmt.Errorf("read Face Chat reply: %w", err)
	}
	return reply, nil
}

// OwnsFaceChatID 判断会话关联 ID 是否属于当前主体的 Chat 回执。
func (s *Store) OwnsFaceChatID(principalID, conversationID, chatID string) (bool, error) {
	var owns bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM face_chat_receipts WHERE principal_id = ? AND conversation_id = ?
		AND (chat_id = ? OR (chat_id = '' AND request_id = ?)))`, principalID, conversationID, chatID, chatID).Scan(&owns)
	return owns, err
}

func requireFaceChatReceiptUpdate(result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("update Face Chat receipt: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated Face Chat receipts: %w", err)
	}
	if affected != 1 {
		return fmt.Errorf("Face Chat receipt state changed or is unavailable")
	}
	return nil
}
