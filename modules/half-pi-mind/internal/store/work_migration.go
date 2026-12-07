package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

func (s *Store) migrateWorkCancellation() (returnErr error) {
	var schema string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = 'works'`).Scan(&schema); err != nil {
		return fmt.Errorf("read work schema: %w", err)
	}
	if strings.Contains(schema, "'cancelled'") {
		return nil
	}

	// 重建含 CHECK 约束的表，保留步骤、尝试、控制回执和分页序号。
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open work migration connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return fmt.Errorf("suspend foreign keys for work migration: %w", err)
	}
	defer func() {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("restore foreign keys after work migration: %w", err))
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin work migration: %w", err)
	}
	defer tx.Rollback()
	var sequence int64
	if err := tx.QueryRow(`SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'works'), 0)`).Scan(&sequence); err != nil {
		return fmt.Errorf("read work sequence for migration: %w", err)
	}
	for _, table := range []struct{ name, schema string }{
		{"works", workRecordsSchema}, {"work_controls", workControlsSchema}, {"work_control_receipts", workReceiptsSchema},
	} {
		next := table.name + "_next"
		for _, statement := range []string{
			strings.Replace(table.schema, "IF NOT EXISTS "+table.name, next, 1),
			"INSERT INTO " + next + " SELECT * FROM " + table.name,
			"DROP TABLE " + table.name,
			"ALTER TABLE " + next + " RENAME TO " + table.name,
		} {
			if _, err := tx.Exec(statement); err != nil {
				return fmt.Errorf("rebuild %s for work cancellation: %w", table.name, err)
			}
		}
	}
	if _, err := tx.Exec(`UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = 'works'`, sequence); err != nil {
		return fmt.Errorf("restore work sequence: %w", err)
	}
	if _, err := tx.Exec(workSchema); err != nil {
		return fmt.Errorf("restore work indexes: %w", err)
	}
	for _, table := range []string{"works", "work_steps", "work_attempts", "work_controls", "work_control_receipts"} {
		var name string
		var rowID, referenceID int64
		var parent string
		err := tx.QueryRow("PRAGMA foreign_key_check("+table+")").Scan(&name, &rowID, &parent, &referenceID)
		if !errors.Is(err, sql.ErrNoRows) {
			if err != nil {
				return fmt.Errorf("verify %s after work migration: %w", table, err)
			}
			return fmt.Errorf("verify %s after work migration: row %d violates %s foreign key %d", name, rowID, parent, referenceID)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit work migration: %w", err)
	}
	return nil
}
