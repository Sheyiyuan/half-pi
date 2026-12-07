package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// FaceChatReceipt 保存 Face Chat 的接纳绑定、历史检查点和命令终态。
type FaceChatReceipt struct {
	PrincipalID    string
	RequestID      string
	ConversationID string
	Digest         [sha256.Size]byte
	AcceptedAt     time.Time
	HistorySeq     int
	ResultStatus   protocol.FaceResultStatus
	ResultCode     protocol.FaceErrorCode
	ResultError    string
	CompletedAt    time.Time
}

// CreateFaceChatReceipt 仅在身份与请求标识首次组合时提交接纳。
func (s *Store) CreateFaceChatReceipt(receipt FaceChatReceipt) (bool, error) {
	return insertFaceChatReceipt(s.db, receipt)
}

// CreateFaceChatReceiptWithReportWatermark 在接纳事务内固定该轮可纳入的报告序号上界。
func (s *Store) CreateFaceChatReceiptWithReportWatermark(receipt FaceChatReceipt) (bool, int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, 0, fmt.Errorf("begin Face Chat receipt: %w", err)
	}
	defer tx.Rollback()
	inserted, err := insertFaceChatReceipt(tx, receipt)
	if err != nil || !inserted {
		return inserted, 0, err
	}
	var watermark int64
	if err := tx.QueryRow(conversationReportWatermarkQuery, receipt.ConversationID).Scan(&watermark); err != nil {
		return false, 0, fmt.Errorf("read Face Chat report watermark: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, 0, fmt.Errorf("commit Face Chat receipt: %w", err)
	}
	return true, watermark, nil
}

func insertFaceChatReceipt(db interface {
	Exec(string, ...any) (sql.Result, error)
}, receipt FaceChatReceipt) (bool, error) {
	result, err := db.Exec(`INSERT INTO face_chat_receipts
		(principal_id, request_id, conversation_id, request_digest, accepted_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(principal_id, request_id) DO NOTHING`,
		receipt.PrincipalID, receipt.RequestID, receipt.ConversationID, receipt.Digest[:], receipt.AcceptedAt.UnixMilli())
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
	err := s.db.QueryRow(`SELECT conversation_id, request_digest, accepted_at, history_seq,
		result_status, result_code, result_error, completed_at FROM face_chat_receipts
		WHERE principal_id = ? AND request_id = ?`, principalID, requestID).
		Scan(&receipt.ConversationID, &digest, &acceptedAt, &receipt.HistorySeq,
			&receipt.ResultStatus, &receipt.ResultCode, &receipt.ResultError, &completedAt)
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

// CompleteFaceChatReceipt 提交命令终态，成功回执引用之前提交的 assistant 消息。
func (s *Store) CompleteFaceChatReceipt(principalID string, result protocol.FaceResult, completedAt time.Time) error {
	update, err := s.db.Exec(`UPDATE face_chat_receipts
		SET result_status = ?, result_code = ?, result_error = ?, completed_at = ?
		WHERE principal_id = ? AND request_id = ? AND conversation_id = ?
		AND completed_at = 0 AND (? <> ? OR history_seq > 0)`,
		result.Status, result.ErrorCode, result.Error, completedAt.UnixMilli(),
		principalID, result.RequestID, result.ConversationID, result.Status, protocol.FaceResultSucceeded)
	return requireFaceChatReceiptUpdate(update, err)
}

// ReadFaceChatReply 读取受回执绑定的最终 assistant 消息。
func (s *Store) ReadFaceChatReply(receipt FaceChatReceipt) (string, error) {
	var reply string
	err := s.db.QueryRow(`SELECT content FROM messages
		WHERE session_id = ? AND seq = ? AND request_id = ? AND role = 'assistant'`,
		receipt.ConversationID, receipt.HistorySeq, receipt.RequestID).Scan(&reply)
	if err != nil {
		return "", fmt.Errorf("read Face Chat reply: %w", err)
	}
	return reply, nil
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
