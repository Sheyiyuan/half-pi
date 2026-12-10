// Package modelregistry 从持久目录解析会话模型，并创建对应的提供商。
package modelregistry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

// ErrDiscoverUnsupported 表示该提供商适配器不支持实时模型发现。
var ErrDiscoverUnsupported = errors.New("provider adapter does not support live model discovery")

// MissingAPIKeyError 表示该提供商还未设置可用密钥。
type MissingAPIKeyError struct{ Provider string }

func (e *MissingAPIKeyError) Error() string {
	return fmt.Sprintf("provider %s has no api_key configured; configure it in Face Model Settings or config.toml", e.Provider)
}

// Resolved 描述冻结于一次 Chat 的有效模型设置。
type Resolved struct {
	Model           protocol.FaceModelView
	Provider        llm.Provider
	ContextWindow   int
	ReasoningEffort string
	SupportsVision  bool
}

// Registry 为每次 Chat 读取 SQLite，并保留脚本提供商的有状态 fixture。
type Registry struct {
	db      *store.Store
	mu      sync.Mutex
	scripts map[string]llm.Provider
}

// New 创建 SQLite 模型解析器。
func New(db *store.Store) *Registry {
	return &Registry{db: db, scripts: make(map[string]llm.Provider)}
}

// Seed 用 TOML 配置初始化尚未管理的模型目录。
func (r *Registry) Seed(ctx context.Context, cfg config.LLMConfig) error {
	providers := make([]store.LLMProvider, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providers = append(providers, store.LLMProvider{
			Name: p.Name, Adapter: p.Adapter, BaseURL: p.BaseURL, APIKey: p.ConfiguredAPIKey(), ScriptPath: p.ScriptPath,
		})
	}
	defaultID := cfg.DefaultModel
	if defaultID == "" && len(cfg.Models) > 0 {
		defaultID = cfg.Models[0].ID
		if cfg.DefaultProvider != "" {
			for _, m := range cfg.Models {
				if m.Provider == cfg.DefaultProvider {
					defaultID = m.ID
					break
				}
			}
		}
	}
	models := make([]protocol.FaceModelView, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		name := m.Name
		if name == "" {
			name = m.ID
		}
		models = append(models, protocol.FaceModelView{
			ID: m.ID, Name: name, Provider: m.Provider, Capabilities: m.Capabilities,
			ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens, Temperature: m.Temperature,
			SupportsReasoning: m.SupportsReasoning, ReasoningLevels: m.ReasoningLevels, IsDefault: m.ID == defaultID,
			DefaultReasoningEffort: m.DefaultReasoningEffort, ContextWindowOptions: m.ContextWindowOptions,
		})
	}
	return r.db.SeedLLMModels(ctx, providers, models)
}

// Default 读取初始化预算所需的默认模型，并验证其提供商可用。
func (r *Registry) Default(ctx context.Context) (protocol.FaceModelView, error) {
	resolved, err := r.ResolveModel(ctx, "")
	return resolved.Model, err
}

// ResolveModel 解析指定模型的提供商；空 ID 使用工作区默认模型。
func (r *Registry) ResolveModel(ctx context.Context, modelID string) (Resolved, error) {
	model, provider, err := r.db.ResolveLLMModel(ctx, modelID)
	resolved := Resolved{Model: model, ContextWindow: model.ContextWindow, SupportsVision: SupportsVision(model)}
	if err != nil {
		return resolved, err
	}
	resolved.Provider, err = r.provider(provider, model.Name)
	return resolved, err
}

// Resolve 为指定会话准备一次 Chat，或只解析 Compact 预算所需的元数据。
func (r *Registry) Resolve(ctx context.Context, sessionID string, requireProvider bool) (Resolved, error) {
	settings, model, provider, err := r.db.ResolveSessionLLMModel(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return Resolved{}, fmt.Errorf("no conversation model configured; select a model in Face Model Settings")
	}
	if err != nil {
		return Resolved{}, fmt.Errorf("resolve conversation model: %w", err)
	}
	resolved := Resolved{Model: model, ContextWindow: model.ContextWindow, SupportsVision: SupportsVision(model)}
	if settings.ContextWindow > 0 && (model.ContextWindow == 0 || settings.ContextWindow <= model.ContextWindow) {
		resolved.ContextWindow = settings.ContextWindow
	}
	if settings.ReasoningEffort != "" && (model.SupportsReasoning || settings.ReasoningEffort == "none") {
		resolved.ReasoningEffort = settings.ReasoningEffort
	} else if model.SupportsReasoning {
		resolved.ReasoningEffort = model.DefaultReasoningEffort
	}
	if requireProvider {
		resolved.Provider, err = r.provider(provider, model.Name)
	}
	return resolved, err
}

func (r *Registry) provider(p store.LLMProvider, model string) (llm.Provider, error) {
	if p.Adapter != "scripted" {
		key := p.RuntimeAPIKey()
		if key == "" {
			return nil, &MissingAPIKeyError{Provider: p.Name}
		}
		return llm.New(p.Adapter, p.BaseURL, key, model)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if provider := r.scripts[p.ScriptPath]; provider != nil {
		return provider, nil
	}
	provider, err := llm.NewScriptedProviderFromFile(p.ScriptPath)
	if err != nil {
		return nil, err
	}
	r.scripts[p.ScriptPath] = provider
	return provider, nil
}

// Discover 拉取指定提供商的模型列表，并合并官方预设和已配置状态。
func (r *Registry) Discover(ctx context.Context, providerName string) (protocol.FaceProviderModelsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	p, err := r.db.GetLLMProvider(ctx, providerName)
	if err != nil {
		return protocol.FaceProviderModelsResult{}, err
	}
	if p.Adapter == "scripted" {
		return protocol.FaceProviderModelsResult{}, ErrDiscoverUnsupported
	}
	apiKey := p.RuntimeAPIKey()
	if apiKey == "" {
		return protocol.FaceProviderModelsResult{}, &MissingAPIKeyError{Provider: p.Name}
	}
	rawModels, err := llm.ListModels(ctx, p.Adapter, p.BaseURL, apiKey)
	if err != nil {
		return protocol.FaceProviderModelsResult{}, err
	}
	catalog, err := r.db.FaceModelCatalog(ctx)
	if err != nil {
		return protocol.FaceProviderModelsResult{}, err
	}
	configured := make(map[string]bool)
	for _, model := range catalog.Models {
		if model.Provider == p.Name {
			configured[model.ID], configured[model.Name] = true, true
		}
	}
	official := make(map[string]protocol.FaceOfficialModelPreset)
	for _, preset := range LoadOfficialCatalog().Models {
		if preset.Provider == p.Adapter || preset.Provider == p.Name {
			official[preset.ID], official[preset.Name] = preset, preset
		}
	}
	slices.SortFunc(rawModels, func(a, b llm.DiscoveredModel) int {
		_, aKnown := official[a.ID]
		_, bKnown := official[b.ID]
		if aKnown != bKnown {
			if aKnown {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	rawModels = rawModels[:min(len(rawModels), protocol.MaxFaceProviderDiscoveredModels)]
	result := protocol.FaceProviderModelsResult{Provider: p.Name, Models: make([]protocol.FaceDiscoveredModel, 0, len(rawModels))}
	for _, live := range rawModels {
		model := protocol.FaceDiscoveredModel{
			ID: live.ID, Name: live.ID, Provider: p.Name, DisplayName: live.DisplayName,
			ContextWindow: live.ContextWindow, MaxTokens: live.MaxTokens, SupportsReasoning: live.SupportsReasoning,
			AlreadyConfigured: configured[live.ID],
		}
		if model.DisplayName == "" {
			model.DisplayName = live.ID
		}
		if preset, ok := official[live.ID]; ok {
			if preset.DisplayName != "" {
				model.DisplayName = preset.DisplayName
			}
			if preset.ContextWindow != 0 {
				model.ContextWindow = preset.ContextWindow
			}
			if preset.MaxTokens != 0 {
				model.MaxTokens = preset.MaxTokens
			}
			model.ContextWindowOptions = slices.Clone(preset.ContextWindowOptions)
			model.LongContextThreshold = preset.LongContextThreshold
			model.SupportsReasoning = preset.SupportsReasoning
			model.ReasoningLevels = slices.Clone(preset.ReasoningLevels)
			model.DefaultReasoningEffort = preset.DefaultReasoningEffort
			model.DocURL = preset.DocURL
		}
		result.Models = append(result.Models, model)
	}
	return result, nil
}

// Test 检查提供商或指定模型的连通性。返回消息由本地生成。
func (r *Registry) Test(ctx context.Context, name, modelID string) (protocol.FaceProviderTestResult, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	var p store.LLMProvider
	var modelName string
	var err error
	if modelID == "" {
		p, err = r.db.GetLLMProvider(ctx, name)
	} else {
		var model protocol.FaceModelView
		model, p, err = r.db.ResolveLLMModel(ctx, modelID)
		if err == nil && p.Name != name {
			return protocol.FaceProviderTestResult{}, sql.ErrNoRows
		}
		modelName = model.Name
	}
	if err != nil {
		return protocol.FaceProviderTestResult{}, err
	}
	var result protocol.FaceProviderTestResult
	apiKey := p.RuntimeAPIKey()
	switch {
	case p.Adapter == "scripted":
		_, err := r.provider(p, modelName)
		result.OK = err == nil
		result.Message = "Scripted provider fixture is unavailable"
		if result.OK {
			result.Message = "Scripted provider fixture loaded"
		}
	case apiKey == "":
		result.Message = (&MissingAPIKeyError{Provider: p.Name}).Error()
	default:
		result.OK, result.Message = llm.Probe(ctx, p.Adapter, p.BaseURL, apiKey, modelName)
	}
	result.LatencyMS = time.Since(started).Milliseconds()
	return result, nil
}
