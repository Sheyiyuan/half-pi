package conversation

import (
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestProjectContextFollowsConversationAssociation(t *testing.T) {
	m, db := newTestManager(t)
	model := &recordingProvider{content: "done"}
	m.config.Provider = model
	audit := store.ManagementAudit{
		RequestID: "create-project", Source: "face", Actor: "fixture",
		Operation: protocol.TypeFaceProjectUpsert, TargetType: "project", Status: "succeeded", CreatedAt: time.Now(),
	}
	project, err := db.UpsertProject(t.Context(), protocol.FaceProjectUpsert{
		Name: "A & B", Workspaces: []protocol.FaceProjectWorkspace{
			{HandID: "local-dev", WorkDir: "/repo/<first>", Label: "one & two"},
			{HandID: "remote", WorkDir: "/other"},
		},
	}, audit)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := m.CreateWithOptions(CreateOptions{Name: "test", ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = actor.Chat(t.Context(), "start"); err != nil {
		t.Fatal(err)
	}
	message := model.request.Messages[len(model.request.Messages)-1].Content
	for _, fragment := range []string{
		"<runtime_context>", `<project name="A &amp; B">`, `<workspace hand_id="local-dev" workdir="/repo/&lt;first&gt;" label="one &amp; two"/>`,
		`<workspace hand_id="remote" workdir="/other"/>`, "</project>",
	} {
		if !strings.Contains(message, fragment) {
			t.Errorf("runtime context missing %q: %s", fragment, message)
		}
	}
	audit.Operation, audit.TargetID = protocol.TypeFaceProjectDelete, project.ID
	if err := db.DeleteProject(t.Context(), project.ID, audit); err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Chat(t.Context(), "continue"); err != nil {
		t.Fatal(err)
	}
	message = model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(message, "<runtime_context>") || strings.Contains(message, "<project") || strings.Contains(message, "<workspace ") {
		t.Fatalf("detached runtime context = %q", message)
	}
}

func TestSetModelSettingsSynchronizesPersistedMode(t *testing.T) {
	m, db := newTestManager(t)
	actor, err := m.Create("settings")
	if err != nil {
		t.Fatal(err)
	}
	id := actor.Core().SessionID()
	ctx := t.Context()
	before, err := db.GetSessionRuntime(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	mode := "strict"
	result, err := m.SetModelSettings(ctx, protocol.FaceConversationSettingsSet{RequestID: "strict", ConversationID: id, Mode: &mode}, store.ManagementAudit{
		RequestID: "strict", Source: "face", Actor: "fixture", TargetType: "conversation", TargetID: id,
		Operation: protocol.TypeFaceConversationSettingsSet, Status: "succeeded", CreatedAt: time.Now(),
	})
	if err != nil || result.Mode != mode || actor.Core().SecurityMode() != mode {
		t.Fatalf("mode update = %+v, %v, core mode = %q", result, err, actor.Core().SecurityMode())
	}
	session, err := db.GetSession(id)
	if err != nil || session == nil || session.Mode != mode {
		t.Fatalf("persisted mode = %+v, %v", session, err)
	}
	after, err := db.GetSessionRuntime(ctx, id)
	if err != nil || after.HistoryViewGeneration != before.HistoryViewGeneration+1 || after.SnapshotVersion != before.SnapshotVersion+1 {
		t.Fatalf("mode generations = %+v, %v", after, err)
	}
}

func TestActiveWorkspaceDirReflectedInRuntimeContext(t *testing.T) {
	m, _ := newTestManager(t)
	model := &recordingProvider{content: "done"}
	m.config.Provider = model

	actor, err := m.Create("workspace-dir")
	if err != nil {
		t.Fatal(err)
	}
	id := actor.Core().SessionID()
	ctx := t.Context()

	subDir := "/workspace/subproject"
	result, err := m.SetModelSettings(ctx, protocol.FaceConversationSettingsSet{
		RequestID: "set-ws", ConversationID: id, ActiveWorkspaceDir: &subDir,
	}, store.ManagementAudit{
		RequestID: "set-ws", Source: "face", Actor: "fixture", TargetType: "conversation", TargetID: id,
		Operation: protocol.TypeFaceConversationSettingsSet, Status: "succeeded", CreatedAt: time.Now(),
	})
	if err != nil || result.ActiveWorkspaceDir != subDir {
		t.Fatalf("set active_workspace_dir = %+v, %v", result, err)
	}

	if _, err := actor.Chat(ctx, "turn one"); err != nil {
		t.Fatal(err)
	}
	msg1 := model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(msg1, `active_workspace_dir="/workspace/subproject"`) {
		t.Fatalf("runtime_context missing active_workspace_dir: %s", msg1)
	}

	// 清空 active_workspace_dir 后回退到 Hand 默认 work_dir，不再输出 active_workspace_dir 属性。
	empty := ""
	cleared, err := m.SetModelSettings(ctx, protocol.FaceConversationSettingsSet{
		RequestID: "clear-ws", ConversationID: id, ActiveWorkspaceDir: &empty,
	}, store.ManagementAudit{
		RequestID: "clear-ws", Source: "face", Actor: "fixture", TargetType: "conversation", TargetID: id,
		Operation: protocol.TypeFaceConversationSettingsSet, Status: "succeeded", CreatedAt: time.Now(),
	})
	if err != nil || cleared.ActiveWorkspaceDir != "" {
		t.Fatalf("clear active_workspace_dir = %+v, %v", cleared, err)
	}

	if _, err := actor.Chat(ctx, "turn two"); err != nil {
		t.Fatal(err)
	}
	msg2 := model.request.Messages[len(model.request.Messages)-1].Content
	if strings.Contains(msg2, "active_workspace_dir=") {
		t.Fatalf("cleared active_workspace_dir still present: %s", msg2)
	}
}
