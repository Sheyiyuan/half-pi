package store

import (
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestSessionUsagePersistsLastTurnAndTotals(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "usage.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "usage-session"
	if err := db.CreateSession(group.ID, id); err != nil {
		t.Fatal(err)
	}
	if zero, err := db.GetSessionUsage(id); err != nil || zero != (protocol.FaceSessionUsage{}) {
		t.Fatalf("initial usage = %+v, %v", zero, err)
	}
	first, err := db.RecordSessionUsage(ctx, id, llm.Usage{InputTokens: 20, CacheReadTokens: 7, CacheWriteTokens: 5, OutputTokens: 4}, 100)
	if err != nil || first.Turns != 1 || first.LastTurn.ContextWindow != 100 {
		t.Fatalf("first turn = %+v, %v", first, err)
	}
	want := protocol.FaceSessionUsage{
		LastTurn:   protocol.FaceUsage{InputTokens: 12, CacheReadTokens: 8, OutputTokens: 3, ContextWindow: 200},
		Cumulative: protocol.FaceUsage{InputTokens: 32, CacheReadTokens: 15, CacheWriteTokens: 5, OutputTokens: 7},
		Turns:      2,
	}
	got, err := db.RecordSessionUsage(ctx, id, llm.Usage{InputTokens: 12, CacheReadTokens: 8, OutputTokens: 3}, 200)
	if err != nil || got != want {
		t.Fatalf("second turn = %+v, %v", got, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.GetSessionUsage(id); err != nil || got != want {
		t.Fatalf("restored usage = %+v, %v", got, err)
	}
}
