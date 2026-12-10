package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// Session 是持久化 conversation 的权威元数据。
type Session struct {
	ProjectID          string
	ModelID            string
	ReasoningEffort    string
	ContextWindow      int
	ID                 string
	GroupID            string
	Name               string
	Description        string
	SoulPath           string
	Mode               string
	ActiveHand         string
	ActiveWorkspaceDir string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// CreateSession 创建一个未命名 conversation。
func (s *Store) CreateSession(groupID, id string) error {
	return s.CreateSessionNamed(groupID, id, "")
}

// CreateSessionNamed 创建一个带可选名称的 conversation。
func (s *Store) CreateSessionNamed(groupID, id, name string) error {
	return s.CreateSessionWithActiveHand(groupID, id, name, "")
}

// CreateSessionWithActiveHand 原子创建 conversation 及其可选 active Hand。
func (s *Store) CreateSessionWithActiveHand(groupID, id, name, activeHand string) error {
	return s.CreateSessionWithOptions(CreateSessionOptions{GroupID: groupID, ID: id, Name: name, ActiveHand: activeHand})
}

// CreateSessionOptions 指定新会话的工作区和初始设置。
type CreateSessionOptions struct {
	GroupID            string
	ID                 string
	Name               string
	ActiveHand         string
	ActiveWorkspaceDir string
	Mode               string
	ModelID            string
	ProjectID          string
}

// CreateSessionWithOptions 在同一事务解析继承设置并创建会话。
func (s *Store) CreateSessionWithOptions(options CreateSessionOptions) error {
	ctx := context.Background()
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin create session: %w", err)
	}
	defer tx.Rollback()
	if options.ProjectID != "" {
		var hand, mode, model string
		err := tx.QueryRowContext(ctx, `SELECT default_hand_id, default_mode, default_model_id
			FROM projects WHERE id = ?`, options.ProjectID).Scan(&hand, &mode, &model)
		if err == sql.ErrNoRows {
			return fmt.Errorf("%w: project not found", ErrProjectValidation)
		}
		if err != nil {
			return fmt.Errorf("read project defaults: %w", err)
		}
		if options.ActiveHand == "" {
			options.ActiveHand = hand
		}
		if options.Mode == "" {
			options.Mode = mode
		}
		if options.ModelID == "" && model != "" {
			exists, err := modelExists(ctx, tx, model)
			if err != nil {
				return err
			}
			if exists {
				options.ModelID = model
			}
		}
	}
	if options.Mode == "" {
		options.Mode, err = getWorkspaceDefaultMode(ctx, tx)
		if err != nil {
			return err
		}
	}
	if !protocol.ValidFaceSecurityMode(options.Mode) {
		return fmt.Errorf("invalid session mode %q", options.Mode)
	}
	if _, err := tx.Exec(
		`INSERT INTO sessions (id, group_id, name, active_hand, active_workspace_dir, mode, model_id, project_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, datetime('now'), datetime('now'))`,
		options.ID, options.GroupID, options.Name, options.ActiveHand, strings.TrimSpace(options.ActiveWorkspaceDir), options.Mode, options.ModelID, options.ProjectID,
	); err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO session_runtime (session_id, updated_at) VALUES (?, ?)`, options.ID, time.Now().UTC().UnixMilli()); err != nil {
		return fmt.Errorf("create session runtime: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create session: %w", err)
	}
	return nil
}

// GetSession 按 ID 返回 conversation，不存在时返回 nil。
func (s *Store) GetSession(id string) (*Session, error) {
	return getSession(s.db, id)
}

// ListSessions 返回 group 内的 conversation，按最近更新时间倒序排列。
func (s *Store) ListSessions(groupID string) ([]Session, error) {
	return listSessions(s.db, groupID)
}

// UpdateSessionName 更新 conversation 名称。
func (s *Store) UpdateSessionName(id, name string) error {
	result, err := s.db.Exec(`UPDATE sessions SET name = ?, updated_at = datetime('now') WHERE id = ?`, name, id)
	if err != nil {
		return fmt.Errorf("update session name: %w", err)
	}
	return requireSessionUpdated(result, id)
}

// SetSessionMode 更新 conversation 安全模式。
func (s *Store) SetSessionMode(id, mode string) error {
	switch mode {
	case "trust", "ai_review":
		mode = "review"
	case "strict", "normal", "review", "yolo":
	default:
		return fmt.Errorf("invalid session mode %q", mode)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin update session mode: %w", err)
	}
	defer tx.Rollback()
	var current string
	if err := tx.QueryRow(`SELECT mode FROM sessions WHERE id = ?`, id).Scan(&current); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("session %q not found", id)
		}
		return fmt.Errorf("read session mode: %w", err)
	}
	if current == mode {
		return nil
	}
	result, err := tx.Exec(`UPDATE sessions SET mode = ?, updated_at = datetime('now') WHERE id = ?`, mode, id)
	if err != nil {
		return fmt.Errorf("update session mode: %w", err)
	}
	if err := requireSessionUpdated(result, id); err != nil {
		return err
	}
	result, err = tx.Exec(`UPDATE session_runtime SET history_view_generation = history_view_generation + 1,
		snapshot_version = snapshot_version + 1, updated_at = ? WHERE session_id = ?`, time.Now().UTC().UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("advance mode generation: %w", err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return fmt.Errorf("advance mode generation: runtime unavailable")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit session mode: %w", err)
	}
	return nil
}

// GetMessageCount returns the number of messages in a session.
func (s *Store) GetMessageCount(sessionID string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id = ?`, sessionID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count messages: %w", err)
	}
	return count, nil
}

func getSession(db *sql.DB, id string) (*Session, error) {
	row := db.QueryRow(
		`SELECT id, group_id, name, description, soul_path, mode, active_hand, active_workspace_dir, model_id, reasoning_effort, context_window, project_id, created_at, updated_at
		 FROM sessions WHERE id = ?`, id,
	)
	var sess Session
	var createdAt, updatedAt string
	err := row.Scan(
		&sess.ID, &sess.GroupID, &sess.Name, &sess.Description, &sess.SoulPath,
		&sess.Mode, &sess.ActiveHand, &sess.ActiveWorkspaceDir, &sess.ModelID, &sess.ReasoningEffort, &sess.ContextWindow, &sess.ProjectID, &createdAt, &updatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	sess.CreatedAt = parseTime(createdAt)
	sess.UpdatedAt = parseTime(updatedAt)
	return &sess, nil
}

func listSessions(db *sql.DB, groupID string) ([]Session, error) {
	rows, err := db.Query(
		`SELECT id, group_id, name, description, soul_path, mode, active_hand, active_workspace_dir, model_id, reasoning_effort, context_window, project_id, created_at, updated_at
		 FROM sessions WHERE group_id = ? ORDER BY updated_at DESC, id DESC`, groupID,
	)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	var sessions []Session
	for rows.Next() {
		var sess Session
		var createdAt, updatedAt string
		if err := rows.Scan(
			&sess.ID, &sess.GroupID, &sess.Name, &sess.Description, &sess.SoulPath,
			&sess.Mode, &sess.ActiveHand, &sess.ActiveWorkspaceDir, &sess.ModelID, &sess.ReasoningEffort, &sess.ContextWindow, &sess.ProjectID, &createdAt, &updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		sess.CreatedAt = parseTime(createdAt)
		sess.UpdatedAt = parseTime(updatedAt)
		sessions = append(sessions, sess)
	}
	return sessions, rows.Err()
}

// FindSessionsByPrefix 返回 group 内 ID 前缀匹配的所有会话（忽略 UUID 中的 `-` 分隔符）。
func (s *Store) FindSessionsByPrefix(groupID, prefix string) ([]Session, error) {
	all, err := s.ListSessions(groupID)
	if err != nil {
		return nil, err
	}
	normalized := strings.ReplaceAll(prefix, "-", "")
	var matches []Session
	for _, sess := range all {
		id := strings.ReplaceAll(sess.ID, "-", "")
		if strings.HasPrefix(id, normalized) {
			matches = append(matches, sess)
		}
	}
	return matches, nil
}

// SetActiveHand 设置会话默认 Hand。
func (s *Store) SetActiveHand(sessionID, handID string) error {
	res, err := s.db.Exec("UPDATE sessions SET active_hand = ?, updated_at = datetime('now') WHERE id = ?", handID, sessionID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("session %q not found", sessionID)
	}
	return nil
}

func requireSessionUpdated(result sql.Result, sessionID string) error {
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read updated session count: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("session %q not found", sessionID)
	}
	return nil
}

// GetActiveHand 读取会话默认 Hand。列不存在或 session 不存在时返回空字符串。
func (s *Store) GetActiveHand(sessionID string) (string, error) {
	var handID string
	err := s.db.QueryRow("SELECT active_hand FROM sessions WHERE id = ?", sessionID).Scan(&handID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return handID, err
}

// SetActiveWorkspaceDir 设置会话可选的活动工作区目录（空字符串表示回退到 Hand 默认 work_dir）。
func (s *Store) SetActiveWorkspaceDir(sessionID, workspaceDir string) error {
	res, err := s.db.Exec("UPDATE sessions SET active_workspace_dir = ?, updated_at = datetime('now') WHERE id = ?",
		strings.TrimSpace(workspaceDir), sessionID)
	if err != nil {
		return err
	}
	return requireSessionUpdated(res, sessionID)
}

// GetActiveWorkspaceDir 读取会话可选的活动工作区目录。session 不存在时返回空字符串。
func (s *Store) GetActiveWorkspaceDir(sessionID string) (string, error) {
	var dir string
	err := s.db.QueryRow("SELECT active_workspace_dir FROM sessions WHERE id = ?", sessionID).Scan(&dir)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return dir, err
}
