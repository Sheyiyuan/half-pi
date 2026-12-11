package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	mindlifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/setup"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestConversationManagerAllowsFaceSetupWithoutAPIKey(t *testing.T) {
	t.Setenv("LLM_SETUP_FIXTURE_API_KEY", "")
	db, err := store.New(filepath.Join(t.TempDir(), "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	approvals, err := approval.New(approval.Config{Auditor: db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = approvals.Close() })
	authority := remoteexec.NewAuthority(hub.New(), remoteexec.NewRegistry(db), nil)
	t.Cleanup(func() { _ = authority.Close() })
	tasks := remoteexec.NewTaskService(authority, db)
	cfg := &config.Config{
		Server: config.ServerConfig{Enabled: true}, Compact: config.DefaultCompactCfg(),
		LLM: config.LLMConfig{
			DefaultModel: "model",
			Providers: []config.ProviderCfg{
				{Name: "setup-fixture", Adapter: "openai", BaseURL: "https://fixture.example/v1"},
			},
			Models: []config.ModelCfg{{ID: "model", Provider: "setup-fixture"}},
		},
	}
	env := &setup.Env{SkillsDir: t.TempDir()}
	manager, err := newConversationManager(env, cfg, db, nil, approvals, authority, tasks, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close(t.Context()) })
	actor, err := manager.Create("First conversation")
	if err != nil {
		t.Fatal(err)
	}
	var missing *modelregistry.MissingAPIKeyError
	if _, err := actor.Chat(t.Context(), "hello"); !errors.As(err, &missing) || missing.Provider != "setup-fixture" {
		t.Fatalf("Chat with missing key returned %v", err)
	}
	cfg.Server.Enabled = false
	if _, err := newConversationManager(env, cfg, db, nil, approvals, authority, tasks, nil, nil, false); !errors.As(err, &missing) {
		t.Fatalf("local-only startup with missing key returned %v", err)
	}
}

func TestWorkspaceReviewerResolvesCurrentSettings(t *testing.T) {
	ctx := t.Context()
	t.Setenv("LLM_REVIEW_MISSING_API_KEY", "")
	const policyVersion = "workspace-review-v1"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                `json:"model"`
			MaxTokens int                   `json:"max_tokens"`
			Thinking  struct{ Type string } `json:"thinking"`
			Tools     []json.RawMessage     `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode reviewer model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Thinking.Type != "disabled" || len(req.Tools) != 0 {
			t.Errorf("upstream reviewer request has thinking %q and %d tools", req.Thinking.Type, len(req.Tools))
		}
		verdict := fmt.Sprintf(`{"schema_version":1,"decision":"allow","reason_code":"safe_operation","summary":%q,"policy_version":%q}`,
			fmt.Sprintf("%s with %d tokens", req.Model, req.MaxTokens), policyVersion)
		if err := json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": verdict}}}}); err != nil {
			t.Errorf("encode reviewer model response: %v", err)
		}
	}))
	t.Cleanup(upstream.Close)
	workDir := t.TempDir()
	db, err := store.New(filepath.Join(workDir, "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	models := modelregistry.New(db)
	const defaultID, overrideID, pinID, missingID = "workspace-default", "session-model", "pinned-model", "missing-key-model"
	const primaryProvider, missingProvider = "review-provider", "review-missing"
	if err := models.Seed(ctx, config.LLMConfig{
		DefaultModel: defaultID,
		Providers: []config.ProviderCfg{
			{Name: primaryProvider, Adapter: "deepseek", BaseURL: upstream.URL, APIKey: "fixture-key"},
			{Name: missingProvider, Adapter: "deepseek", BaseURL: upstream.URL},
		},
		Models: []config.ModelCfg{
			{ID: defaultID, Provider: primaryProvider}, {ID: overrideID, Provider: primaryProvider},
			{ID: pinID, Provider: primaryProvider}, {ID: missingID, Provider: missingProvider},
		},
	}); err != nil {
		t.Fatal(err)
	}
	group, err := db.UpsertGroup(workDir)
	if err != nil {
		t.Fatal(err)
	}
	const conversationID = "review-conversation"
	if err := db.CreateSession(group.ID, conversationID); err != nil {
		t.Fatal(err)
	}

	audit := store.ManagementAudit{Source: "face", Actor: "test", Status: "succeeded", CreatedAt: time.Now().UTC()}
	setPin := func(requestID, id string) {
		t.Helper()
		entry := audit
		entry.RequestID, entry.Operation = requestID, protocol.TypeFaceSettingsSet
		if _, err := db.UpdateWorkspaceSettings(ctx, protocol.FaceSettingsSet{ReviewModelID: &id}, entry); err != nil {
			t.Fatal(err)
		}
	}
	setConversationModel := func(requestID, id string) {
		t.Helper()
		entry := audit
		entry.RequestID, entry.Operation = requestID, protocol.TypeFaceConversationSettingsSet
		entry.TargetType, entry.TargetID = "session", conversationID
		if _, err := db.SetSessionModelSettings(ctx, protocol.FaceConversationSettingsSet{ConversationID: conversationID, ModelID: &id}, entry); err != nil {
			t.Fatal(err)
		}
	}
	checkTarget := func(reviewer *mindlifecycle.DynamicAIReviewer, conversation, provider, model string, tokens int) {
		t.Helper()
		verdict, err := reviewer.Review(ctx, mindlifecycle.ReviewRequest{ConversationID: conversation})
		if err != nil || verdict.Decision != mindlifecycle.ReviewAllow || verdict.ProviderID != provider || verdict.ModelID != model ||
			verdict.Profile != "workspace-review" || verdict.Summary != fmt.Sprintf("%s with %d tokens", model, tokens) {
			t.Fatalf("review verdict = %+v, err=%v, want %s/%s with %d tokens", verdict, err, provider, model, tokens)
		}
	}
	const legacyProviderID, legacyModelID = "legacy-provider", "legacy-model"
	legacyProvider, err := llm.New("deepseek", upstream.URL, "fixture-key", legacyModelID)
	if err != nil {
		t.Fatal(err)
	}
	legacyTarget := &mindlifecycle.ResolvedReviewTarget{Provider: legacyProvider, ProviderID: legacyProviderID, ModelID: legacyModelID}
	cfg := config.SecurityReviewConfig{
		Enabled: true, Model: legacyModelID, TimeoutMS: 1500, MaxTokens: 256, PolicyVersion: policyVersion, Profile: "workspace-review",
	}
	legacy, err := newWorkspaceReviewer(cfg, db, models, legacyTarget)
	if err != nil {
		t.Fatal(err)
	}
	setConversationModel("set-conversation-override", overrideID)
	setPin("set-workspace-pin", pinID)
	checkTarget(legacy, conversationID, primaryProvider, pinID, 256)
	setPin("clear-workspace-pin", "")
	checkTarget(legacy, conversationID, legacyProviderID, legacyModelID, 256)

	cfg.Enabled = false
	follow, err := newWorkspaceReviewer(cfg, db, models, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkTarget(follow, conversationID, primaryProvider, overrideID, 512)
	checkTarget(follow, "", primaryProvider, defaultID, 512)
	setConversationModel("clear-conversation-override", "")
	checkTarget(follow, conversationID, primaryProvider, defaultID, 512)
	setConversationModel("set-conversation-missing-key", missingID)
	verdict, err := follow.Review(ctx, mindlifecycle.ReviewRequest{ConversationID: conversationID})
	var missingKey *modelregistry.MissingAPIKeyError
	if !errors.As(err, &missingKey) || missingKey.Provider != missingProvider || verdict.Decision != mindlifecycle.ReviewRequireUser ||
		verdict.ReasonCode != "reviewer_unavailable" || verdict.ProviderID != missingProvider || verdict.ModelID != missingID {
		t.Fatalf("missing-key review verdict = %+v, err=%v", verdict, err)
	}
}
