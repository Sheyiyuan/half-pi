package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// ErrProjectValidation 表示项目设置或项目引用无效。
var ErrProjectValidation = errors.New("invalid project settings")

const selectProjects = `SELECT p.id, p.name, p.description, p.default_hand_id, p.default_mode, p.default_model_id,
	p.created_at, p.updated_at, w.hand_id, w.work_dir, w.label
	FROM projects p LEFT JOIN project_workspaces w ON w.project_id = p.id`
const orderProjects = ` ORDER BY p.updated_at DESC, p.id ASC, w.sort_order ASC, w.hand_id ASC, w.work_dir ASC`

// ListProjects 按更新时间返回项目，各项目的工作目录保持配置顺序。
func (s *Store) ListProjects(ctx context.Context) ([]protocol.FaceProject, error) {
	rows, err := s.db.QueryContext(ctx, selectProjects+orderProjects)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	return scanProjects(rows)
}

// GetProject 读取指定项目，项目不存在时返回 nil。
func (s *Store) GetProject(ctx context.Context, id string) (*protocol.FaceProject, error) {
	rows, err := s.db.QueryContext(ctx, selectProjects+` WHERE p.id = ?`+orderProjects, id)
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	projects, err := scanProjects(rows)
	if err != nil || len(projects) == 0 {
		return nil, err
	}
	return &projects[0], nil
}

func scanProjects(rows *sql.Rows) ([]protocol.FaceProject, error) {
	defer rows.Close()
	projects := make([]protocol.FaceProject, 0)
	for rows.Next() {
		var p protocol.FaceProject
		var created, updated int64
		var hand, dir, label sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.DefaultHandID, &p.DefaultMode, &p.DefaultModelID,
			&created, &updated, &hand, &dir, &label); err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		if len(projects) == 0 || projects[len(projects)-1].ID != p.ID {
			p.CreatedAt, p.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
			p.Workspaces = make([]protocol.FaceProjectWorkspace, 0)
			projects = append(projects, p)
		}
		if hand.Valid {
			last := &projects[len(projects)-1]
			last.Workspaces = append(last.Workspaces, protocol.FaceProjectWorkspace{HandID: hand.String, WorkDir: dir.String, Label: label.String})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate projects: %w", err)
	}
	return projects, nil
}

func modelExists(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM llm_models WHERE id = ?)`, id).Scan(&exists); err != nil {
		return false, fmt.Errorf("check project default model: %w", err)
	}
	return exists, nil
}

// UpsertProject 在同一事务保存项目、工作目录顺序及管理审计。
func (s *Store) UpsertProject(ctx context.Context, cmd protocol.FaceProjectUpsert, audit ManagementAudit) (protocol.FaceProject, error) {
	var project protocol.FaceProject
	if err := protocol.ValidateFaceProjectUpsert(cmd); err != nil {
		return project, fmt.Errorf("%w: %w", ErrProjectValidation, err)
	}
	if cmd.Workspaces == nil {
		cmd.Workspaces = []protocol.FaceProjectWorkspace{}
	}
	if cmd.ID == "" {
		id, err := uuid.NewV7()
		if err != nil {
			return project, fmt.Errorf("generate project ID: %w", err)
		}
		cmd.ID = id.String()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return project, fmt.Errorf("begin project upsert: %w", err)
	}
	defer tx.Rollback()
	if cmd.DefaultModelID != "" {
		exists, err := modelExists(ctx, tx, cmd.DefaultModelID)
		if err != nil {
			return project, err
		}
		if !exists {
			return project, fmt.Errorf("%w: default model not found", ErrProjectValidation)
		}
	}
	var created, updated int64
	now := audit.CreatedAt.UnixMilli()
	if err := tx.QueryRowContext(ctx, `INSERT INTO projects
		(id, name, description, default_hand_id, default_mode, default_model_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, description = excluded.description,
			default_hand_id = excluded.default_hand_id, default_mode = excluded.default_mode,
			default_model_id = excluded.default_model_id, updated_at = excluded.updated_at
		RETURNING created_at, updated_at`, cmd.ID, cmd.Name, cmd.Description, cmd.DefaultHandID, cmd.DefaultMode, cmd.DefaultModelID,
		now, now).Scan(&created, &updated); err != nil {
		return project, fmt.Errorf("save project: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_workspaces WHERE project_id = ?`, cmd.ID); err != nil {
		return project, fmt.Errorf("replace project workspaces: %w", err)
	}
	for i, w := range cmd.Workspaces {
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_workspaces (project_id, hand_id, work_dir, label, sort_order)
			VALUES (?, ?, ?, ?, ?)`, cmd.ID, w.HandID, w.WorkDir, w.Label, i); err != nil {
			return project, fmt.Errorf("save project workspace: %w", err)
		}
	}
	audit.TargetID = cmd.ID
	if err := insertManagementAudit(tx, audit); err != nil {
		return project, err
	}
	if err := tx.Commit(); err != nil {
		return project, fmt.Errorf("commit project upsert: %w", err)
	}
	return protocol.FaceProject{
		ID: cmd.ID, Name: cmd.Name, Description: cmd.Description, Workspaces: cmd.Workspaces,
		DefaultHandID: cmd.DefaultHandID, DefaultMode: cmd.DefaultMode, DefaultModelID: cmd.DefaultModelID,
		CreatedAt: time.UnixMilli(created).UTC(), UpdatedAt: time.UnixMilli(updated).UTC(),
	}, nil
}

// DeleteProject 删除项目、解除会话关联并在同一事务写入审计。
func (s *Store) DeleteProject(ctx context.Context, id string, audit ManagementAudit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin project delete: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check deleted project: %w", err)
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.ExecContext(ctx, `UPDATE session_runtime SET snapshot_version = snapshot_version + 1,
		updated_at = ? WHERE session_id IN (SELECT id FROM sessions WHERE project_id = ?)`, audit.CreatedAt.UnixMilli(), id); err != nil {
		return fmt.Errorf("advance detached conversation snapshots: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET project_id = '', updated_at = datetime('now') WHERE project_id = ?`, id); err != nil {
		return fmt.Errorf("detach project conversations: %w", err)
	}
	audit.TargetID = id
	if err := insertManagementAudit(tx, audit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit project delete: %w", err)
	}
	return nil
}
