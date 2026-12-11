package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func TestStoreRemoteTaskPrincipalPersistenceAndReconcileIsolation(t *testing.T) {
	db, err := New(filepath.Join(t.TempDir(), "principal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "sess-principal"
	if err := db.CreateSession(group.ID, sessionID); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Millisecond)
	tasks := []remoteexec.Task{
		{
			TaskID: "task-old", SessionID: sessionID, HandID: "shared-hand", HandPrincipalID: "principal-old",
			Tool: "exec_command", ArgsDigest: "d1", Status: protocol.TaskRunning, CreatedAt: now, UpdatedAt: now, Stale: true,
		},
		{
			TaskID: "task-legacy", SessionID: sessionID, HandID: "shared-hand", HandPrincipalID: "",
			Tool: "exec_command", ArgsDigest: "d2", Status: protocol.TaskRunning, CreatedAt: now, UpdatedAt: now, Stale: true,
		},
		{
			TaskID: "task-new", SessionID: sessionID, HandID: "shared-hand", HandPrincipalID: "principal-new",
			Tool: "exec_command", ArgsDigest: "d3", Status: protocol.TaskRunning, CreatedAt: now, UpdatedAt: now, Stale: true,
		},
	}
	for _, task := range tasks {
		if err := db.CreateRemoteTask(task); err != nil {
			t.Fatalf("CreateRemoteTask(%s): %v", task.TaskID, err)
		}
	}

	loaded, err := db.GetRemoteTask("task-old")
	if err != nil || loaded.HandPrincipalID != "principal-old" {
		t.Fatalf("GetRemoteTask(task-old) = %+v, %v", loaded, err)
	}

	ctx := context.Background()
	candidate, ok, err := db.NextTaskReconciliation(ctx, "shared-hand", "principal-new")
	if err != nil || !ok || candidate.TaskID != "task-new" {
		t.Fatalf("NextTaskReconciliation(principal-new) = %+v, %t, %v", candidate, ok, err)
	}
	if _, ok, err := db.NextTaskReconciliation(ctx, "shared-hand", "principal-other"); err != nil || ok {
		t.Fatalf("NextTaskReconciliation(principal-other) = %t, %v; want false", ok, err)
	}
	if _, ok, err := db.NextTaskReconciliation(ctx, "shared-hand", ""); err != nil || ok {
		t.Fatalf("NextTaskReconciliation(empty) = %t, %v; want false", ok, err)
	}

	// Schedule 和 Wake 必须严格按 hand_principal_id 隔离。
	future := now.Add(time.Hour)
	if err := db.ScheduleTaskReconciliation(ctx, "task-old", "shared-hand", "principal-old", future, 2); err != nil {
		t.Fatal(err)
	}
	if err := db.ScheduleTaskReconciliation(ctx, "task-new", "shared-hand", "principal-new", future, 2); err != nil {
		t.Fatal(err)
	}
	if err := db.WakeTaskReconciliations(ctx, "shared-hand", "principal-new", now); err != nil {
		t.Fatal(err)
	}
	oldCandidate, ok, err := db.NextTaskReconciliation(ctx, "shared-hand", "principal-old")
	if err != nil || !ok || !oldCandidate.DueAt.Equal(future) || oldCandidate.Failures != 2 {
		t.Fatalf("old principal task should not be woken by new principal: %+v, %t, %v", oldCandidate, ok, err)
	}
	newCandidate, ok, err := db.NextTaskReconciliation(ctx, "shared-hand", "principal-new")
	if err != nil || !ok || !newCandidate.DueAt.Equal(now) || newCandidate.Failures != 0 {
		t.Fatalf("new principal task should be woken: %+v, %t, %v", newCandidate, ok, err)
	}

	// CommitRemoteTask 不允许篡改 HandPrincipalID。
	tampered := loaded
	tampered.HandPrincipalID = "principal-new"
	if _, err := db.CommitRemoteTask(ctx, tampered, remoteexec.TaskObservationLocal); err == nil {
		t.Fatal("expected CommitRemoteTask to reject HandPrincipalID mutation")
	}
}
