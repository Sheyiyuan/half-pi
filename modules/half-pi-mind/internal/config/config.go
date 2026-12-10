// Package config handles TOML configuration loading.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// ── 配置结构 ──

type Config struct {
	Server     ServerConfig     `toml:"server" json:"server"`
	Artifacts  ArtifactConfig   `toml:"artifacts" json:"artifacts"`
	LLM        LLMConfig        `toml:"llm" json:"llm"`
	Compact    CompactCfg       `toml:"compact" json:"compact"`
	Security   SecurityConfig   `toml:"security" json:"security"`
	Storage    StorageConfig    `toml:"storage" json:"storage"`
	Delegation DelegationConfig `toml:"delegation" json:"delegation"`
	Rule       RuleConfig       `toml:"rule" json:"rule"`
}

// ArtifactConfig 配置会话产物配额、保留期和回收间隔。
type ArtifactConfig struct {
	MaxFileBytes         int64         `toml:"max_file_bytes" json:"max_file_bytes"`
	MaxConversationBytes int64         `toml:"max_conversation_bytes" json:"max_conversation_bytes"`
	MaxTotalBytes        int64         `toml:"max_total_bytes" json:"max_total_bytes"`
	DefaultTTL           time.Duration `toml:"default_ttl" json:"default_ttl"`
	GCInterval           time.Duration `toml:"gc_interval" json:"gc_interval"`
}

// RuleConfig 配置单条既有后台任务失败报告规则与独立的自动分析开关。
type RuleConfig struct {
	Enabled        bool      `toml:"enabled" json:"enabled"`
	AutoAnalysis   bool      `toml:"auto_analysis" json:"auto_analysis"`
	ID             string    `toml:"id" json:"id"`
	Revision       int64     `toml:"revision" json:"revision"`
	ConversationID string    `toml:"conversation_id" json:"conversation_id"`
	HandID         string    `toml:"hand_id" json:"hand_id"`
	PrincipalID    string    `toml:"principal_id" json:"principal_id"`
	TaskIDs        []string  `toml:"task_ids" json:"task_ids"`
	ExpiresAt      time.Time `toml:"expires_at" json:"expires_at"`
}

// DelegationConfig 仅允许指定会话和持久 Face 主体发起单设备委派。
type DelegationConfig struct {
	Enabled         bool     `toml:"enabled" json:"enabled"`
	WorkEnabled     bool     `toml:"work_enabled" json:"work_enabled"`
	ApproveDetails  bool     `toml:"approve_details" json:"approve_details"`
	Model           string   `toml:"model" json:"model"`
	ConversationIDs []string `toml:"conversation_ids" json:"conversation_ids"`
	PrincipalIDs    []string `toml:"principal_ids" json:"principal_ids"`
}

// CompactCfg 配置会话上下文压缩。缺少整个 section 时保持禁用并使用安全默认值。
type CompactCfg struct {
	Enabled                   bool    `toml:"enabled" json:"enabled"`
	Automatic                 bool    `toml:"automatic" json:"automatic"`
	Provider                  string  `toml:"provider" json:"provider"`
	Model                     string  `toml:"model" json:"model"`
	TimeoutMS                 int     `toml:"timeout_ms" json:"timeout_ms"`
	MaxTokens                 int     `toml:"max_tokens" json:"max_tokens"`
	HighWatermark             float64 `toml:"high_watermark" json:"high_watermark"`
	LowWatermark              float64 `toml:"low_watermark" json:"low_watermark"`
	ReservedOutputTokens      int     `toml:"reserved_output_tokens" json:"reserved_output_tokens"`
	ProviderMarginTokens      int     `toml:"provider_margin_tokens" json:"provider_margin_tokens"`
	MaxConcurrent             int     `toml:"max_concurrent" json:"max_concurrent"`
	RateLimitInitialBackoffMS int     `toml:"rate_limit_initial_backoff_ms" json:"rate_limit_initial_backoff_ms"`
	RateLimitMaxBackoffMS     int     `toml:"rate_limit_max_backoff_ms" json:"rate_limit_max_backoff_ms"`
	SummaryWarningNodes       int     `toml:"summary_warning_nodes" json:"summary_warning_nodes"`
	SummaryWarningBytes       int64   `toml:"summary_warning_bytes" json:"summary_warning_bytes"`
	PolicyVersion             string  `toml:"policy_version" json:"policy_version"`
	Profile                   string  `toml:"profile" json:"profile"`
}

// DefaultCompactCfg 返回第一版 Compact 的默认配置。
func DefaultCompactCfg() CompactCfg {
	return CompactCfg{
		TimeoutMS: 30_000, MaxTokens: 2048,
		HighWatermark: 0.80, LowWatermark: 0.60,
		ProviderMarginTokens: 1024, MaxConcurrent: 1,
		RateLimitInitialBackoffMS: 5000, RateLimitMaxBackoffMS: 300_000,
		SummaryWarningNodes: 100, SummaryWarningBytes: 16 << 20,
		PolicyVersion: "compact-v1", Profile: "default",
	}
}

// SecurityConfig 配置内置安全组件。
type SecurityConfig struct {
	Review SecurityReviewConfig `toml:"review" json:"review"`
}

// SecurityReviewConfig 配置独立 AI Reviewer。
type SecurityReviewConfig struct {
	Enabled       bool   `toml:"enabled" json:"enabled"`
	Provider      string `toml:"provider" json:"provider"`
	Model         string `toml:"model" json:"model"`
	TimeoutMS     int    `toml:"timeout_ms" json:"timeout_ms"`
	MaxTokens     int    `toml:"max_tokens" json:"max_tokens"`
	PolicyVersion string `toml:"policy_version" json:"policy_version"`
	Profile       string `toml:"profile" json:"profile"`
}

// ServerConfig 配置 Face HTTPS、Hand gRPC 及可选的静态 WebUI。
type ServerConfig struct {
	Host                     string   `toml:"host" json:"host"`
	Port                     int      `toml:"port" json:"port"`
	HandGRPCPort             int      `toml:"hand_grpc_port" json:"hand_grpc_port"`
	TLSCertFile              string   `toml:"tls_cert_file" json:"tls_cert_file"`
	TLSKeyFile               string   `toml:"tls_key_file" json:"tls_key_file"`
	Enabled                  bool     `toml:"enabled" json:"enabled"`
	AllowLocalTools          *bool    `toml:"allow_local_tools" json:"allow_local_tools,omitempty"`
	EnableWebTools           bool     `toml:"enable_web_tools" json:"enable_web_tools"`
	CORSAllowedOrigins       []string `toml:"cors_allowed_origins" json:"cors_allowed_origins"`
	WebDir                   string   `toml:"web_dir" json:"web_dir"`
	ReconcileTasks           bool     `toml:"reconcile_tasks" json:"reconcile_tasks"`
	MaxToolSteps             int      `toml:"max_tool_steps" json:"max_tool_steps"`
	DisableToolOutputCapture bool     `toml:"disable_tool_output_capture" json:"disable_tool_output_capture"`
	DisableReportContext     bool     `toml:"disable_report_context" json:"disable_report_context"`
}

type LLMConfig struct {
	DefaultProvider string        `toml:"default_provider" json:"default_provider"`
	DefaultModel    string        `toml:"default_model" json:"default_model"`
	Providers       []ProviderCfg `toml:"providers" json:"providers"`
	Models          []ModelCfg    `toml:"models" json:"models"`
}

type ProviderCfg struct {
	Name       string `toml:"name" json:"name"`
	Adapter    string `toml:"adapter" json:"adapter"`
	BaseURL    string `toml:"base_url" json:"base_url"`
	APIKey     string `toml:"api_key" json:"api_key"`
	ScriptPath string `toml:"script_path" json:"script_path"`
	fileAPIKey *string
}

// ConfiguredAPIKey 返回文件配置中的密钥，不把环境密钥复制到持久目录。
func (p ProviderCfg) ConfiguredAPIKey() string {
	if p.fileAPIKey != nil {
		return *p.fileAPIKey
	}
	return p.APIKey
}

type ModelCfg struct {
	SupportsReasoning      bool     `toml:"supports_reasoning" json:"supports_reasoning,omitempty"`
	ReasoningLevels        []string `toml:"reasoning_levels" json:"reasoning_levels,omitempty"`
	DefaultReasoningEffort string   `toml:"default_reasoning_effort" json:"default_reasoning_effort,omitempty"`
	ContextWindowOptions   []int    `toml:"context_window_options" json:"context_window_options,omitempty"`
	ID                     string   `toml:"id" json:"id"`
	Name                   string   `toml:"name,omitempty" json:"name,omitempty"`
	Provider               string   `toml:"provider" json:"provider"`
	Capabilities           []string `toml:"capabilities" json:"capabilities"`
	ContextWindow          int      `toml:"context_window" json:"context_window"`
	MaxTokens              int      `toml:"max_tokens" json:"max_tokens"`
	Temperature            float64  `toml:"temperature" json:"temperature"`
	InputPrice             float64  `toml:"input_price_per_1k" json:"input_price_per_1k"`
	OutputPrice            float64  `toml:"output_price_per_1k" json:"output_price_per_1k"`
}

type StorageConfig struct {
	DataDir string `toml:"data_dir" json:"data_dir"`
	LogDir  string `toml:"log_dir" json:"log_dir"`
}

// ── 解析后的运行时配置 ──

// ResolvedProvider 是解析完成的提供商信息，可直接用于初始化 LLM 适配器。
type ResolvedProvider struct {
	Name       string
	Adapter    string
	BaseURL    string
	APIKey     string
	ScriptPath string
}

// ResolvedModel 是解析完成的模型信息。
type ResolvedModel struct {
	ID            string
	Name          string // 实际传入 API 的模型名
	Provider      string
	Adapter       string // 适配器类型
	Capabilities  []string
	ContextWindow int
	MaxTokens     int
	Temperature   float64
	InputPrice    float64
	OutputPrice   float64
	Endpoint      string // 解析后的 API 端点
	APIKey        string // 解析后的密钥
	ScriptPath    string // Scripted adapter 的 fixture 路径
}

// ── 配置加载 ──

// Load 读取并校验 TOML 配置文件。
func Load(path string) (*Config, error) {
	cfg := Config{Compact: DefaultCompactCfg(), Server: ServerConfig{HandGRPCPort: 15708, ReconcileTasks: true}}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}
	if a := cfg.Artifacts; a.MaxFileBytes < 0 || a.MaxFileBytes > 256<<20 ||
		a.MaxConversationBytes < 0 || a.MaxTotalBytes < 0 || a.DefaultTTL < 0 || a.GCInterval < 0 {
		return nil, fmt.Errorf("invalid artifacts configuration: limits and durations must be non-negative, max_file_bytes is capped at 256 MiB")
	}
	if cfg.Server.MaxToolSteps < 0 {
		return nil, fmt.Errorf("server.max_tool_steps must be non-negative")
	}
	if cfg.Delegation.WorkEnabled && (!cfg.Delegation.Enabled || cfg.Delegation.ApproveDetails) {
		return nil, fmt.Errorf("delegation.work_enabled requires enabled delegation with approve_details disabled")
	}
	for i, origin := range cfg.Server.CORSAllowedOrigins {
		if _, ok := NormalizeCORSOrigin(origin); !ok {
			return nil, fmt.Errorf("server.cors_allowed_origins[%d] must be an HTTP(S) origin with only a host and optional port", i)
		}
	}
	for _, setting := range []*string{&cfg.Server.TLSCertFile, &cfg.Server.TLSKeyFile, &cfg.Server.WebDir} {
		if *setting != "" && !filepath.IsAbs(*setting) {
			*setting = filepath.Join(filepath.Dir(path), *setting)
		}
	}

	// 用环境变量覆盖 api_key：LLM_{NAME}_API_KEY
	for i := range cfg.LLM.Providers {
		if cfg.LLM.Providers[i].ScriptPath != "" && !filepath.IsAbs(cfg.LLM.Providers[i].ScriptPath) {
			cfg.LLM.Providers[i].ScriptPath = filepath.Clean(filepath.Join(filepath.Dir(path), cfg.LLM.Providers[i].ScriptPath))
		}
		envKey := fmt.Sprintf("LLM_%s_API_KEY", strings.ToUpper(strings.ReplaceAll(cfg.LLM.Providers[i].Name, "-", "_")))
		if v := os.Getenv(envKey); v != "" {
			fileKey := cfg.LLM.Providers[i].APIKey
			cfg.LLM.Providers[i].fileAPIKey = &fileKey
			cfg.LLM.Providers[i].APIKey = v
		}
	}

	return &cfg, nil
}

var corsHostname = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// NormalizeCORSOrigin 校验 HTTP(S) 源并返回用于精确匹配的规范形式。
func NormalizeCORSOrigin(origin string) (string, bool) {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return "", false
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", false
		}
		host = "[" + addr.String() + "]"
	} else if !corsHostname.MatchString(host) {
		return "", false
	}
	normalized := u.Scheme + "://" + strings.ToLower(host)
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", false
		}
		if (u.Scheme == "http" && number == 80) || (u.Scheme == "https" && number == 443) {
			return normalized, true
		}
		normalized += ":" + strconv.FormatUint(number, 10)
	}
	return normalized, true
}

// ── 模型 / 提供商解析 ──

// ResolveProvider 按名称查找提供商。
func (c *Config) ResolveProvider(name string) (*ResolvedProvider, error) {
	for _, p := range c.LLM.Providers {
		if p.Name == name {
			if p.Adapter == "scripted" && p.ScriptPath == "" {
				return nil, fmt.Errorf("provider %s has no script_path set", name)
			}
			if p.Adapter != "scripted" && p.APIKey == "" {
				return nil, fmt.Errorf("provider %s has no api_key set", name)
			}
			return &ResolvedProvider{
				Name: p.Name, Adapter: p.Adapter, BaseURL: p.BaseURL,
				APIKey: p.APIKey, ScriptPath: p.ScriptPath,
			}, nil
		}
	}
	return nil, fmt.Errorf("provider not found in config: %s", name)
}

// ResolveModel 按 id 查找模型，同时解析其提供商信息。
func (c *Config) ResolveModel(id string) (*ResolvedModel, error) {
	var model *ModelCfg
	for i := range c.LLM.Models {
		if c.LLM.Models[i].ID == id {
			model = &c.LLM.Models[i]
			break
		}
	}
	if model == nil {
		return nil, fmt.Errorf("model not found in config: %s", id)
	}

	rp, err := c.ResolveProvider(model.Provider)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve provider %s for model %s: %w", id, model.Provider, err)
	}

	name := model.Name
	if name == "" {
		name = model.ID
	}

	return &ResolvedModel{
		ID:            model.ID,
		Name:          name,
		Provider:      model.Provider,
		Adapter:       rp.Adapter,
		Capabilities:  model.Capabilities,
		ContextWindow: model.ContextWindow,
		MaxTokens:     model.MaxTokens,
		Temperature:   model.Temperature,
		InputPrice:    model.InputPrice,
		OutputPrice:   model.OutputPrice,
		Endpoint:      rp.BaseURL,
		APIKey:        rp.APIKey,
		ScriptPath:    rp.ScriptPath,
	}, nil
}

// ── 脱敏 ──

func (c *Config) Sanitized() *Config {
	cp := *c

	// 深拷贝 Providers（脱敏 api_key）
	providers := make([]ProviderCfg, len(cp.LLM.Providers))
	for i, p := range cp.LLM.Providers {
		if p.APIKey != "" {
			p.APIKey = "<redacted>"
		}
		providers[i] = p
	}
	cp.LLM.Providers = providers

	// 深拷贝 Models（与 Providers 一致）
	models := make([]ModelCfg, len(cp.LLM.Models))
	copy(models, cp.LLM.Models)
	cp.LLM.Models = models

	return &cp
}
