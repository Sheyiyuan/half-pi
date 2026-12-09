package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// WorkspaceSettings 表示工作区级默认设置。
type WorkspaceSettings struct {
	DefaultMode   string
	ReviewModelID string
}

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

// GetWorkspaceReviewModelID 读取工作区配置的复核模型 ID，缺省时返回空字符串。
func (s *Store) GetWorkspaceReviewModelID(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM workspace_settings WHERE key = 'review_model_id'`).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read workspace review model: %w", err)
	}
	return id, nil
}

// GetWorkspaceSettings 读取同一快照中的工作区默认模式与复核模型。
func (s *Store) GetWorkspaceSettings(ctx context.Context) (WorkspaceSettings, error) {
	return getWorkspaceSettings(ctx, s.db)
}

func getWorkspaceSettings(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (WorkspaceSettings, error) {
	var settings WorkspaceSettings
	err := db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT value FROM workspace_settings WHERE key = 'default_mode'), ''),
		COALESCE((SELECT value FROM workspace_settings WHERE key = 'review_model_id'), '')`).
		Scan(&settings.DefaultMode, &settings.ReviewModelID)
	if err != nil {
		return WorkspaceSettings{}, fmt.Errorf("read workspace settings: %w", err)
	}
	if !protocol.ValidFaceSecurityMode(settings.DefaultMode) {
		settings.DefaultMode = "normal"
	}
	return settings, nil
}

// UpdateWorkspaceSettings 合并工作区设置，并在同一事务中写入管理审计。
func (s *Store) UpdateWorkspaceSettings(ctx context.Context, cmd protocol.FaceSettingsSet, audit ManagementAudit) (WorkspaceSettings, error) {
	if cmd.DefaultMode == nil && cmd.ReviewModelID == nil {
		return WorkspaceSettings{}, fmt.Errorf("%w: at least one workspace setting is required", ErrModelSettings)
	}
	if cmd.DefaultMode != nil && !protocol.ValidFaceSecurityMode(*cmd.DefaultMode) {
		return WorkspaceSettings{}, fmt.Errorf("%w: invalid workspace default mode", ErrModelSettings)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkspaceSettings{}, fmt.Errorf("begin workspace settings update: %w", err)
	}
	defer tx.Rollback()

	audit.TargetType = "workspace_setting"
	if cmd.DefaultMode != nil {
		if err := upsertWorkspaceSetting(ctx, tx, "default_mode", *cmd.DefaultMode, audit.CreatedAt); err != nil {
			return WorkspaceSettings{}, err
		}
		audit.TargetID = "default_mode"
	}
	if cmd.ReviewModelID != nil {
		id := *cmd.ReviewModelID
		if id != "" {
			if _, err := lookupLLMModel(ctx, tx, id); errors.Is(err, sql.ErrNoRows) {
				return WorkspaceSettings{}, fmt.Errorf("%w: review model does not exist", ErrModelSettings)
			} else if err != nil {
				return WorkspaceSettings{}, fmt.Errorf("look up workspace review model: %w", err)
			}
		}
		if err := upsertWorkspaceSetting(ctx, tx, "review_model_id", id, audit.CreatedAt); err != nil {
			return WorkspaceSettings{}, err
		}
		audit.TargetID = "review_model_id"
		if cmd.DefaultMode != nil {
			audit.TargetID = "workspace_settings"
		}
	}
	if err := insertManagementAudit(tx, audit); err != nil {
		return WorkspaceSettings{}, err
	}
	settings, err := getWorkspaceSettings(ctx, tx)
	if err != nil {
		return WorkspaceSettings{}, err
	}
	if err := tx.Commit(); err != nil {
		return WorkspaceSettings{}, fmt.Errorf("commit workspace settings update: %w", err)
	}
	return settings, nil
}

func upsertWorkspaceSetting(ctx context.Context, tx *sql.Tx, key, value string, updatedAt time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO workspace_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, updatedAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("write workspace setting %s: %w", key, err)
	}
	return nil
}
