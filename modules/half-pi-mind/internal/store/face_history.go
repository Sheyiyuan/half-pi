package store

import "fmt"

// VisitFaceMessagesBefore 从最新到最旧读取 Face 历史，直到达到条数上限或访问者停止。
func (s *Store) VisitFaceMessagesBefore(sessionID string, beforeSeq, limit, contentBytes int, includeThinking bool, visit func(Message) bool) (bool, error) {
	reasoning := "''"
	if includeThinking {
		reasoning = "reasoning_content"
	}
	query := `SELECT id, role,  CASE WHEN role = 'tool' THEN '' ELSE COALESCE(substr(CAST(content AS BLOB), 1, ?), '') END,
		request_id, tool_id, aborted, seq, created_at, ` + reasoning + ` FROM messages WHERE session_id = ?`
	args := []any{contentBytes, sessionID}
	if beforeSeq > 0 {
		query += " AND seq < ?"
		args = append(args, beforeSeq)
	}
	query += " ORDER BY seq DESC LIMIT ?"
	rows, err := s.db.Query(query, append(args, limit+1)...)
	if err != nil {
		return false, fmt.Errorf("query Face message history: %w", err)
	}
	defer rows.Close()

	for count := 0; rows.Next(); count++ {
		if count == limit {
			return true, nil
		}
		var message Message
		var aborted int
		var createdAt string
		if err := rows.Scan(&message.ID, &message.Role, &message.Content, &message.RequestID, &message.ToolID,
			&aborted, &message.Seq, &createdAt, &message.ReasoningContent); err != nil {
			return false, fmt.Errorf("scan Face message history: %w", err)
		}
		message.Aborted = aborted != 0
		message.CreatedAt = parseTime(createdAt)
		if !visit(message) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ToolDisplayAnchor 是工具展示历史向前分页的严格顺序边界。
type ToolDisplayAnchor struct {
	CreatedAt int64  `json:"created_at"`
	Ordinal   int64  `json:"ordinal"`
	RequestID string `json:"request_id"`
}

// VisitToolDisplayBefore 从最新到最旧读取工具展示历史，按接收者权限选择详情列。
func (s *Store) VisitToolDisplayBefore(conversationID string, before *ToolDisplayAnchor, limit int, transparent, artifacts bool, visit func(ToolDisplayProjection) bool) (bool, error) {
	details := "args_projection, result_projection"
	version := "projection_version"
	if !transparent {
		details = "'', ''"
		version = "''"
		if artifacts {
			details = "'', CASE WHEN tool IN ('publish_file', 'use_hand') THEN result_projection ELSE '' END"
			version = "CASE WHEN tool IN ('publish_file', 'use_hand') THEN projection_version ELSE '' END"
		}
	}
	query := `SELECT conversation_id, request_id, ordinal, tool, detail_mode, args_digest, args_bytes, args_truncated,
		` + details + `, output_bytes, output_digest, truncated, error_category, success, complete,
		` + version + `, scan_warnings, created_at, completed_at
		FROM tool_display_projections WHERE conversation_id = ?`
	args := []any{conversationID}
	if before != nil {
		query += " AND (created_at, ordinal, request_id) < (?, ?, ?)"
		args = append(args, before.CreatedAt, before.Ordinal, before.RequestID)
	}
	query += " ORDER BY created_at DESC, ordinal DESC, request_id DESC LIMIT ?"
	rows, err := s.db.Query(query, append(args, limit+1)...)
	if err != nil {
		return false, fmt.Errorf("query Face tool history: %w", err)
	}
	defer rows.Close()

	for count := 0; rows.Next(); count++ {
		if count == limit {
			return true, nil
		}
		record, err := scanToolDisplayProjection(rows)
		if err != nil {
			return false, fmt.Errorf("scan Face tool history: %w", err)
		}
		if !visit(record) {
			return true, nil
		}
	}
	return false, rows.Err()
}
