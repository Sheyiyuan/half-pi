package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func TestWorkCancellationMigrationPreservesOldWork(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	first := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	completeWorkFixtureChild(t, db, first, delegation.EvidenceLog)
	queueWorkFixtureStep(t, db, input, record.ID, input.BaselineTaskID, allowed)
	takeover := workControlRequest(readControlWork(t, db, record), "legacy-takeover", work.ControlTakeover)
	paused, err := db.ControlWork(t.Context(), takeover)
	if err != nil || paused.ControlState != work.ControlPaused {
		t.Fatalf("pause historical work: %+v, %v", paused, err)
	}
	// 恢复 F1 前的 CHECK 文本，让含真实步骤、控制和回执的数据库触发启动迁移。
	if _, err := db.db.Exec(`UPDATE sqlite_sequence SET seq = 100 WHERE name = 'works';
		PRAGMA writable_schema=ON;
		UPDATE sqlite_schema SET sql = replace(sql, ', ''cancelled''', '') WHERE name = 'works';
		UPDATE sqlite_schema SET sql = replace(sql, ', ''cancelling''', '') WHERE name = 'work_controls';
		UPDATE sqlite_schema SET sql = replace(sql, ', ''cancel''', '') WHERE name = 'work_control_receipts';
		PRAGMA writable_schema=OFF`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = New(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if replay, err := db.ControlWork(t.Context(), takeover); err != nil || !reflect.DeepEqual(replay, paused) {
		t.Fatalf("migration altered paused work or its historical control receipt: %+v, %v", replay, err)
	}
	input.RequestID = "after-migration"
	newer := admitTestWork(t, db, input)
	var sequence, foreignKeys int
	if err := db.db.QueryRow(`SELECT sequence FROM works WHERE work_id = ?`, newer.ID).Scan(&sequence); err != nil || sequence != 101 {
		t.Fatalf("migration lost work sequence high-water mark: %d, %v", sequence, err)
	}
	if err := db.db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign key enforcement after migration: %d, %v", foreignKeys, err)
	}
	last, next, err := db.ListWorks(t.Context(), input.ConversationID, newer.ID, 1)
	if err != nil || next != "" || len(last) != 1 || last[0].ID != paused.ID {
		t.Fatalf("work cursor after migration: %+v, %q, %v", last, next, err)
	}
	cancelled, err := db.ControlWork(t.Context(), workControlRequest(paused, "migrated-cancel", work.ControlCancel))
	if err != nil || cancelled.Status != work.StatusCancelled || !reflect.DeepEqual(cancelled.Steps, paused.Steps) {
		t.Fatalf("cancel migrated work: %+v, %v", cancelled, err)
	}
	requireWorkReport(t, db, cancelled, reports.OutcomeCancelled)
}
