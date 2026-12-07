package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testToken = "00112233445566778899aabbccddeeff"
	testKey   = "ffeeddccbbaa99887766554433221100"
)

func TestLoadAppliesDefaultsAndEnvironmentOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "face", "config.toml")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	content := `[server]
url = ""
token = "bad"
application_key = "bad"

[face]
id = "bad"
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HALF_PI_FACE_SERVER", "https://127.0.0.1:27017")
	t.Setenv("FACE_TOKEN", testToken)
	t.Setenv("HALF_PI_FACE_APPLICATION_KEY", testKey)
	t.Setenv("HALF_PI_FACE_TLS_CA_FILE", "private-ca.pem")
	t.Setenv("HALF_PI_FACE_ID", "agent-face")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.URL != "https://127.0.0.1:27017" || cfg.Server.Token != testToken || cfg.Server.TLSCAFile != "private-ca.pem" ||
		cfg.Server.ApplicationKey != testKey || cfg.Face.ID != "agent-face" || cfg.Face.Mode != ModeTUI {
		t.Fatalf("loaded config = %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsInvalidCredentialsAndMode(t *testing.T) {
	valid := Config{
		Server: ServerConfig{URL: DefaultServerURL, Token: testToken, ApplicationKey: testKey},
		Face:   FaceConfig{ID: "face-1", Mode: ModeHeadless},
	}
	tests := []struct {
		name string
		edit func(*Config)
		want string
	}{
		{name: "label", edit: func(cfg *Config) { cfg.Face.ID = "bad label" }, want: "face.id"},
		{name: "token", edit: func(cfg *Config) { cfg.Server.Token = "bad" }, want: "server.token"},
		{name: "same secrets", edit: func(cfg *Config) { cfg.Server.ApplicationKey = testToken }, want: "must differ"},
		{name: "mode", edit: func(cfg *Config) { cfg.Face.Mode = "unknown" }, want: "face.mode"},
		{name: "URL credentials", edit: func(cfg *Config) { cfg.Server.URL = "https://user@example.com" }, want: "user info"},
		{name: "HTTP URL", edit: func(cfg *Config) { cfg.Server.URL = "http://example.com" }, want: "absolute https://"},
		{name: "relative URL", edit: func(cfg *Config) { cfg.Server.URL = "/api/v1" }, want: "absolute https://"},
		{name: "legacy URL", edit: func(cfg *Config) { cfg.Server.URL = "ws://example.com/ws" }, want: "absolute https://"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := valid
			test.edit(&cfg)
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate error = %v", err)
			}
		})
	}
}

func TestValidateAcceptsRemoteHTTPS(t *testing.T) {
	cfg := Config{
		Server: ServerConfig{URL: "https://192.0.2.10:15707", Token: testToken, ApplicationKey: testKey},
		Face:   FaceConfig{ID: "remote-face", Mode: ModeHeadless},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("remote HTTPS URL rejected: %v", err)
	}
}

func TestLoadAppliesModeEnvironmentOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "face.toml")
	content := `[server]
token = "` + testToken + `"
application_key = "` + testKey + `"

[face]
id = "face-1"
mode = "tui"
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HALF_PI_FACE_MODE", ModeHeadless)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Face.Mode != ModeHeadless {
		t.Fatalf("face.mode = %q", cfg.Face.Mode)
	}
}

func TestWriteDefaultDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "face", "config.toml")
	if err := WriteDefault(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteDefault(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "custom" {
		t.Fatalf("config = %q, %v", data, err)
	}
}
