package store

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestModelCatalogAuditAndDefaults(t *testing.T) {
	db := managementAuditTestStore(t)
	ctx := t.Context()
	audit := ManagementAudit{
		RequestID: "provider-change", Source: "face", Actor: "actor", Operation: protocol.TypeFaceProviderUpsert,
		TargetType: "llm_provider", TargetID: "primary", Status: "succeeded", CreatedAt: time.Now().UTC(),
	}
	provider := protocol.FaceProviderUpsert{Name: "primary", Adapter: "deepseek", BaseURL: "https://example.test", APIKey: "secret-fixture"}
	if _, err := db.UpsertLLMProvider(ctx, provider, audit); err != nil {
		t.Fatal(err)
	}
	modelAudit := audit
	modelAudit.Operation, modelAudit.TargetType = protocol.TypeFaceModelUpsert, "llm_model"
	for _, id := range []string{"one", "two"} {
		modelAudit.TargetID = id
		result, err := db.UpsertLLMModel(ctx, protocol.FaceModelUpsert{
			ID: id, Name: id, Provider: "primary", ContextWindow: 384000, ContextWindowOptions: []int{384000, 65536, 65536},
			SupportsReasoning: true, ReasoningLevels: []string{"high", "max"}, DefaultReasoningEffort: "max",
		}, modelAudit)
		if err != nil || result.IsDefault != (id == "one") ||
			result.DefaultReasoningEffort != "max" || !slices.Equal(result.ContextWindowOptions, []int{65536, 384000}) {
			t.Fatalf("initial model = %#v, %v", result, err)
		}
	}
	if err := db.DeleteLLMProvider(ctx, "primary", audit); !errors.Is(err, ErrModelConflict) {
		t.Fatalf("deleted referenced provider: %v", err)
	}
	if err := db.DeleteLLMModel(ctx, "one", modelAudit); !errors.Is(err, ErrModelConflict) {
		t.Fatalf("deleted default model: %v", err)
	}
	if _, err := db.SetDefaultLLMModel(ctx, "two", modelAudit); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteLLMModel(ctx, "one", modelAudit); err != nil {
		t.Fatal(err)
	}
	catalog, err := db.FaceModelCatalog(ctx)
	if err != nil || catalog.DefaultModelID != "two" || len(catalog.Models) != 1 ||
		catalog.Models[0].DefaultReasoningEffort != "max" || !slices.Equal(catalog.Models[0].ContextWindowOptions, []int{65536, 384000}) {
		t.Fatalf("catalog = %#v, %v", catalog, err)
	}
	var saved string
	if err := db.db.QueryRow(`SELECT request_id || source || actor || operation || target_type || target_id ||
		target_label || status || code || message FROM management_audits WHERE operation = ?`,
		protocol.TypeFaceProviderUpsert).Scan(&saved); err != nil || strings.Contains(saved, provider.APIKey) {
		t.Fatal("provider credentials leaked into the audit")
	}
	if _, err := db.db.Exec(`CREATE TRIGGER reject_catalog_audit BEFORE INSERT ON management_audits
		BEGIN SELECT RAISE(ABORT, 'audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	provider.APIKey = "new-key"
	if _, err := db.UpsertLLMProvider(ctx, provider, audit); err == nil {
		t.Fatal("catalog change succeeded with a failed audit")
	}
	persisted, err := db.GetLLMProvider(ctx, provider.Name)
	if err != nil || persisted.APIKey != "secret-fixture" {
		t.Fatal("catalog change was not rolled back after failed audit")
	}
}

func TestModelCatalogSeedCompletesMissingTOMLKeyWithoutRestoringClearedKey(t *testing.T) {
	db := managementAuditTestStore(t)
	ctx := t.Context()
	provider := LLMProvider{Name: "toml", Adapter: "openai", BaseURL: "https://api.example.test/v1"}
	models := []protocol.FaceModelView{{ID: "seeded", Name: "seeded", Provider: provider.Name, IsDefault: true}}
	if err := db.SeedLLMModels(ctx, []LLMProvider{provider}, models); err != nil {
		t.Fatal(err)
	}
	provider.APIKey = "file-key"
	if err := db.SeedLLMModels(ctx, []LLMProvider{provider}, models); err != nil {
		t.Fatal(err)
	}
	saved, err := db.GetLLMProvider(ctx, provider.Name)
	if err != nil || saved.APIKey != provider.APIKey {
		t.Fatal("TOML key did not fill initially missing key")
	}
	audit := ManagementAudit{
		RequestID: "clear", Source: "face", Actor: "actor", Operation: protocol.TypeFaceProviderUpsert,
		TargetType: "llm_provider", TargetID: provider.Name, Status: "succeeded", CreatedAt: time.Now().UTC(),
	}
	if _, err := db.UpsertLLMProvider(ctx, protocol.FaceProviderUpsert{
		Name: provider.Name, Adapter: provider.Adapter, BaseURL: provider.BaseURL, ClearAPIKey: true,
	}, audit); err != nil {
		t.Fatal(err)
	}
	if err := db.SeedLLMModels(ctx, []LLMProvider{provider}, models); err != nil {
		t.Fatal(err)
	}
	saved, err = db.GetLLMProvider(ctx, provider.Name)
	if err != nil || saved.APIKey != "" {
		t.Fatal("a Face-cleared key was restored from TOML")
	}
}

func TestLegacyModelOptionsMigrationRunsOnce(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "mind.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	providers := []LLMProvider{
		{Name: "desk", Adapter: "deepseek"}, {Name: "open", Adapter: "openai"},
		{Name: "claude", Adapter: "anthropic"}, {Name: "google", Adapter: "gemini"},
	}
	models := []protocol.FaceModelView{
		{ID: "ds-v4-flash", Name: "deepseek-flash", Provider: "desk", ContextWindow: 272000, IsDefault: true},
		{ID: "legacy-reasoner", Name: "deepseek-reasoner", Provider: "open", ContextWindow: 65536},
		{ID: "open", Name: "gpt-5.4", Provider: "open", ContextWindow: 1050000},
		{ID: "claude", Name: "claude-opus-4-6", Provider: "claude", ContextWindow: 200000},
		{ID: "google", Name: "gemini-2.5-pro", Provider: "google"},
		{ID: "custom", Name: "custom", Provider: "open", ContextWindow: 65536},
		{ID: "user-levels", Name: "o3", Provider: "open", ContextWindow: 200000,
			SupportsReasoning: true, ReasoningLevels: []string{"low"}},
	}
	if err := db.SeedLLMModels(ctx, providers, models); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"default_reasoning_effort", "context_window_options_json"} {
		if _, err := db.db.Exec("ALTER TABLE llm_models DROP COLUMN " + column); err != nil {
			t.Fatal(err)
		}
	}
	reopen := func() {
		t.Helper()
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		next, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		db = next
	}
	reopen()

	for _, tc := range []struct {
		id, effort string
		tiers      []int
		levels     []string
	}{
		{"ds-v4-flash", "high", []int{65536, 131072, 262144}, []string{"none", "low", "high", "max"}},
		{"legacy-reasoner", "high", []int{32768, 65536}, []string{"low", "high", "max"}},
		{"open", "medium", []int{128000, 272000, 1050000}, []string{"none", "low", "medium", "high", "xhigh"}},
		{"claude", "high", []int{200000}, []string{"none", "low", "medium", "high", "max"}},
		{"google", "medium", []int{131072, 262144, 524288, 1048576}, []string{"low", "medium", "high"}},
		{"custom", "", nil, nil},
		{"user-levels", "", []int{64000, 128000, 200000}, []string{"low"}},
	} {
		model, _, err := db.ResolveLLMModel(ctx, tc.id)
		if err != nil || model.SupportsReasoning != (len(tc.levels) > 0) || model.DefaultReasoningEffort != tc.effort ||
			!slices.Equal(model.ReasoningLevels, tc.levels) || !slices.Equal(model.ContextWindowOptions, tc.tiers) {
			t.Errorf("migrated %s = %#v, %v", tc.id, model, err)
		}
	}

	model := models[0]
	_, err = db.UpsertLLMModel(ctx, protocol.FaceModelUpsert{
		ID: model.ID, Name: model.Name, Provider: model.Provider, ContextWindow: model.ContextWindow,
	}, ManagementAudit{
		RequestID: "disable", Source: "face", Actor: "actor", Operation: protocol.TypeFaceModelUpsert,
		TargetType: "llm_model", TargetID: model.ID, Status: "succeeded", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	reopen()
	persisted, _, err := db.ResolveLLMModel(ctx, model.ID)
	if err != nil || persisted.SupportsReasoning || persisted.DefaultReasoningEffort != "" ||
		len(persisted.ReasoningLevels) != 0 || len(persisted.ContextWindowOptions) != 0 {
		t.Fatalf("migration overwrote deliberate edits: %#v, %v", persisted, err)
	}
}

func TestLegacyDeepSeekMaxTokensMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "deepseek-max-tokens.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	providers := []LLMProvider{
		{Name: "deepseek", Adapter: "deepseek", BaseURL: "https://api.deepseek.com"},
		{Name: "openai", Adapter: "openai", BaseURL: "https://api.openai.com/v1"},
	}
	models := []protocol.FaceModelView{
		{ID: "ds-v4-flash", Name: "deepseek-flash", Provider: "deepseek", ContextWindow: 1000000, MaxTokens: 8192, IsDefault: true},
		{ID: "deepseek-flash", Name: "deepseek-flash", Provider: "deepseek", ContextWindow: 1000000, MaxTokens: 65536},
		{ID: "deepseek-v4-flash", Name: "deepseek-v4-flash", Provider: "deepseek", ContextWindow: 1000000, MaxTokens: 8192},
		{ID: "deepseek-v4-pro", Name: "deepseek-v4-pro", Provider: "deepseek", ContextWindow: 1000000, MaxTokens: 65536},
		{ID: "custom-flash", Name: "deepseek-flash", Provider: "deepseek", ContextWindow: 1000000, MaxTokens: 16384},
		{ID: "zero-flash", Name: "deepseek-flash", Provider: "deepseek", ContextWindow: 1000000, MaxTokens: 0},
		{ID: "deepseek-chat", Name: "deepseek-chat", Provider: "deepseek", ContextWindow: 131072, MaxTokens: 8192},
		{ID: "openai-flash", Name: "deepseek-flash", Provider: "openai", ContextWindow: 1000000, MaxTokens: 8192},
	}
	if err := db.SeedLLMModels(ctx, providers, models); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	db = reopened

	// Re-run migration explicitly to verify idempotency.
	if err := db.migrateLLMModelOptions(); err != nil {
		t.Fatal(err)
	}

	want := map[string]int{
		"ds-v4-flash":       393216,
		"deepseek-flash":    393216,
		"deepseek-v4-flash": 393216,
		"deepseek-v4-pro":   393216,
		"custom-flash":      16384,
		"zero-flash":        0,
		"deepseek-chat":     8192,
		"openai-flash":      8192,
	}
	for id, wantMax := range want {
		model, _, err := db.ResolveLLMModel(ctx, id)
		if err != nil || model.MaxTokens != wantMax {
			t.Errorf("%s max_tokens = %d (err=%v), want %d", id, model.MaxTokens, err, wantMax)
		}
	}
}
