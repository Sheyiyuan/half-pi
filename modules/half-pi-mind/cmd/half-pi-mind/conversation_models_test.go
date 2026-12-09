package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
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
	manager, err := newConversationManager(env, cfg, db, nil, approvals, authority, tasks, false)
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
	if _, err := newConversationManager(env, cfg, db, nil, approvals, authority, tasks, false); !errors.As(err, &missing) {
		t.Fatalf("local-only startup with missing key returned %v", err)
	}
}
