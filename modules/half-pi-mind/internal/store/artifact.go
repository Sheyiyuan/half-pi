package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const (
	// ArtifactUploading 表示正在等待接纳或接收文件。
	ArtifactUploading protocol.ArtifactStatus = "uploading"
	// ArtifactFailed 表示上传中止，未产生可下载的产物。
	ArtifactFailed protocol.ArtifactStatus = "failed"
)

var (
	// ErrArtifactTransition 表示记录已不存在或其状态不允许请求的迁移。
	ErrArtifactTransition = errors.New("artifact state does not permit this transition")
	// ErrArtifactCursor 表示产物分页游标无效或不属于该会话和主体。
	ErrArtifactCursor = errors.New("invalid artifact cursor")
)

// ArtifactRecord 保存 SQLite 中的产物元数据和当前文件回收状态。
type ArtifactRecord struct {
	ID               string
	Direction        protocol.ArtifactDirection
	Status           protocol.ArtifactStatus
	ConversationID   string
	RequestID        string
	RunID            string
	HandID           string
	PrincipalID      string
	Filename         string
	Title            string
	MediaType        string
	SizeBytes        int64
	SHA256           string
	SourcePathDigest string
	StorageRelpath   string
	CreatedAt        time.Time
	ReadyAt          time.Time
	ExpiresAt        time.Time
	DeletedAt        time.Time
}

// Ref 返回 Face 所需的已提交产物元数据，省略内部路径和主体信息。
func (a ArtifactRecord) Ref() protocol.ArtifactRef {
	var previewable bool
	switch a.MediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		previewable = true
	}
	return protocol.ArtifactRef{
		ArtifactID: a.ID, ConversationID: a.ConversationID, Direction: a.Direction, Filename: a.Filename,
		Title: a.Title, MediaType: a.MediaType, SizeBytes: a.SizeBytes, SHA256: a.SHA256,
		HandID: a.HandID, RunID: a.RunID, Previewable: previewable,
		CreatedAt: a.CreatedAt.Format(time.RFC3339Nano), ExpiresAt: a.ExpiresAt.Format(time.RFC3339Nano),
	}
}

// 会话和 run 使用逻辑关联。会话删除后仍须保留产物行，直到 GC 完成磁盘清扫。
func (s *Store) migrateArtifacts() error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS artifacts (
			id                 TEXT PRIMARY KEY,
			direction          TEXT NOT NULL CHECK(direction IN ('hand_to_face', 'face_to_hand')),
			status             TEXT NOT NULL CHECK(status IN ('uploading', 'ready', 'deleted', 'expired', 'failed')),
			conversation_id    TEXT NOT NULL,
			request_id         TEXT NOT NULL DEFAULT '',
			run_id             TEXT NOT NULL DEFAULT '',
			hand_id            TEXT NOT NULL DEFAULT '',
			principal_id       TEXT NOT NULL,
			filename           TEXT NOT NULL,
			title              TEXT NOT NULL DEFAULT '',
			media_type         TEXT NOT NULL,
			size_bytes         INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes >= 0),
			sha256             TEXT NOT NULL DEFAULT '',
			source_path_digest TEXT NOT NULL DEFAULT '',
			storage_relpath    TEXT NOT NULL DEFAULT '',
			created_at         TEXT NOT NULL,
			ready_at           TEXT NOT NULL DEFAULT '',
			expires_at         TEXT NOT NULL,
			deleted_at         TEXT NOT NULL DEFAULT '',
			CHECK(expires_at > created_at),
			CHECK(status <> 'ready' OR
				(length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*' AND ready_at <> '' AND storage_relpath <> ''))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_artifacts_conv_created ON artifacts(conversation_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_artifacts_status_expires ON artifacts(status, expires_at)`,
	} {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("migrate artifacts: %w", err)
		}
	}
	return nil
}

const artifactColumns = `id, direction, status, conversation_id, request_id, run_id, hand_id,
	principal_id, filename, title, media_type, size_bytes, sha256, source_path_digest,
	storage_relpath, created_at, ready_at, expires_at, deleted_at`

const selectArtifact = "SELECT " + artifactColumns + " FROM artifacts"

// CreateArtifactUpload 在现有会话内建立待上传记录。
func (s *Store) CreateArtifactUpload(ctx context.Context, a ArtifactRecord) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO artifacts (`+artifactColumns+`)
		SELECT ?, ?, 'uploading', ?, ?, ?, ?, ?, ?, ?, 'application/octet-stream', 0, '', ?, '', ?, '', ?, ''
		WHERE EXISTS(SELECT 1 FROM sessions WHERE id = ?)`,
		a.ID, a.Direction, a.ConversationID, a.RequestID, a.RunID, a.HandID, a.PrincipalID,
		a.Filename, a.Title, a.SourcePathDigest, artifactTimestamp(a.CreatedAt), artifactTimestamp(a.ExpiresAt), a.ConversationID)
	return checkArtifactUpdate(result, err, "create artifact upload")
}

// ReserveArtifactUpload 记录正在占用的磁盘配额以及文件回收所需的路径。
func (s *Store) ReserveArtifactUpload(ctx context.Context, id string, sizeBytes int64, relpath string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET size_bytes = ?, storage_relpath = ?
		WHERE id = ? AND status = 'uploading' AND storage_relpath = ''
		AND EXISTS(SELECT 1 FROM sessions WHERE id = artifacts.conversation_id)`, sizeBytes, relpath, id)
	return checkArtifactUpdate(result, err, "reserve artifact upload")
}

// GrowFaceArtifactUpload 增加仍在接收的 Face 上传已预留的字节数。
func (s *Store) GrowFaceArtifactUpload(ctx context.Context, id string, currentBytes, newBytes int64) error {
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET size_bytes = ?
		WHERE id = ? AND direction = 'face_to_hand' AND status = 'uploading'
		AND size_bytes = ? AND size_bytes < ? AND storage_relpath <> ''
		AND EXISTS(SELECT 1 FROM sessions WHERE id = artifacts.conversation_id)`, newBytes, id, currentBytes, newBytes)
	return checkArtifactUpdate(result, err, "grow artifact reservation")
}

// CommitArtifactUpload 将已校验并落盘的上传从 uploading 迁移为 ready。
func (s *Store) CommitArtifactUpload(ctx context.Context, id, mediaType, sha256 string, sizeBytes int64, readyAt time.Time) error {
	ready := artifactTimestamp(readyAt)
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET status = 'ready', media_type = ?, sha256 = ?, ready_at = ?
		WHERE id = ? AND status = 'uploading' AND size_bytes = ? AND storage_relpath <> '' AND expires_at > ?
		AND EXISTS(SELECT 1 FROM sessions WHERE id = artifacts.conversation_id)`, mediaType, sha256, ready, id, sizeBytes, ready)
	return checkArtifactUpdate(result, err, "commit artifact upload")
}

// GetArtifact 按 ID 读取产物，包括还未提交的记录。
func (s *Store) GetArtifact(ctx context.Context, id string) (ArtifactRecord, error) {
	a, err := scanArtifact(s.db.QueryRowContext(ctx, selectArtifact+" WHERE id = ?", id))
	if err != nil {
		return ArtifactRecord{}, fmt.Errorf("read artifact: %w", err)
	}
	return a, nil
}

// GetArtifactForConversation 仅查询仍存在的指定会话中由指定主体持有的产物。
func (s *Store) GetArtifactForConversation(ctx context.Context, id, conversationID, principalID string) (ArtifactRecord, error) {
	a, err := scanArtifact(s.db.QueryRowContext(ctx, selectArtifact+` WHERE id = ? AND conversation_id = ? AND principal_id = ?
		AND EXISTS(SELECT 1 FROM sessions WHERE id = artifacts.conversation_id)`, id, conversationID, principalID))
	if err != nil {
		return ArtifactRecord{}, fmt.Errorf("read owned artifact: %w", err)
	}
	return a, nil
}

// ListArtifacts 按创建时间和 ID 倒序分页读取主体在指定会话内可用的产物。
func (s *Store) ListArtifacts(ctx context.Context, conversationID, principalID, cursor string, limit int, now time.Time) ([]ArtifactRecord, string, error) {
	if limit < 0 || limit > protocol.MaxFaceArtifactListLimit {
		return nil, "", ErrArtifactCursor
	}
	if limit == 0 {
		limit = 32
	}
	query := selectArtifact + ` WHERE conversation_id = ? AND principal_id = ? AND status = 'ready' AND expires_at > ?`
	args := []any{conversationID, principalID, artifactTimestamp(now)}
	if cursor != "" {
		var anchor string
		err := s.db.QueryRowContext(ctx, `SELECT created_at FROM artifacts
			WHERE conversation_id = ? AND principal_id = ? AND id = ? AND ready_at <> ''`,
			conversationID, principalID, cursor).Scan(&anchor)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", ErrArtifactCursor
		}
		if err != nil {
			return nil, "", fmt.Errorf("resolve artifact list cursor: %w", err)
		}
		query += ` AND (created_at, id) < (?, ?)`
		args = append(args, anchor, cursor)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY created_at DESC, id DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, "", fmt.Errorf("list artifacts: %w", err)
	}
	records, err := readArtifactRows(rows)
	if err != nil {
		return nil, "", err
	}
	if len(records) > limit {
		return records[:limit], records[limit-1].ID, nil
	}
	return records, "", nil
}

// MarkArtifactDeleted 提前停用已提交的产物，保留元数据用于后续查询。
func (s *Store) MarkArtifactDeleted(ctx context.Context, id string, now time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET status = 'deleted', deleted_at = ?
		WHERE id = ? AND status = 'ready' AND expires_at > ?`, artifactTimestamp(now), id, artifactTimestamp(now))
	return checkArtifactUpdate(result, err, "mark artifact deleted")
}

// MarkArtifactExpired 停用已到期或所属会话已不存在的产物。
func (s *Store) MarkArtifactExpired(ctx context.Context, id string, now time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET status = 'expired'
		WHERE id = ? AND status = 'ready' AND (expires_at <= ? OR
		NOT EXISTS(SELECT 1 FROM sessions WHERE id = artifacts.conversation_id))`, id, artifactTimestamp(now))
	return checkArtifactUpdate(result, err, "mark artifact expired")
}

// MarkArtifactFailed 记录尚未提交的上传失败。
func (s *Store) MarkArtifactFailed(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET status = 'failed' WHERE id = ? AND status = 'uploading'`, id)
	return checkArtifactUpdate(result, err, "mark artifact failed")
}

// ReleaseArtifactStorage 清除已回收的磁盘路径和相应配额占用，保留已提交的元数据。
func (s *Store) ReleaseArtifactStorage(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET storage_relpath = ''
		WHERE id = ? AND status IN ('expired', 'deleted', 'failed')`, id)
	return checkArtifactUpdate(result, err, "release artifact storage")
}

// ArtifactUsedBytes 计算已经写入或为活跃上传保留的会话及总磁盘字节数。
func (s *Store) ArtifactUsedBytes(ctx context.Context, conversationID string) (conversation, total int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN conversation_id = ? THEN size_bytes ELSE 0 END), 0),
		COALESCE(SUM(size_bytes), 0) FROM artifacts WHERE storage_relpath <> ''`, conversationID).Scan(&conversation, &total)
	if err != nil {
		return 0, 0, fmt.Errorf("count artifact disk usage: %w", err)
	}
	return conversation, total, nil
}

// ListIncompleteArtifacts 返回启动时无法恢复的一次性上传。
func (s *Store) ListIncompleteArtifacts(ctx context.Context) ([]ArtifactRecord, error) {
	rows, err := s.db.QueryContext(ctx, selectArtifact+" WHERE status = 'uploading'")
	if err != nil {
		return nil, fmt.Errorf("list incomplete artifacts: %w", err)
	}
	return readArtifactRows(rows)
}

// ListArtifactsForGC 返回到期产物和仍有文件待回收的终态记录。
func (s *Store) ListArtifactsForGC(ctx context.Context, now time.Time) ([]ArtifactRecord, error) {
	rows, err := s.db.QueryContext(ctx, selectArtifact+` WHERE
		(status = 'ready' AND (expires_at <= ? OR NOT EXISTS(SELECT 1 FROM sessions WHERE id = artifacts.conversation_id)))
		OR (status IN ('expired', 'deleted', 'failed') AND storage_relpath <> '')`, artifactTimestamp(now))
	if err != nil {
		return nil, fmt.Errorf("list artifacts for garbage collection: %w", err)
	}
	return readArtifactRows(rows)
}

func checkArtifactUpdate(result sql.Result, err error, operation string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if changed != 1 {
		return ErrArtifactTransition
	}
	return nil
}

func readArtifactRows(rows *sql.Rows) ([]ArtifactRecord, error) {
	defer rows.Close()
	records := make([]ArtifactRecord, 0)
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, fmt.Errorf("scan artifact: %w", err)
		}
		records = append(records, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate artifacts: %w", err)
	}
	return records, nil
}

func scanArtifact(row interface{ Scan(...any) error }) (ArtifactRecord, error) {
	var a ArtifactRecord
	var created, ready, expires, deleted string
	if err := row.Scan(&a.ID, &a.Direction, &a.Status, &a.ConversationID, &a.RequestID, &a.RunID, &a.HandID,
		&a.PrincipalID, &a.Filename, &a.Title, &a.MediaType, &a.SizeBytes, &a.SHA256, &a.SourcePathDigest,
		&a.StorageRelpath, &created, &ready, &expires, &deleted); err != nil {
		return a, err
	}
	a.CreatedAt = parseArtifactTimestamp(created)
	a.ReadyAt = parseArtifactTimestamp(ready)
	a.ExpiresAt = parseArtifactTimestamp(expires)
	a.DeletedAt = parseArtifactTimestamp(deleted)
	return a, nil
}

// 定宽 UTC 时间保证 SQLite 的字符串比较在有或无亚秒精度时顺序一致。
func artifactTimestamp(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func parseArtifactTimestamp(value string) time.Time {
	timestamp, _ := time.Parse(time.RFC3339Nano, value)
	return timestamp
}
