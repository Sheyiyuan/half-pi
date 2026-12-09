package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadWebOptions(t *testing.T) {
	for _, tc := range []struct {
		name        string
		settings    string
		wantOrigins []string
		wantWebDir  string
		invalid     bool
	}{
		{name: "default"},
		{
			name:        "valid options",
			settings:    `cors_allowed_origins = ["https://example.com", "http://localhost:5173", "http://[::1]:5173"]` + "\n" + `web_dir = "web/dist"`,
			wantOrigins: []string{"https://example.com", "http://localhost:5173", "http://[::1]:5173"},
			wantWebDir:  "web/dist",
		},
		{name: "wildcard", settings: `cors_allowed_origins = ["*"]`, invalid: true},
		{name: "wildcard host", settings: `cors_allowed_origins = ["https://*.example.com"]`, invalid: true},
		{name: "empty", settings: `cors_allowed_origins = [""]`, invalid: true},
		{name: "invalid URL", settings: `cors_allowed_origins = ["https://"]`, invalid: true},
		{name: "invalid port", settings: `cors_allowed_origins = ["https://example.com:65536"]`, invalid: true},
		{name: "invalid IP literal", settings: `cors_allowed_origins = ["https://[invalid]"]`, invalid: true},
		{name: "scheme", settings: `cors_allowed_origins = ["ftp://example.com"]`, invalid: true},
		{name: "path", settings: `cors_allowed_origins = ["https://example.com/page"]`, invalid: true},
		{name: "trailing slash", settings: `cors_allowed_origins = ["https://example.com/"]`, invalid: true},
		{name: "query", settings: `cors_allowed_origins = ["https://example.com?a=b"]`, invalid: true},
		{name: "empty query", settings: `cors_allowed_origins = ["https://example.com?"]`, invalid: true},
		{name: "fragment", settings: `cors_allowed_origins = ["https://example.com#fragment"]`, invalid: true},
		{name: "empty fragment", settings: `cors_allowed_origins = ["https://example.com#"]`, invalid: true},
		{name: "userinfo", settings: `cors_allowed_origins = ["https://user@example.com"]`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte("[server]\n"+tc.settings+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), "server.cors_allowed_origins[0]") {
					t.Fatalf("Load error = %v, want invalid origin", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.Server.CORSAllowedOrigins, tc.wantOrigins) {
				t.Errorf("CORSAllowedOrigins = %q, want %q", cfg.Server.CORSAllowedOrigins, tc.wantOrigins)
			}
			wantWebDir := tc.wantWebDir
			if wantWebDir != "" {
				wantWebDir = filepath.Join(dir, wantWebDir)
			}
			if cfg.Server.WebDir != wantWebDir {
				t.Errorf("WebDir = %q, want %q", cfg.Server.WebDir, wantWebDir)
			}
		})
	}
}

func TestLoadContextEvidenceControls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[server]\ndisable_tool_output_capture = true\ndisable_report_context = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Server.DisableToolOutputCapture || !cfg.Server.DisableReportContext || !cfg.Server.ReconcileTasks {
		t.Fatalf("server configuration = %+v", cfg.Server)
	}
}

func TestLoadMaxToolSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, tc := range []struct {
		setting string
		want    int
		invalid bool
	}{
		{},
		{setting: "max_tool_steps = 10", want: 10},
		{setting: "max_tool_steps = -1", invalid: true},
	} {
		if err := os.WriteFile(path, []byte("[server]\n"+tc.setting+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if tc.invalid {
			if err == nil || !strings.Contains(err.Error(), "server.max_tool_steps") {
				t.Fatalf("Load(%q) should reject the negative cap: %v", tc.setting, err)
			}
		} else if err != nil || cfg.Server.MaxToolSteps != tc.want {
			t.Fatalf("Load(%q) config = %+v, err = %v", tc.setting, cfg, err)
		}
	}
}

func TestResolveProvider(t *testing.T) {
	cfg := &Config{
		LLM: LLMConfig{
			Providers: []ProviderCfg{
				{Name: "deepseek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-test"},
			},
		},
	}

	rp, err := cfg.ResolveProvider("deepseek")
	if err != nil {
		t.Fatalf("ResolveProvider 失败: %v", err)
	}
	if rp.BaseURL != "https://api.deepseek.com/v1" {
		t.Errorf("BaseURL = %q", rp.BaseURL)
	}
	if rp.APIKey != "sk-test" {
		t.Errorf("APIKey = %q", rp.APIKey)
	}
}

func TestResolveProviderMissing(t *testing.T) {
	cfg := &Config{}
	_, err := cfg.ResolveProvider("nonexistent")
	if err == nil {
		t.Error("期望错误，得到 nil")
	}
}

func TestResolveProviderEmptyKey(t *testing.T) {
	cfg := &Config{
		LLM: LLMConfig{
			Providers: []ProviderCfg{
				{Name: "deepseek", BaseURL: "https://api.deepseek.com/v1"},
			},
		},
	}
	_, err := cfg.ResolveProvider("deepseek")
	if err == nil {
		t.Error("空 api_key 应报错")
	}
}

func TestLoadResolvesScriptedProviderPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	config := `[llm]
default_model = "fixture"

[[llm.providers]]
name = "fixture"
adapter = "scripted"
script_path = "fixtures/chat.json"

[[llm.models]]
id = "fixture"
provider = "fixture"
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	model, err := cfg.ResolveModel("fixture")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "fixtures", "chat.json")
	if model.Adapter != "scripted" || model.ScriptPath != want || model.APIKey != "" {
		t.Fatalf("resolved model = %+v", model)
	}
}

func TestLoadAppliesDisabledCompactDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `[llm]
[[llm.providers]]
name = "fixture"
adapter = "scripted"
script_path = "fixture.json"
[[llm.models]]
id = "fixture"
provider = "fixture"
context_window = 32768
max_tokens = 2048
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Compact.Enabled || cfg.Compact.Automatic || cfg.Compact.ProviderMarginTokens != 1024 ||
		cfg.Compact.PolicyVersion != "compact-v1" || cfg.Compact.Profile != "default" {
		t.Fatalf("compact defaults = %+v", cfg.Compact)
	}
	model, err := cfg.ResolveModel("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if model.ContextWindow != 32768 || model.MaxTokens != 2048 {
		t.Fatalf("resolved token limits = %+v", model)
	}
}

func TestResolveProviderDoesNotUseScriptPathToBypassCredentials(t *testing.T) {
	for _, provider := range []ProviderCfg{
		{Name: "scripted", Adapter: "scripted"},
		{Name: "openai", Adapter: "openai", ScriptPath: "fixture.json"},
	} {
		cfg := &Config{LLM: LLMConfig{Providers: []ProviderCfg{provider}}}
		if _, err := cfg.ResolveProvider(provider.Name); err == nil {
			t.Fatalf("ResolveProvider(%+v) succeeded", provider)
		}
	}
}

func TestResolveModel(t *testing.T) {
	cfg := &Config{
		LLM: LLMConfig{
			Providers: []ProviderCfg{
				{Name: "deepseek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-test"},
			},
			Models: []ModelCfg{
				{ID: "ds-v4-flash", Name: "deepseek-v4-flash", Provider: "deepseek", MaxTokens: 8192, Temperature: 0.3},
			},
		},
	}

	rm, err := cfg.ResolveModel("ds-v4-flash")
	if err != nil {
		t.Fatalf("ResolveModel 失败: %v", err)
	}
	if rm.Name != "deepseek-v4-flash" {
		t.Errorf("Name = %q", rm.Name)
	}
	if rm.Endpoint != "https://api.deepseek.com/v1" {
		t.Errorf("Endpoint = %q", rm.Endpoint)
	}
	if rm.APIKey != "sk-test" {
		t.Errorf("APIKey = %q", rm.APIKey)
	}
	if rm.MaxTokens != 8192 {
		t.Errorf("MaxTokens = %d", rm.MaxTokens)
	}
}

func TestResolveModelNameFallback(t *testing.T) {
	cfg := &Config{
		LLM: LLMConfig{
			Providers: []ProviderCfg{
				{Name: "qwen", BaseURL: "https://dashscope.aliyuncs.com", APIKey: "sk-qwen"},
			},
			Models: []ModelCfg{
				{ID: "qwen3.7-plus", Provider: "qwen"},
			},
		},
	}

	rm, err := cfg.ResolveModel("qwen3.7-plus")
	if err != nil {
		t.Fatalf("ResolveModel 失败: %v", err)
	}
	// name 省略时等于 id
	if rm.Name != "qwen3.7-plus" {
		t.Errorf("Name = %q, 期望回退到 id", rm.Name)
	}
}

func TestEnvOverride(t *testing.T) {
	t.Setenv("LLM_DEEPSEEK_API_KEY", "sk-from-env")

	cfg := &Config{
		LLM: LLMConfig{
			Providers: []ProviderCfg{
				{Name: "deepseek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-config"},
			},
		},
	}

	// Load 应用环境变量覆盖
	// 模拟 Load 行为
	for i := range cfg.LLM.Providers {
		if cfg.LLM.Providers[i].Name == "deepseek" {
			cfg.LLM.Providers[i].APIKey = os.Getenv("LLM_DEEPSEEK_API_KEY")
		}
	}

	rp, err := cfg.ResolveProvider("deepseek")
	if err != nil {
		t.Fatalf("ResolveProvider 失败: %v", err)
	}
	if rp.APIKey != "sk-from-env" {
		t.Errorf("APIKey = %q, 期望环境变量覆盖", rp.APIKey)
	}
}

func TestSanitized(t *testing.T) {
	cfg := &Config{
		LLM: LLMConfig{
			Providers: []ProviderCfg{
				{Name: "deepseek", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-abcdef123456"},
			},
		},
	}

	cp := cfg.Sanitized()
	if cp.LLM.Providers[0].APIKey != "<redacted>" {
		t.Errorf("脱敏结果 = %q", cp.LLM.Providers[0].APIKey)
	}
	if cfg.LLM.Providers[0].APIKey != "sk-abcdef123456" {
		t.Error("原始配置被修改")
	}
}
