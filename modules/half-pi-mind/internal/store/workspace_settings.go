package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// GetWorkspaceDefaultMode 读取新会话的默认模式，无有效值时返回 normal。
func (s *Store) GetWorkspaceDefaultMode(ctx context.Context) (string, error) {
	return getWorkspaceDefaultMode(ctx, s.db)
}

func getWorkspaceDefaultMode(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (string, error) {
	var mode string
	err := db.QueryRowContext(ctx, `SELECT value FROM workspace_settings WHERE key = 'default_mode'`).Scan(&mode)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read workspace default mode: %w", err)
	}
	if !protocol.ValidFaceSecurityMode(mode) {
		mode = "normal"
	}
	return mode, nil
}

// SetWorkspaceDefaultMode 在同一事务保存默认模式及其管理审计。
func (s *Store) SetWorkspaceDefaultMode(ctx context.Context, mode string, audit ManagementAudit) (string, error) {
	if !protocol.ValidFaceSecurityMode(mode) {
		return "", fmt.Errorf("%w: invalid workspace default mode", ErrModelSettings)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin workspace settings update: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO workspace_settings (key, value, updated_at)
		VALUES ('default_mode', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, mode, audit.CreatedAt.UnixMilli()); err != nil {
		return "", fmt.Errorf("write workspace default mode: %w", err)
	}
	if err := insertManagementAudit(tx, audit); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit workspace default mode: %w", err)
	}
	return mode, nil
}
