package modelregistry

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestDiscoverEnrichesOfficialModelsAndPreservesLiveMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"models":[
			{"name":"models/a-brand-new","displayName":"New Gemini","inputTokenLimit":10000,"outputTokenLimit":2000,"thinking":true,"supportedGenerationMethods":["generateContent"]},
			{"name":"models/gemini-2.5-flash","displayName":"Upstream Flash","inputTokenLimit":99999,"outputTokenLimit":1000,"supportedGenerationMethods":["generateContent"]}
		]}`)
	}))
	defer server.Close()
	registry := newDiscoveryRegistry(t, []store.LLMProvider{
		{Name: "custom-gemini", Adapter: "gemini", BaseURL: server.URL, APIKey: "fixture-api-key"},
		{Name: "other", Adapter: "openai"},
	}, []protocol.FaceModelView{
		{ID: "registered-alias", Name: "gemini-2.5-flash", Provider: "custom-gemini", IsDefault: true},
		{ID: "a-brand-new", Name: "a-brand-new", Provider: "other"},
	})
	result, err := registry.Discover(t.Context(), "custom-gemini")
	if err != nil || result.Provider != "custom-gemini" || len(result.Models) != 2 {
		t.Fatalf("Discover = %#v, %v", result, err)
	}
	known := result.Models[0]
	var preset protocol.FaceOfficialModelPreset
	for _, item := range LoadOfficialCatalog().Models {
		if item.ID == "gemini-2.5-flash" && item.Provider == "gemini" {
			preset = item
			break
		}
	}
	if known.ID != "gemini-2.5-flash" || known.Name != known.ID || known.Provider != result.Provider ||
		known.DisplayName != preset.DisplayName || known.ContextWindow != preset.ContextWindow || known.MaxTokens != preset.MaxTokens ||
		known.LongContextThreshold != preset.LongContextThreshold || known.SupportsReasoning != preset.SupportsReasoning ||
		!known.AlreadyConfigured || known.DefaultReasoningEffort != preset.DefaultReasoningEffort || known.DocURL != preset.DocURL ||
		!slices.Equal(known.ContextWindowOptions, preset.ContextWindowOptions) || !slices.Equal(known.ReasoningLevels, preset.ReasoningLevels) {
		t.Fatalf("official model = %#v", known)
	}
	newModel := result.Models[1]
	if newModel.ID != "a-brand-new" || newModel.Name != newModel.ID || newModel.Provider != result.Provider ||
		newModel.DisplayName != "New Gemini" || newModel.ContextWindow != 10000 || newModel.MaxTokens != 2000 ||
		!newModel.SupportsReasoning || newModel.AlreadyConfigured {
		t.Fatalf("new model = %#v", newModel)
	}
}

func TestDiscoverSortsAndCapsModels(t *testing.T) {
	const key = "fixture-runtime-api-key"
	t.Setenv("LLM_DISCOVERY_CLAUDE_API_KEY", key)
	type model struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	}
	models := []model{{ID: "claude-sonnet-5-5"}, {ID: "claude-haiku-5-5"}}
	for i := 210; i >= 0; i-- {
		models = append(models, model{ID: fmt.Sprintf("a-%03d", i), DisplayName: fmt.Sprintf("New model %d", i)})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != key {
			t.Error("discovery did not use the environment key")
		}
		_ = json.NewEncoder(w).Encode(map[string][]model{"data": models})
	}))
	defer server.Close()
	registry := newDiscoveryRegistry(t, []store.LLMProvider{{Name: "discovery-claude", Adapter: "anthropic", BaseURL: server.URL}}, nil)
	result, err := registry.Discover(t.Context(), "discovery-claude")
	if err != nil || len(result.Models) != protocol.MaxFaceProviderDiscoveredModels {
		t.Fatalf("discovered model count = %d, error = %v", len(result.Models), err)
	}
	if result.Models[0].ID != "claude-haiku-5-5" || result.Models[1].ID != "claude-sonnet-5-5" {
		t.Fatalf("first models = %#v", result.Models[:2])
	}
	for i, m := range result.Models[2:] {
		if m.ID != fmt.Sprintf("a-%03d", i) || m.DisplayName != fmt.Sprintf("New model %d", i) {
			t.Fatalf("discovered model at position %d = %#v", i+2, m)
		}
	}
}

func TestDiscoverHandlesMissingProvidersAndKeysAndEmptyLists(t *testing.T) {
	t.Setenv("LLM_DISCOVERY_NO_KEY_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer server.Close()
	registry := newDiscoveryRegistry(t, []store.LLMProvider{
		{Name: "discovery-no-key", Adapter: "openai"},
		{Name: "discovery-script", Adapter: "scripted"},
		{Name: "discovery-empty", Adapter: "openai", BaseURL: server.URL, APIKey: "fixture-api-key"},
	}, nil)
	if _, err := registry.Discover(t.Context(), "discovery-no-key"); err == nil {
		t.Fatal("expected missing key error")
	} else {
		var missing *MissingAPIKeyError
		if !errors.As(err, &missing) || missing.Provider != "discovery-no-key" {
			t.Fatalf("missing key error = %v", err)
		}
	}
	if _, err := registry.Discover(t.Context(), "discovery-script"); !errors.Is(err, ErrDiscoverUnsupported) {
		t.Fatalf("scripted provider error = %v", err)
	}
	if _, err := registry.Discover(t.Context(), "discovery-unknown"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown provider error = %v", err)
	}
	result, err := registry.Discover(t.Context(), "discovery-empty")
	if err != nil || result.Provider != "discovery-empty" || result.Models == nil || len(result.Models) != 0 {
		t.Fatalf("empty discovery = %#v, %v", result, err)
	}
}

func newDiscoveryRegistry(t *testing.T, providers []store.LLMProvider, models []protocol.FaceModelView) *Registry {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	db, err := store.New(filepath.Join(t.TempDir(), "discovery.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.SeedLLMModels(t.Context(), providers, models); err != nil {
		t.Fatal(err)
	}
	return New(db)
}

func TestTOMLSeedAndReasoningResolution(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configPath, []byte(`
[llm]
default_model = "custom"
[[llm.providers]]
name = "provider"
adapter = "openai"
[[llm.models]]
id = "custom"
provider = "provider"
supports_reasoning = true
reasoning_levels = ["high", "max"]
default_reasoning_effort = "max"
context_window = 272000
context_window_options = [272000, 64000, 64000]
[[llm.models]]
id = "plain"
provider = "provider"
`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.New(filepath.Join(dir, "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	registry := New(db)
	if err := registry.Seed(ctx, cfg.LLM); err != nil {
		t.Fatal(err)
	}
	group, err := db.UpsertGroup(dir)
	if err != nil {
		t.Fatal(err)
	}
	const conversation = "new"
	if err := db.CreateSession(group.ID, conversation); err != nil {
		t.Fatal(err)
	}
	resolved, err := registry.Resolve(ctx, conversation, false)
	if err != nil || resolved.ReasoningEffort != "max" || resolved.ContextWindow != 272000 ||
		!slices.Equal(resolved.Model.ContextWindowOptions, []int{64000, 272000}) {
		t.Fatalf("seeded model = %#v, %v", resolved, err)
	}

	for _, tc := range []struct{ model, override, want string }{
		{"custom", "high", "high"},
		{"custom", "", "max"},
		{"plain", "none", "none"},
		{"plain", "", ""},
	} {
		_, err := db.SetSessionModelSettings(ctx, protocol.FaceConversationSettingsSet{
			ConversationID: conversation, ModelID: &tc.model, ReasoningEffort: &tc.override,
		}, store.ManagementAudit{
			RequestID: "settings", Source: "face", Actor: "actor", Operation: protocol.TypeFaceConversationSettingsSet,
			TargetType: "session", TargetID: conversation, Status: "succeeded", CreatedAt: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := registry.Resolve(ctx, conversation, false)
		if err != nil || resolved.ReasoningEffort != tc.want {
			t.Errorf("%s override %q = %q, %v", tc.model, tc.override, resolved.ReasoningEffort, err)
		}
	}
}
