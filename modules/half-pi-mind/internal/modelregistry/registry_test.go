package modelregistry

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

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
