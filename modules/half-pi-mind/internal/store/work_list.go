package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

const maxWorkListLimit = 20

// ListWorks 按持久接纳顺序倒序读取会话工作，续页游标是当前页末项的工作 ID。
func (s *Store) ListWorks(ctx context.Context, conversationID, before string, limit int) ([]work.Record, string, error) {
	if !validReportEvidenceID(conversationID) || (before != "" && !validReportEvidenceID(before)) ||
		limit < 0 || limit > maxWorkListLimit {
		return nil, "", work.ErrInvalid
	}
	if limit == 0 {
		limit = maxWorkListLimit
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, "", fmt.Errorf("begin work list: %w", err)
	}
	defer tx.Rollback()
	query := selectWork + ` WHERE works.conversation_id = ?`
	args := []any{conversationID}
	if before != "" {
		var anchor int64
		err := tx.QueryRowContext(ctx, `SELECT w.sequence FROM works w JOIN sessions s
			ON s.id = w.conversation_id AND s.group_id = w.group_id
			WHERE w.conversation_id = ? AND w.work_id = ?`, conversationID, before).Scan(&anchor)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", work.ErrInvalid
		}
		if err != nil {
			return nil, "", fmt.Errorf("read work list cursor: %w", err)
		}
		query += ` AND works.sequence < ?`
		args = append(args, anchor)
	}
	rows, err := tx.QueryContext(ctx, query+` ORDER BY works.sequence DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, "", fmt.Errorf("list works: %w", err)
	}
	records, err := readWorkRows(rows)
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(records) > limit {
		records = records[:limit]
		next = records[limit-1].ID
	}
	for i, record := range records {
		records[i], err = loadWorkSteps(ctx, tx, record)
		if err != nil {
			return nil, "", err
		}
	}
	return records, next, nil
}

func readWorkRows(rows *sql.Rows) ([]work.Record, error) {
	defer rows.Close()
	records := make([]work.Record, 0)
	for rows.Next() {
		record, err := scanWork(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate work rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close work rows: %w", err)
	}
	return records, nil
}
