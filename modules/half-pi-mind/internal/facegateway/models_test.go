package facegateway

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestFaceProviderDiscoveryAuthorizationAndAudit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	const secret = "fixture-never-echo-discovery-key"
	const upstreamError = "private provider failure body"
	const providerName = "live-gemini"
	var failUpstream atomic.Bool
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1beta/models" || r.Header.Get("x-goog-api-key") != secret {
			t.Error("unexpected discovery endpoint or credential header")
		}
		if failUpstream.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, upstreamError+" "+secret)
			return
		}
		_, _ = io.WriteString(w, `{"models":[
			{"name":"models/new-gemini","displayName":"New Gemini","inputTokenLimit":64000,"outputTokenLimit":1000,"thinking":true,"supportedGenerationMethods":["generateContent"]},
			{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]},
			{"name":"models/`+secret+`","supportedGenerationMethods":["generateContent"]}
		]}`)
	}))
	defer server.Close()

	fixture := newGatewayFixture(t, 16)
	if err := fixture.store.SeedLLMModels(t.Context(), []store.LLMProvider{
		{Name: providerName, Adapter: "gemini", BaseURL: server.URL + "/v1beta", APIKey: secret},
	}, []protocol.FaceModelView{
		{ID: "registered-flash", Name: "gemini-2.5-flash", Provider: providerName, IsDefault: true},
	}); err != nil {
		t.Fatal(err)
	}
	manager := registerTestChatIdentity(t, fixture, "discovery-admin", protocol.FaceScopeModelsManage)
	reader := registerTestChatIdentity(t, fixture, "discovery-observer")
	admin, observer := newGatewayTestConnection(16, manager), newGatewayTestConnection(16, reader)
	fixture.gateway.mu.Lock()
	fixture.gateway.connections[admin.peer], fixture.gateway.connections[observer.peer] = admin, observer
	fixture.gateway.mu.Unlock()
	discover := func(state *connection, requestID string) {
		fixture.gateway.HandleFaceMessage(state.peer, commandEnvelope(t, protocol.TypeFaceProviderModels, protocol.FaceProviderModels{
			RequestID: requestID, Name: providerName,
		}))
	}
	discover(admin, "unnegotiated")
	if result := nextPayload[protocol.FaceError](t, admin, protocol.TypeFaceError); result.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("unnegotiated discovery = %#v", result)
	}
	negotiateModelFeatures(t, fixture, admin, manager, protocol.FaceFeatureModels)
	negotiateModelFeatures(t, fixture, observer, reader, protocol.FaceFeatureModels)
	discover(observer, "forbidden")
	if result := nextPayload[protocol.FaceError](t, observer, protocol.TypeFaceError); result.Code != protocol.FaceErrorForbidden {
		t.Fatalf("unprivileged discovery = %#v", result)
	}
	if requests.Load() != 0 {
		t.Fatal("unauthorized requests reached the provider")
	}

	discover(admin, "discovery-success")
	result := modelCommandResult[protocol.FaceProviderModelsResult](t, admin, protocol.FaceOperationProviderModels, secret)
	if result.Provider != providerName || len(result.Models) != 2 {
		t.Fatal("unexpected discovery result provider or model count")
	}
	known, live := result.Models[0], result.Models[1]
	official := modelregistry.LoadOfficialCatalog().Models
	index := slices.IndexFunc(official, func(p protocol.FaceOfficialModelPreset) bool {
		return p.Provider == "gemini" && p.ID == "gemini-2.5-flash"
	})
	if index < 0 || known.ID != official[index].ID || known.DisplayName != official[index].DisplayName || !known.AlreadyConfigured ||
		known.ContextWindow != official[index].ContextWindow || known.DefaultReasoningEffort != official[index].DefaultReasoningEffort {
		t.Fatalf("official model = %#v", known)
	}
	if live.ID != "new-gemini" || live.DisplayName != "New Gemini" || live.ContextWindow != 64000 ||
		live.MaxTokens != 1000 || !live.SupportsReasoning || live.AlreadyConfigured {
		t.Fatalf("live model = %#v", live)
	}

	db, err := sql.Open("sqlite", fixture.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	assertAudit := func(requestID, wantStatus, wantCode, wantMessage string) {
		t.Helper()
		var source, actor, operation, targetType, targetID, targetLabel, status, code, message string
		err := db.QueryRowContext(t.Context(), `SELECT source, actor, operation, target_type, target_id, target_label, status, code, message
			FROM management_audits WHERE request_id = ?`, requestID).
			Scan(&source, &actor, &operation, &targetType, &targetID, &targetLabel, &status, &code, &message)
		if err != nil {
			t.Fatal(err)
		}
		if source != "face" || actor != manager.ID || operation != protocol.TypeFaceProviderModels ||
			targetType != "llm_provider" || targetID != providerName || targetLabel != "" ||
			status != wantStatus || code != wantCode || message != wantMessage {
			t.Fatal("unexpected management audit projection")
		}
	}
	assertAudit("discovery-success", "succeeded", "", "discovered 2 models")
	assertFailedResult := func(wantError string) {
		t.Helper()
		if accepted := nextPayload[protocol.FaceAccepted](t, admin, protocol.TypeFaceAccepted); accepted.Operation != protocol.FaceOperationProviderModels {
			t.Fatalf("discovery accepted = %#v", accepted)
		}
		failed := nextPayload[protocol.FaceResult](t, admin, protocol.TypeFaceResult)
		if failed.Status != protocol.FaceResultFailed || failed.ErrorCode != protocol.FaceErrorInternal || failed.Error != wantError || len(failed.Data) != 0 {
			t.Fatal("unexpected discovery failure projection")
		}
	}
	failUpstream.Store(true)
	discover(admin, "discovery-provider-failed")
	assertFailedResult("provider HTTP status 401")
	assertAudit("discovery-provider-failed", "failed", string(protocol.FaceErrorInternal), "provider HTTP status 401")

	failUpstream.Store(false)
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER reject_discovery_audit BEFORE INSERT ON management_audits
		WHEN NEW.operation = 'face.provider.models' BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	discover(admin, "discovery-audit-failed")
	assertFailedResult("model discovery audit failed")
	if requests.Load() != 3 {
		t.Fatal("audit failure scenario did not reach the provider")
	}
}

func TestFaceModelManagementAuthorizationAndWriteOnlyKeys(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	const secret = "fixture-never-echo-this"
	fixture := newGatewayFixture(t, 16)
	manager := registerTestChatIdentity(t, fixture, "model-admin", protocol.FaceScopeModelsManage)
	reader := registerTestChatIdentity(t, fixture, "model-reader")
	admin, observer := newGatewayTestConnection(16, manager), newGatewayTestConnection(16, reader)
	cmd := protocol.FaceProviderUpsert{
		RequestID: "key-set", Name: "model-test-provider", Adapter: "openai", BaseURL: "https://example.test/v1", APIKey: secret,
	}
	dispatch := func(state *connection, identity protocol.FaceIdentity, typ string, message any) {
		env := commandEnvelope(t, typ, message)
		if err := protocol.ValidateFacePayload(typ, env.Payload); err != nil {
			t.Fatal(err)
		}
		fixture.gateway.handleCommand(state, identity, env)
	}
	dispatch(admin, manager, protocol.TypeFaceProviderUpsert, cmd)
	if result := nextPayload[protocol.FaceError](t, admin, protocol.TypeFaceError); result.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("unnegotiated provider update = %#v", result)
	}
	negotiateModelFeatures(t, fixture, admin, manager, protocol.FaceFeatureModels)
	negotiateModelFeatures(t, fixture, observer, reader, protocol.FaceFeatureModels)
	dispatch(observer, reader, protocol.TypeFaceProviderUpsert, cmd)
	if result := nextPayload[protocol.FaceError](t, observer, protocol.TypeFaceError); result.Code != protocol.FaceErrorForbidden {
		t.Fatalf("unprivileged provider update = %#v", result)
	}
	dispatch(admin, manager, protocol.TypeFaceProviderUpsert, cmd)
	view := modelCommandResult[protocol.FaceProviderView](t, admin, protocol.FaceOperationProviderUpsert, secret)
	if !view.APIKeySet {
		t.Fatalf("missing API key flag: %#v", view)
	}

	cmd.RequestID, cmd.APIKey = "key-preserve", ""
	dispatch(admin, manager, protocol.TypeFaceProviderUpsert, cmd)
	_ = modelCommandResult[protocol.FaceProviderView](t, admin, protocol.FaceOperationProviderUpsert, secret)
	provider, err := fixture.store.GetLLMProvider(t.Context(), cmd.Name)
	if err != nil || provider.RuntimeAPIKey() != secret {
		t.Fatal("provider update failed to preserve key")
	}

	moved := cmd
	moved.RequestID, moved.BaseURL = "key-move", "https://other.example.test/v1"
	dispatch(admin, manager, protocol.TypeFaceProviderUpsert, moved)
	if result := nextPayload[protocol.FaceError](t, admin, protocol.TypeFaceError); result.Code != protocol.FaceErrorConflict {
		t.Fatalf("credential origin change = %#v", result)
	}

	for _, tc := range []struct {
		state    *connection
		identity protocol.FaceIdentity
		manage   bool
	}{{admin, manager, true}, {observer, reader, false}} {
		dispatch(tc.state, tc.identity, protocol.TypeFaceModelList, protocol.FaceModelList{RequestID: "list"})
		catalog := modelCommandResult[protocol.FaceModelListResult](t, tc.state, protocol.FaceOperationModelList, secret)
		if catalog.Presets == nil || len(catalog.Presets.Providers) < 4 || len(catalog.Presets.Models) < 17 {
			t.Fatalf("missing official presets: %+v", catalog.Presets)
		}
		if err := protocol.ValidateFaceOfficialCatalog(*catalog.Presets); err != nil {
			t.Fatal(err)
		}
		if len(catalog.Providers) != 1 || !catalog.Providers[0].APIKeySet || catalog.CanManage != tc.manage {
			t.Fatalf("model list = %#v", catalog)
		}
	}

	cmd.RequestID, cmd.ClearAPIKey = "key-clear", true
	dispatch(admin, manager, protocol.TypeFaceProviderUpsert, cmd)
	if view = modelCommandResult[protocol.FaceProviderView](t, admin, protocol.FaceOperationProviderUpsert, secret); view.APIKeySet {
		t.Fatalf("clear still reports a key: %#v", view)
	}
	t.Setenv("LLM_MODEL_TEST_PROVIDER_API_KEY", secret)
	dispatch(observer, reader, protocol.TypeFaceModelList, protocol.FaceModelList{RequestID: "env-list"})
	catalog := modelCommandResult[protocol.FaceModelListResult](t, observer, protocol.FaceOperationModelList, secret)
	if !catalog.Providers[0].APIKeySet {
		t.Fatal("runtime environment fallback was not projected")
	}
}

func TestConversationSettingsHotSwitchAndBusy(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	ctx := t.Context()
	catalog := modelregistry.New(fixture.store)
	providers := make([]store.LLMProvider, 0, 2)
	models := make([]protocol.FaceModelView, 0, 2)
	for _, spec := range []struct {
		id, response string
		supports     bool
	}{{"first", "using first model", false}, {"second", "using second model", true}} {
		path := filepath.Join(t.TempDir(), "model.json")
		body := `{"version":1,"steps":[{"response":{"content":"` + spec.response + `"}}]}`
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		providers = append(providers, store.LLMProvider{Name: spec.id, Adapter: "scripted", ScriptPath: path})
		model := protocol.FaceModelView{
			ID: spec.id, Name: spec.id, Provider: spec.id, ContextWindow: 120_000,
			ContextWindowOptions: []int{120_000, 50_000}, MaxTokens: 100,
			SupportsReasoning: spec.supports, IsDefault: !spec.supports,
		}
		if spec.supports {
			model.DefaultReasoningEffort = "low"
			model.ReasoningLevels = []string{"low", "max"}
		}
		models = append(models, model)
	}
	if err := fixture.store.SeedLLMModels(ctx, providers, models); err != nil {
		t.Fatal(err)
	}
	actor, err := fixture.conversations.Create("session model testing")
	if err != nil {
		t.Fatal(err)
	}
	actor.Core().SetModelRegistry(catalog)
	conversationID := actor.Core().SessionID()
	if reply, err := actor.Chat(ctx, "first turn"); err != nil || reply != "using first model" {
		t.Fatalf("first Chat = %q, %v", reply, err)
	}
	identity := registerTestChatIdentity(t, fixture, "session-editor", protocol.FaceScopeSessionsWrite)
	state := newGatewayTestConnection(16, identity)
	negotiateModelFeatures(t, fixture, state, identity, protocol.FaceFeatureModels)
	id, effort, window := "second", "max", 60_000
	cmd := protocol.FaceConversationSettingsSet{
		RequestID: "session-update", ConversationID: conversationID, ModelID: &id, ReasoningEffort: &effort, ContextWindow: &window,
	}
	if lease, ok := actor.AdmitChat("in-flight"); !ok {
		t.Fatal("could not admit Chat")
	} else {
		fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceConversationSettingsSet, cmd))
		if result := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); result.Code != protocol.FaceErrorBusy {
			t.Fatalf("settings while Chat holds lease = %#v", result)
		}
		lease.Release()
	}
	unsupported := cmd
	initialID := "first"
	unsupported.ModelID = &initialID
	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceConversationSettingsSet, unsupported))
	if result := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); result.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("unsupported reasoning = %#v", result)
	}
	tooLarge := cmd
	overLimit := 120_001
	tooLarge.ContextWindow = &overLimit
	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceConversationSettingsSet, tooLarge))
	if result := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); result.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("oversized context = %#v", result)
	}
	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceConversationSettingsSet, cmd))
	settings := modelCommandResult[protocol.FaceConversationSettingsResult](t, state, protocol.FaceOperationConversationSettingsSet, "")
	if settings.ModelID != id || settings.ReasoningEffort != effort || settings.ContextWindow != window {
		t.Fatalf("saved settings = %#v", settings)
	}
	resolved, err := catalog.Resolve(ctx, conversationID, true)
	if err != nil || resolved.ReasoningEffort != effort {
		t.Fatalf("resolved effort = %q, %v", resolved.ReasoningEffort, err)
	}
	env, err := actor.Core().CompactEnvironmentSnapshot(ctx)
	if err != nil || env.Runtime == nil || env.Runtime.InputBudget() != 59_900 {
		t.Fatalf("effective Compact runtime = %#v, %v", env.Runtime, err)
	}
	if reply, err := actor.Chat(ctx, "second turn"); err != nil || reply != "using second model" {
		t.Fatalf("second Chat = %q, %v", reply, err)
	}
	for _, tc := range []struct {
		connection *connection
		wantModel  string
	}{{state, id}, {newGatewayTestConnection(16, identity), ""}} {
		fixture.gateway.handleConversationSnapshot(tc.connection, identity, commandEnvelope(t, protocol.TypeFaceConversationSnapshot, protocol.FaceConversationSnapshot{
			RequestID: "snapshot", ConversationID: conversationID,
		}))
		nextPayload[protocol.FaceAccepted](t, tc.connection, protocol.TypeFaceAccepted)
		snapshot := nextPayload[protocol.FaceSnapshot](t, tc.connection, protocol.TypeFaceSnapshot)
		if snapshot.Snapshot.ModelID != tc.wantModel ||
			(tc.wantModel == "" && (snapshot.Snapshot.ContextWindow != 0 || snapshot.Snapshot.ReasoningEffort != "")) ||
			(tc.wantModel != "" && (snapshot.Snapshot.ContextWindow != window || snapshot.Snapshot.ReasoningEffort != effort)) {
			t.Fatalf("snapshot settings = %#v", snapshot.Snapshot)
		}
	}
	explicitDefault := ""
	cmd.RequestID, cmd.ReasoningEffort = "clear-effort", &explicitDefault
	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceConversationSettingsSet, cmd))
	settings = modelCommandResult[protocol.FaceConversationSettingsResult](t, state, protocol.FaceOperationConversationSettingsSet, "")
	resolved, err = catalog.Resolve(ctx, conversationID, false)
	if err != nil || settings.ReasoningEffort != "" || resolved.ReasoningEffort != "low" ||
		!slices.Equal(resolved.Model.ContextWindowOptions, []int{50_000, 120_000}) {
		t.Fatalf("default effort after clear = %#v, settings = %#v, err = %v", resolved, settings, err)
	}
}

func negotiateModelFeatures(t *testing.T, fixture *gatewayFixture, state *connection, identity protocol.FaceIdentity, feature protocol.FaceFeature) {
	t.Helper()
	fixture.gateway.handleCapabilitiesGet(state, identity, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID: "capabilities", AcceptFeatures: []string{string(feature)},
	}))
	result := modelCommandResult[protocol.FaceCapabilitiesResult](t, state, protocol.FaceOperationCapabilitiesGet, "")
	if !slices.Contains(result.Features, feature) {
		t.Fatalf("capabilities omitted %s", feature)
	}
}

func modelCommandResult[T any](t *testing.T, state *connection, operation protocol.FaceOperation, secret string) T {
	t.Helper()
	if accepted := nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted); accepted.Operation != operation {
		t.Fatalf("accepted operation = %q, want %q", accepted.Operation, operation)
	}
	result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	if result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("result = %#v", result)
	}
	if secret != "" && (strings.Contains(string(result.Data), secret) || strings.Contains(string(result.Data), `"api_key"`)) {
		t.Fatal("response included a plaintext key")
	}
	data, err := protocol.StrictDecode[T](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type thinkingFixtureProvider struct{}

func (thinkingFixtureProvider) Chat(context.Context, *llm.LLMRequest) (*llm.LLMResponse, error) {
	return &llm.LLMResponse{Content: "reply", ReasoningContent: "内部思考"}, nil
}

func TestThinkingFeatureGatesLiveResumeAndHistory(t *testing.T) {
	fixture := newGatewayFixtureWithProvider(t, 32, thinkingFixtureProvider{})
	id := "thinking-conversation"
	createConversation(t, fixture, id)
	modernID := registerTestChatIdentity(t, fixture, "thinking-modern", protocol.FaceScopeHandsRead)
	legacyID := registerTestChatIdentity(t, fixture, "thinking-legacy", protocol.FaceScopeHandsRead)
	modern, legacy := newGatewayTestConnection(32, modernID), newGatewayTestConnection(32, legacyID)
	fixture.gateway.mu.Lock()
	fixture.gateway.connections[modern.peer], fixture.gateway.connections[legacy.peer] = modern, legacy
	fixture.gateway.mu.Unlock()
	negotiateModelFeatures(t, fixture, modern, modernID, protocol.FaceFeatureChatThinking)
	subscribeForStream(t, fixture.gateway, modern, modernID, id, []protocol.FaceTransientType{protocol.FaceTransientChatDelta})
	subscribeForStream(t, fixture.gateway, legacy, legacyID, id, []protocol.FaceTransientType{protocol.FaceTransientChatDelta})
	fixture.gateway.handleChat(modern, modernID, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "turn", ConversationID: id, Content: "hello",
	}))
	nextPayload[protocol.FaceAccepted](t, modern, protocol.TypeFaceAccepted)
	first := nextPayload[protocol.FaceChatDelta](t, modern, protocol.TypeFaceChatDelta)
	second := nextPayload[protocol.FaceChatDelta](t, modern, protocol.TypeFaceChatDelta)
	if first.Kind != "thinking" || first.Delta != "内部思考" || first.Seq != 1 ||
		second.Kind == "thinking" || second.Delta != "reply" || second.Seq != 2 || second.Offset != 0 {
		t.Fatalf("thinking connection deltas = %#v %#v", first, second)
	}
	legacyDelta := nextPayload[protocol.FaceChatDelta](t, legacy, protocol.TypeFaceChatDelta)
	if legacyDelta.Delta != "reply" || legacyDelta.Kind != "" || legacyDelta.Seq != 1 {
		t.Fatalf("legacy delta = %#v", legacyDelta)
	}
	if end := nextPayload[protocol.FaceChatStreamEnd](t, modern, protocol.TypeFaceChatStreamEnd); end.LastSeq != 2 {
		t.Fatalf("thinking stream end = %#v", end)
	}
	if end := nextPayload[protocol.FaceChatStreamEnd](t, legacy, protocol.TypeFaceChatStreamEnd); end.LastSeq != 1 {
		t.Fatalf("legacy stream end = %#v", end)
	}
	nextPayload[protocol.FaceResult](t, modern, protocol.TypeFaceResult)
	for _, tc := range []struct {
		state    *connection
		identity protocol.FaceIdentity
		thinking string
		lastSeq  int64
	}{{modern, modernID, "内部思考", 2}, {legacy, legacyID, "", 1}} {
		fixture.gateway.handleChatStreamGet(tc.state, tc.identity, commandEnvelope(t, protocol.TypeFaceChatStreamGet, protocol.FaceChatStreamGet{
			RequestID: "resume", ConversationID: id, TargetRequestID: "turn",
		}))
		stream := modelCommandResult[protocol.ChatStreamGetResult](t, tc.state, protocol.FaceOperationChatStreamGet, "")
		if !stream.Terminal || stream.LastSeq != tc.lastSeq || stream.Responses[0].Thinking != tc.thinking {
			t.Fatalf("resumed stream = %#v", stream)
		}
		fixture.gateway.handleConversationMessages(tc.state, tc.identity, commandEnvelope(t, protocol.TypeFaceConversationMessages, protocol.FaceConversationMessages{
			RequestID: "history", ConversationID: id,
		}))
		page := modelCommandResult[protocol.ConversationMessagesResult](t, tc.state, protocol.FaceOperationConversationMessages, "")
		if len(page.Messages) != 2 || page.Messages[1].ReasoningContent != tc.thinking {
			t.Fatalf("message page = %#v", page)
		}
		fixture.gateway.handleConversationSnapshot(tc.state, tc.identity, commandEnvelope(t, protocol.TypeFaceConversationSnapshot, protocol.FaceConversationSnapshot{
			RequestID: "snapshot", ConversationID: id,
		}))
		nextPayload[protocol.FaceAccepted](t, tc.state, protocol.TypeFaceAccepted)
		snapshot := nextPayload[protocol.FaceSnapshot](t, tc.state, protocol.TypeFaceSnapshot)
		if len(snapshot.Snapshot.Messages) != 2 || snapshot.Snapshot.Messages[1].ReasoningContent != tc.thinking {
			t.Fatalf("snapshot history = %#v", snapshot.Snapshot.Messages)
		}
	}
}
