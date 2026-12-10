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
		"<runtime_context>",
		`<active_project id="` + project.ID + `" name="A &amp; B">`,
		`<workspace hand_id="local-dev" status="offline" paths="/repo/&lt;first&gt;" label="one &amp; two" />`,
		`<workspace hand_id="remote" status="offline" paths="/other" />`,
		"</active_project>",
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
	if !strings.Contains(message, "<runtime_context>") || strings.Contains(message, "<active_project") || strings.Contains(message, "<workspace ") {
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

func TestMultiHandActiveProjectContextAndChangeDetection(t *testing.T) {
	m, db := newTestManager(t)
	model := &recordingProvider{content: "done"}
	m.config.Provider = model
	ctx := t.Context()

	audit := store.ManagementAudit{
		RequestID: "multi-hand-project", Source: "face", Actor: "fixture",
		Operation: protocol.TypeFaceProjectUpsert, TargetType: "project", Status: "succeeded", CreatedAt: time.Now(),
	}
	project, err := db.UpsertProject(ctx, protocol.FaceProjectUpsert{
		Name:          "multi-workspace",
		DefaultHandID: "docker-hand",
		Workspaces: []protocol.FaceProjectWorkspace{
			{HandID: "docker-hand", WorkDir: "/workspace/api"},
			{HandID: "docker-hand", WorkDir: "/workspace/web"},
			{HandID: "rust-typst-hand", WorkDir: "/docs/paper"},
		},
	}, audit)
	if err != nil {
		t.Fatal(err)
	}

	actor, err := m.CreateWithOptions(CreateOptions{Name: "multi", ProjectID: project.ID})
	if err != nil {
		t.Fatal(err)
	}

	// 第 1 轮：注入完整 <active_project> 与所有绑定 Hand 的路径和状态。
	if _, err := actor.Chat(ctx, "turn 1"); err != nil {
		t.Fatal(err)
	}
	system1 := model.request.System
	msg1 := model.request.Messages[len(model.request.Messages)-1].Content
	for _, want := range []string{
		`<active_project id="` + project.ID + `" name="multi-workspace" default_hand="docker-hand">`,
		`<workspace hand_id="docker-hand" status="offline" paths="/workspace/api, /workspace/web" />`,
		`<workspace hand_id="rust-typst-hand" status="offline" paths="/docs/paper" />`,
		"</active_project>",
	} {
		if !strings.Contains(msg1, want) {
			t.Errorf("turn 1 runtime_context missing %q:\n%s", want, msg1)
		}
	}
	if strings.Contains(system1, "<active_project") {
		t.Fatalf("system prompt must remain immutable and exclude <active_project>: %s", system1)
	}

	// 第 2 轮：状态未变化，不应重复注入 <runtime_context> 或 <active_project>。
	if _, err := actor.Chat(ctx, "turn 2"); err != nil {
		t.Fatal(err)
	}
	if model.request.System != system1 {
		t.Fatalf("system prompt mutated between turns")
	}
	msg2 := model.request.Messages[len(model.request.Messages)-1].Content
	if strings.Contains(msg2, "<runtime_context>") || strings.Contains(msg2, "<active_project") {
		t.Fatalf("unchanged turn 2 should not re-inject runtime_context: %s", msg2)
	}

	// 第 3 轮：更新项目工作区后应触发增量重注入。
	audit.RequestID = "multi-hand-project-update"
	if _, err := db.UpsertProject(ctx, protocol.FaceProjectUpsert{
		ID:            project.ID,
		Name:          "multi-workspace",
		DefaultHandID: "rust-typst-hand",
		Workspaces: []protocol.FaceProjectWorkspace{
			{HandID: "docker-hand", WorkDir: "/workspace/api"},
			{HandID: "rust-typst-hand", WorkDir: "/docs/paper"},
		},
	}, audit); err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Chat(ctx, "turn 3"); err != nil {
		t.Fatal(err)
	}
	if model.request.System != system1 {
		t.Fatalf("system prompt mutated after project update")
	}
	msg3 := model.request.Messages[len(model.request.Messages)-1].Content
	for _, want := range []string{
		`<active_project id="` + project.ID + `" name="multi-workspace" default_hand="rust-typst-hand">`,
		`<workspace hand_id="docker-hand" status="offline" paths="/workspace/api" />`,
		`<workspace hand_id="rust-typst-hand" status="offline" paths="/docs/paper" />`,
	} {
		if !strings.Contains(msg3, want) {
			t.Errorf("turn 3 updated runtime_context missing %q:\n%s", want, msg3)
		}
	}
}
