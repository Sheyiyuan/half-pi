package facegateway

import (
	"slices"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestFaceProjectAndWorkspaceSettingsAccessAndInheritance(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	manager := registerTestChatIdentity(t, fixture, "workspace-manager", protocol.FaceScopeSessionsWrite, protocol.FaceScopeModelsManage)
	reader := registerTestChatIdentity(t, fixture, "workspace-reader")
	admin, observer := newGatewayTestConnection(32, manager), newGatewayTestConnection(32, reader)
	dispatch := func(state *connection, identity protocol.FaceIdentity, typ string, body any) {
		t.Helper()
		env := commandEnvelope(t, typ, body)
		if err := protocol.ValidateFacePayload(typ, env.Payload); err != nil {
			t.Fatal(err)
		}
		fixture.gateway.handleCommand(state, identity, env)
	}
	expectError := func(state *connection, code protocol.FaceErrorCode) {
		t.Helper()
		if got := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); got.Code != code {
			t.Fatalf("error = %+v, want %s", got, code)
		}
	}
	get := protocol.FaceSettingsGet{RequestID: "get"}
	set := protocol.FaceSettingsSet{RequestID: "set", DefaultMode: "review"}
	list := protocol.FaceProjectList{RequestID: "list"}
	upsert := protocol.FaceProjectUpsert{
		RequestID: "project", Name: "Product", DefaultMode: "strict", DefaultHandID: "team-hand", DefaultModelID: "project-model",
		Workspaces: []protocol.FaceProjectWorkspace{{HandID: "team-hand", WorkDir: "/team"}, {HandID: "other-hand", WorkDir: "/docs"}},
	}
	for _, tc := range []struct {
		typ string
		cmd any
	}{
		{protocol.TypeFaceSettingsGet, get}, {protocol.TypeFaceSettingsSet, set}, {protocol.TypeFaceProjectList, list},
		{protocol.TypeFaceProjectUpsert, upsert}, {protocol.TypeFaceProjectDelete, protocol.FaceProjectDelete{RequestID: "delete", ID: "missing"}},
	} {
		dispatch(admin, manager, tc.typ, tc.cmd)
		expectError(admin, protocol.FaceErrorInvalidRequest)
	}
	dispatch(admin, manager, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: "cap", AcceptFeatures: []string{string(protocol.FaceFeatureSettings)}})
	caps := modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")
	if !slices.Contains(caps.Features, protocol.FaceFeatureSettings) || !slices.Contains(caps.Identity.Scopes, protocol.FaceScopeModelsManage) {
		t.Fatalf("settings-only capability projection = %+v", caps)
	}
	negotiateModelFeatures(t, fixture, observer, reader, protocol.FaceFeatureSettings)
	dispatch(observer, reader, protocol.TypeFaceSettingsGet, get)
	if settings := modelCommandResult[protocol.FaceSettingsResult](t, observer, protocol.FaceOperationSettingsGet, ""); settings.DefaultMode != "normal" || settings.CanManage {
		t.Fatalf("unprivileged settings = %+v", settings)
	}
	dispatch(observer, reader, protocol.TypeFaceSettingsSet, set)
	expectError(observer, protocol.FaceErrorForbidden)
	dispatch(admin, manager, protocol.TypeFaceSettingsSet, set)
	if settings := modelCommandResult[protocol.FaceSettingsResult](t, admin, protocol.FaceOperationSettingsSet, ""); settings.DefaultMode != "review" || !settings.CanManage {
		t.Fatalf("updated settings = %+v", settings)
	}
	plain := protocol.FaceConversationCreate{RequestID: "create-plain", Name: "Plain"}
	dispatch(admin, manager, protocol.TypeFaceConversationCreate, plain)
	unlinked := modelCommandResult[protocol.ConversationCreateResult](t, admin, protocol.FaceOperationConversationCreate, "").Conversation
	if unlinked.Mode != "review" || unlinked.ProjectID != "" {
		t.Fatalf("workspace default was not inherited: %+v", unlinked)
	}
	dispatch(admin, manager, protocol.TypeFaceConversationCreate, protocol.FaceConversationCreate{RequestID: "unnegotiated", ProjectID: "missing"})
	expectError(admin, protocol.FaceErrorInvalidRequest)

	if err := fixture.store.SeedLLMModels(t.Context(), []store.LLMProvider{{Name: "fixture", Adapter: "openai"}}, []protocol.FaceModelView{
		{ID: "default-model", Name: "default-model", Provider: "fixture", IsDefault: true},
		{ID: "project-model", Name: "project-model", Provider: "fixture"},
	}); err != nil {
		t.Fatal(err)
	}
	negotiateModelFeatures(t, fixture, admin, manager, protocol.FaceFeatureProjects)
	negotiateModelFeatures(t, fixture, observer, reader, protocol.FaceFeatureProjects)
	writer := manager
	writer.Scopes = []protocol.FaceScope{protocol.FaceScopeSessionsWrite}
	writeOnly := newGatewayTestConnection(32, writer)
	negotiateModelFeatures(t, fixture, writeOnly, writer, protocol.FaceFeatureProjects)
	negotiateModelFeatures(t, fixture, writeOnly, writer, protocol.FaceFeatureSettings)
	dispatch(writeOnly, writer, protocol.TypeFaceProjectList, list)
	expectError(writeOnly, protocol.FaceErrorForbidden)
	dispatch(writeOnly, writer, protocol.TypeFaceSettingsGet, get)
	expectError(writeOnly, protocol.FaceErrorForbidden)
	dispatch(observer, reader, protocol.TypeFaceProjectUpsert, upsert)
	expectError(observer, protocol.FaceErrorForbidden)
	dispatch(admin, manager, protocol.TypeFaceProjectUpsert, upsert)
	project := modelCommandResult[protocol.FaceProject](t, admin, protocol.FaceOperationProjectUpsert, "")
	dispatch(observer, reader, protocol.TypeFaceProjectList, list)
	if projects := modelCommandResult[protocol.FaceProjectListResult](t, observer, protocol.FaceOperationProjectList, "").Projects; len(projects) != 1 || projects[0].ID != project.ID || len(projects[0].Workspaces) != 2 {
		t.Fatalf("project list = %+v", projects)
	}
	dispatch(admin, manager, protocol.TypeFaceConversationCreate, protocol.FaceConversationCreate{RequestID: "linked", ProjectID: project.ID})
	linked := modelCommandResult[protocol.ConversationCreateResult](t, admin, protocol.FaceOperationConversationCreate, "").Conversation
	if linked.ProjectID != project.ID || linked.Mode != "strict" || linked.ActiveHand != "team-hand" {
		t.Fatalf("project defaults were not inherited: %+v", linked)
	}
	saved, err := fixture.store.GetSession(linked.ConversationID)
	if err != nil || saved == nil || saved.ModelID != "project-model" {
		t.Fatalf("project model was not inherited: %+v, %v", saved, err)
	}
	snap := func(state *connection, identity protocol.FaceIdentity) protocol.ConversationSnapshot {
		dispatch(state, identity, protocol.TypeFaceConversationSnapshot, protocol.FaceConversationSnapshot{RequestID: "snapshot", ConversationID: linked.ConversationID})
		nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		return nextPayload[protocol.FaceSnapshot](t, state, protocol.TypeFaceSnapshot).Snapshot
	}
	if got := snap(observer, reader); got.ProjectID != project.ID {
		t.Fatalf("snapshot project = %s", got.ProjectID)
	}
	legacy := newGatewayTestConnection(32, reader)
	if got := snap(legacy, reader); got.ProjectID != "" {
		t.Fatalf("legacy snapshot includes project %s", got.ProjectID)
	}
	dispatch(legacy, reader, protocol.TypeFaceConversationList, protocol.FaceConversationList{RequestID: "legacy-list"})
	for _, row := range modelCommandResult[protocol.ConversationListResult](t, legacy, protocol.FaceOperationConversationList, "").Conversations {
		if row.ProjectID != "" {
			t.Fatalf("legacy list includes project %s", row.ProjectID)
		}
	}
	patch := protocol.FaceConversationSettingsSet{RequestID: "associate", ConversationID: unlinked.ConversationID, ProjectID: &project.ID}
	dispatch(admin, manager, protocol.TypeFaceConversationSettingsSet, patch)
	expectError(admin, protocol.FaceErrorInvalidRequest)
	negotiateModelFeatures(t, fixture, admin, manager, protocol.FaceFeatureModels)
	dispatch(admin, manager, protocol.TypeFaceConversationSettingsSet, patch)
	if got := modelCommandResult[protocol.FaceConversationSettingsResult](t, admin, protocol.FaceOperationConversationSettingsSet, ""); got.ProjectID != project.ID || got.Mode != "review" {
		t.Fatalf("project association changed existing mode: %+v", got)
	}
	modelsOnly := newGatewayTestConnection(32, manager)
	negotiateModelFeatures(t, fixture, modelsOnly, manager, protocol.FaceFeatureModels)
	dispatch(modelsOnly, manager, protocol.TypeFaceConversationSettingsSet, patch)
	expectError(modelsOnly, protocol.FaceErrorInvalidRequest)

	remove := protocol.FaceProjectDelete{RequestID: "delete", ID: project.ID}
	dispatch(observer, reader, protocol.TypeFaceProjectDelete, remove)
	expectError(observer, protocol.FaceErrorForbidden)
	dispatch(admin, manager, protocol.TypeFaceProjectDelete, remove)
	modelCommandResult[struct{}](t, admin, protocol.FaceOperationProjectDelete, "")
	if got := snap(observer, reader); got.ProjectID != "" || got.Mode != "strict" {
		t.Fatalf("detached snapshot = %+v", got)
	}
	dispatch(admin, manager, protocol.TypeFaceConversationCreate, protocol.FaceConversationCreate{RequestID: "missing-project", ProjectID: project.ID})
	expectError(admin, protocol.FaceErrorInvalidRequest)
}
