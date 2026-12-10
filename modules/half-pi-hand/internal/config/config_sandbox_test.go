package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSandboxDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	raw := `
[server]
url = "grpcs://127.0.0.1:15708"
token = "11111111111111111111111111111111"
application_key = "22222222222222222222222222222222"

[hand]
id = "sandbox-default"
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Hand.Sandbox.Mode != "auto" {
		t.Fatalf("mode = %q, want auto", cfg.Hand.Sandbox.Mode)
	}
	if !cfg.Hand.Sandbox.NetworkAllowed() {
		t.Fatal("allow_network should default to true")
	}
	if !cfg.Hand.Sandbox.EscalateAllowed() {
		t.Fatal("allow_escalate should default to true")
	}
}

func TestLoadSandboxExplicitAndInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "explicit.toml")
	raw := `
[hand.sandbox]
mode = "read-only"
allow_network = false
allow_escalate = false
bwrap_path = "/custom/bwrap"
extra_ro_paths = ["/opt/tools"]
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load explicit: %v", err)
	}
	if cfg.Hand.Sandbox.Mode != "read-only" {
		t.Fatalf("mode = %q, want read-only", cfg.Hand.Sandbox.Mode)
	}
	if cfg.Hand.Sandbox.NetworkAllowed() {
		t.Fatal("allow_network should be false")
	}
	if cfg.Hand.Sandbox.EscalateAllowed() {
		t.Fatal("allow_escalate should be false")
	}
	if cfg.Hand.Sandbox.BwrapPath != "/custom/bwrap" {
		t.Fatalf("bwrap_path = %q", cfg.Hand.Sandbox.BwrapPath)
	}
	if len(cfg.Hand.Sandbox.ExtraROPaths) != 1 || cfg.Hand.Sandbox.ExtraROPaths[0] != "/opt/tools" {
		t.Fatalf("extra_ro_paths = %+v", cfg.Hand.Sandbox.ExtraROPaths)
	}

	invalidPath := filepath.Join(dir, "invalid.toml")
	if err := os.WriteFile(invalidPath, []byte("[hand.sandbox]\nmode = \"bogus\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(invalidPath); err == nil {
		t.Fatal("expected error for invalid hand.sandbox.mode")
	}
}

func TestWriteDefaultIncludesSandbox(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "default.toml")
	if err := WriteDefault(path); err != nil {
		t.Fatalf("WriteDefault: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.Hand.Sandbox.Mode != "auto" || !cfg.Hand.Sandbox.NetworkAllowed() || !cfg.Hand.Sandbox.EscalateAllowed() {
		t.Fatalf("unexpected default sandbox config: %+v", cfg.Hand.Sandbox)
	}
}
