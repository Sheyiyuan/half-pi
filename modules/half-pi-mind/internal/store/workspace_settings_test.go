package store

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func workspaceAudit(operation, targetType, targetID string) ManagementAudit {
	return ManagementAudit{
		RequestID: operation, Source: "face", Actor: "fixture", Operation: operation,
		TargetType: targetType, TargetID: targetID, Status: "succeeded", CreatedAt: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
	}
}

func TestWorkspaceDefaultModeInheritedAndAudited(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	if mode, err := db.GetWorkspaceDefaultMode(ctx); mode != "normal" || err != nil {
		t.Fatalf("default = %q, %v", mode, err)
	}
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	audit := workspaceAudit(protocol.TypeFaceSettingsSet, "workspace_setting", "default_mode")
	if _, err := db.SetWorkspaceDefaultMode(ctx, "trust", audit); err == nil {
		t.Fatal("accepted legacy mode alias")
	}
	if mode, err := db.SetWorkspaceDefaultMode(ctx, "review", audit); mode != "review" || err != nil {
		t.Fatalf("set default = %q, %v", mode, err)
	}
	if err := db.CreateSessionWithActiveHand(group.ID, "inherit", "", "hand"); err != nil {
		t.Fatal(err)
	}
	session, err := db.GetSession("inherit")
	if err != nil || session == nil || session.Mode != "review" || session.ActiveHand != "hand" {
		t.Fatalf("inherited session = %+v, %v", session, err)
	}
	var audits int
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM management_audits WHERE operation = ? AND target_id = 'default_mode'`, audit.Operation).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("workspace audit count = %d, %v", audits, err)
	}
	if _, err := db.db.Exec(`UPDATE workspace_settings SET value = 'invalid' WHERE key = 'default_mode'`); err != nil {
		t.Fatal(err)
	}
	if mode, err := db.GetWorkspaceDefaultMode(ctx); mode != "normal" || err != nil {
		t.Fatalf("invalid saved default = %q, %v", mode, err)
	}
	if settings, err := db.GetWorkspaceSettings(ctx); err != nil || settings != (WorkspaceSettings{DefaultMode: "normal"}) {
		t.Fatalf("invalid saved workspace settings = %+v, %v", settings, err)
	}
}

func TestWorkspaceSettingsUpdatesAndReviewModelReference(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	if got, err := db.GetWorkspaceSettings(ctx); err != nil || got != (WorkspaceSettings{DefaultMode: "normal"}) {
		t.Fatalf("initial workspace settings = %+v, %v", got, err)
	}
	if got, err := db.GetWorkspaceReviewModelID(ctx); err != nil || got != "" {
		t.Fatalf("initial review model = %q, %v", got, err)
	}
	defaultModel, reviewer := "default-model", "review-model"
	if err := db.SeedLLMModels(ctx, []LLMProvider{{Name: "fixture", Adapter: "openai"}}, []protocol.FaceModelView{
		{ID: defaultModel, Name: defaultModel, Provider: "fixture", IsDefault: true},
		{ID: reviewer, Name: reviewer, Provider: "fixture"},
	}); err != nil {
		t.Fatal(err)
	}

	audit := workspaceAudit(protocol.TypeFaceSettingsSet, "old_type", "old_id")
	update := func(requestID string, cmd protocol.FaceSettingsSet, want WorkspaceSettings, targetID string) {
		t.Helper()
		audit.RequestID = requestID
		cmd.RequestID = requestID
		if got, err := db.UpdateWorkspaceSettings(ctx, cmd, audit); err != nil || got != want {
			t.Fatalf("%s returned %+v, %v, want %+v", requestID, got, err, want)
		}
		if got, err := db.GetWorkspaceSettings(ctx); err != nil || got != want {
			t.Fatalf("%s stored %+v, %v, want %+v", requestID, got, err, want)
		}
		if got, err := db.GetWorkspaceReviewModelID(ctx); err != nil || got != want.ReviewModelID {
			t.Fatalf("%s stored review model %q, %v, want %q", requestID, got, err, want.ReviewModelID)
		}
		var gotType, gotID string
		err := db.db.QueryRowContext(ctx, `SELECT target_type, target_id FROM management_audits WHERE request_id = ?`, requestID).
			Scan(&gotType, &gotID)
		if err != nil || gotType != "workspace_setting" || gotID != targetID {
			t.Fatalf("%s audit target = %s/%s, %v, want workspace_setting/%s", requestID, gotType, gotID, err, targetID)
		}
	}
	reviewMode, strictMode := "review", "strict"
	update("pin", protocol.FaceSettingsSet{ReviewModelID: &defaultModel}, WorkspaceSettings{DefaultMode: "normal", ReviewModelID: defaultModel}, "review_model_id")
	update("mode", protocol.FaceSettingsSet{DefaultMode: &reviewMode}, WorkspaceSettings{DefaultMode: reviewMode, ReviewModelID: defaultModel}, "default_mode")
	update("both", protocol.FaceSettingsSet{DefaultMode: &strictMode, ReviewModelID: &reviewer}, WorkspaceSettings{DefaultMode: strictMode, ReviewModelID: reviewer}, "workspace_settings")

	missing, invalidMode, cleared := "missing", "trust", ""
	audit.RequestID = "failed"
	for _, cmd := range []protocol.FaceSettingsSet{
		{RequestID: audit.RequestID},
		{RequestID: audit.RequestID, DefaultMode: &invalidMode},
		{RequestID: audit.RequestID, DefaultMode: &reviewMode, ReviewModelID: &missing},
	} {
		if _, err := db.UpdateWorkspaceSettings(ctx, cmd, audit); !errors.Is(err, ErrModelSettings) {
			t.Fatalf("invalid update returned %v", err)
		}
	}
	invalidAudit := audit
	invalidAudit.Actor = ""
	if _, err := db.UpdateWorkspaceSettings(ctx, protocol.FaceSettingsSet{
		RequestID: audit.RequestID, DefaultMode: &reviewMode, ReviewModelID: &cleared,
	}, invalidAudit); err == nil {
		t.Fatal("update succeeded without a valid audit")
	}
	if got, err := db.GetWorkspaceSettings(ctx); err != nil || got != (WorkspaceSettings{DefaultMode: strictMode, ReviewModelID: reviewer}) {
		t.Fatalf("failed updates changed workspace settings to %+v, %v", got, err)
	}
	var failedAudits int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM management_audits WHERE request_id = ?`, audit.RequestID).Scan(&failedAudits); err != nil || failedAudits != 0 {
		t.Fatalf("failed settings update audits = %d, %v", failedAudits, err)
	}

	deleteAudit := workspaceAudit(protocol.TypeFaceModelDelete, "llm_model", reviewer)
	if err := db.DeleteLLMModel(ctx, reviewer, deleteAudit); !errors.Is(err, ErrModelConflict) {
		t.Fatalf("deleting pinned review model returned %v", err)
	}
	update("clear", protocol.FaceSettingsSet{ReviewModelID: &cleared}, WorkspaceSettings{DefaultMode: strictMode}, "review_model_id")
	if err := db.DeleteLLMModel(ctx, reviewer, deleteAudit); err != nil {
		t.Fatalf("deleting unpinned review model: %v", err)
	}
}

func TestProjectCRUDOrderingDetachmentAndAudit(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	if projects, err := db.ListProjects(ctx); err != nil || projects == nil || len(projects) != 0 {
		t.Fatalf("initial projects = %+v, %v", projects, err)
	}
	audit := workspaceAudit(protocol.TypeFaceProjectUpsert, "project", "")
	cmd := protocol.FaceProjectUpsert{Name: "first", DefaultHandID: "hand-b", DefaultMode: "strict", Workspaces: []protocol.FaceProjectWorkspace{
		{HandID: "hand-b", WorkDir: "/z", Label: "primary"},
		{HandID: "hand-b", WorkDir: "/a"},
		{HandID: "hand-a", WorkDir: "/a"},
	}}
	invalid := cmd
	invalid.DefaultModelID = "missing"
	if _, err := db.UpsertProject(ctx, invalid, audit); !errors.Is(err, ErrProjectValidation) {
		t.Fatalf("unknown model was accepted: %v", err)
	}
	first, err := db.UpsertProject(ctx, cmd, audit)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := uuid.Parse(first.ID); err != nil || id.Version() != 7 {
		t.Fatalf("project ID = %s, %v", first.ID, err)
	}
	audit.CreatedAt = audit.CreatedAt.Add(time.Second)
	second, err := db.UpsertProject(ctx, protocol.FaceProjectUpsert{Name: "second"}, audit)
	if err != nil {
		t.Fatal(err)
	}
	projects, err := db.ListProjects(ctx)
	if err != nil || len(projects) != 2 || !reflect.DeepEqual(projects[0], second) || !reflect.DeepEqual(projects[1], first) {
		t.Fatalf("project order or workspace order = %+v, %v", projects, err)
	}
	cmd.ID, cmd.Name = first.ID, "updated"
	cmd.Workspaces = cmd.Workspaces[1:]
	updated, err := db.UpsertProject(ctx, cmd, audit)
	if err != nil || !updated.CreatedAt.Equal(first.CreatedAt) || !updated.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("project update = %+v, %v", updated, err)
	}
	saved, err := db.GetProject(ctx, first.ID)
	if err != nil || saved == nil || !reflect.DeepEqual(*saved, updated) {
		t.Fatalf("replacement workspaces = %+v, %v", saved, err)
	}
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSessionWithOptions(CreateSessionOptions{GroupID: group.ID, ID: "linked", ProjectID: first.ID}); err != nil {
		t.Fatal(err)
	}
	session, err := db.GetSession("linked")
	if err != nil || session == nil || session.ProjectID != first.ID || session.ActiveHand != "hand-b" || session.Mode != "strict" {
		t.Fatalf("linked session = %+v, %v", session, err)
	}
	deleteAudit := workspaceAudit(protocol.TypeFaceProjectDelete, "project", first.ID)
	if _, err := db.db.Exec(`CREATE TRIGGER reject_project_delete_audit BEFORE INSERT ON management_audits
		WHEN new.operation = 'face.project.delete' BEGIN SELECT RAISE(ABORT, 'audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteProject(ctx, first.ID, deleteAudit); err == nil {
		t.Fatal("project deletion succeeded without an audit")
	}
	if session, err := db.GetSession("linked"); err != nil || session == nil || session.ProjectID != first.ID {
		t.Fatalf("failed deletion detached session = %+v, %v", session, err)
	}
	if _, err := db.db.Exec(`DROP TRIGGER reject_project_delete_audit`); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteProject(ctx, first.ID, deleteAudit); err != nil {
		t.Fatal(err)
	}
	if session, err := db.GetSession("linked"); err != nil || session == nil || session.ProjectID != "" || session.Mode != "strict" {
		t.Fatalf("detached session = %+v, %v", session, err)
	}
	if p, err := db.GetProject(ctx, first.ID); p != nil || err != nil {
		t.Fatalf("deleted project = %+v, %v", p, err)
	}
	if err := db.DeleteProject(ctx, first.ID, deleteAudit); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("delete missing project = %v", err)
	}
	var audits, workspaces int
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM management_audits WHERE target_id = ?`, first.ID).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("project audit count = %d, %v", audits, err)
	}
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM project_workspaces WHERE project_id = ?`, first.ID).Scan(&workspaces); err != nil || workspaces != 0 {
		t.Fatalf("deleted workspace count = %d, %v", workspaces, err)
	}
}

func TestSessionOptionsInheritProjectAndWorkspaceDefaultsAtomically(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetWorkspaceDefaultMode(ctx, "review", workspaceAudit(protocol.TypeFaceSettingsSet, "workspace_setting", "default_mode")); err != nil {
		t.Fatal(err)
	}
	if err := db.SeedLLMModels(ctx, []LLMProvider{{Name: "fixture", Adapter: "openai"}}, []protocol.FaceModelView{
		{ID: "default", Name: "default", Provider: "fixture", IsDefault: true},
		{ID: "project-model", Name: "project-model", Provider: "fixture"},
	}); err != nil {
		t.Fatal(err)
	}
	project, err := db.UpsertProject(ctx, protocol.FaceProjectUpsert{
		Name: "Project", DefaultModelID: "project-model", DefaultHandID: "project-hand",
	}, workspaceAudit(protocol.TypeFaceProjectUpsert, "project", ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteLLMModel(ctx, "project-model", workspaceAudit(protocol.TypeFaceModelDelete, "llm_model", "project-model")); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSessionWithOptions(CreateSessionOptions{
		GroupID: group.ID, ID: "session", ProjectID: project.ID, ActiveHand: "explicit-hand",
	}); err != nil {
		t.Fatal(err)
	}
	session, err := db.GetSession("session")
	if err != nil || session == nil || session.ModelID != "" || session.Mode != "review" ||
		session.ActiveHand != "explicit-hand" || session.ProjectID != project.ID {
		t.Fatalf("new session = %+v, %v", session, err)
	}
}
