package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const llmProvidersSchema = `CREATE TABLE IF NOT EXISTS llm_providers (
	name TEXT PRIMARY KEY, adapter TEXT NOT NULL, base_url TEXT NOT NULL DEFAULT '',
	api_key TEXT NOT NULL DEFAULT '', script_path TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL
)`

const llmModelsSchema = `CREATE TABLE IF NOT EXISTS llm_models (
	id TEXT PRIMARY KEY, name TEXT NOT NULL, provider TEXT NOT NULL,
	capabilities_json TEXT NOT NULL DEFAULT '[]', context_window INTEGER NOT NULL DEFAULT 0,
	max_tokens INTEGER NOT NULL DEFAULT 0, temperature REAL NOT NULL DEFAULT 0,
	supports_reasoning INTEGER NOT NULL DEFAULT 0, reasoning_levels_json TEXT NOT NULL DEFAULT '[]',
	default_reasoning_effort TEXT NOT NULL DEFAULT '',
	context_window_options_json TEXT NOT NULL DEFAULT '[]',
	is_default INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL,
	FOREIGN KEY (provider) REFERENCES llm_providers(name) ON DELETE RESTRICT
)`

// ErrModelConflict 表示目录变更与现有引用或凭据绑定冲突。
var ErrModelConflict = errors.New("model catalog conflict")

// ErrModelSettings 表示会话设置与有效模型不匹配。
var ErrModelSettings = errors.New("invalid conversation model settings")

// LLMProvider 是内部提供商配置。密钥和脚本路径只在服务端使用。
type LLMProvider struct {
	Name, Adapter, BaseURL string
	APIKey                 string `json:"-"`
	ScriptPath             string `json:"-"`
	UpdatedAt              time.Time
}

// RuntimeAPIKey 优先使用存储密钥，缺省时从环境读取。
func (p LLMProvider) RuntimeAPIKey() string {
	if p.APIKey != "" {
		return p.APIKey
	}
	return providerEnvKey(p.Name)
}

func providerEnvKey(name string) string {
	return os.Getenv("LLM_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_API_KEY")
}

const modelColumns = "id, name, provider, capabilities_json, context_window, max_tokens, temperature, supports_reasoning, reasoning_levels_json, default_reasoning_effort, context_window_options_json, is_default"
const providerColumns = "name, adapter, base_url, api_key, script_path, updated_at"

func scanLLMModel(row credentialScanner) (protocol.FaceModelView, error) {
	var m protocol.FaceModelView
	var caps, levels, contextOptions string
	if err := row.Scan(&m.ID, &m.Name, &m.Provider, &caps, &m.ContextWindow, &m.MaxTokens, &m.Temperature,
		&m.SupportsReasoning, &levels, &m.DefaultReasoningEffort, &contextOptions, &m.IsDefault); err != nil {
		return m, err
	}
	if err := json.Unmarshal([]byte(caps), &m.Capabilities); err != nil {
		return m, fmt.Errorf("decode model capabilities: %w", err)
	}
	if err := json.Unmarshal([]byte(levels), &m.ReasoningLevels); err != nil {
		return m, fmt.Errorf("decode model reasoning levels: %w", err)
	}
	if err := json.Unmarshal([]byte(contextOptions), &m.ContextWindowOptions); err != nil {
		return m, fmt.Errorf("decode model context window options: %w", err)
	}
	return m, nil
}

func scanLLMProvider(row credentialScanner) (LLMProvider, error) {
	var p LLMProvider
	var updated int64
	err := row.Scan(&p.Name, &p.Adapter, &p.BaseURL, &p.APIKey, &p.ScriptPath, &updated)
	p.UpdatedAt = time.UnixMilli(updated).UTC()
	return p, err
}

func lookupLLMModel(ctx context.Context, tx *sql.Tx, id string) (protocol.FaceModelView, error) {
	if id == "" {
		return scanLLMModel(tx.QueryRowContext(ctx, "SELECT "+modelColumns+" FROM llm_models WHERE is_default = 1"))
	}
	return scanLLMModel(tx.QueryRowContext(ctx, "SELECT "+modelColumns+" FROM llm_models WHERE id = ?", id))
}

func lookupLLMProvider(ctx context.Context, tx *sql.Tx, name string) (LLMProvider, error) {
	return scanLLMProvider(tx.QueryRowContext(ctx, "SELECT "+providerColumns+" FROM llm_providers WHERE name = ?", name))
}

// FaceModelCatalog 读取同一目录快照并只投影公开字段。
func (s *Store) FaceModelCatalog(ctx context.Context) (protocol.FaceModelListResult, error) {
	result := protocol.FaceModelListResult{Providers: []protocol.FaceProviderView{}, Models: []protocol.FaceModelView{}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT name, adapter, base_url, api_key <> '', updated_at FROM llm_providers ORDER BY name`)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var p protocol.FaceProviderView
		var updated int64
		if err := rows.Scan(&p.Name, &p.Adapter, &p.BaseURL, &p.APIKeySet, &updated); err != nil {
			rows.Close()
			return result, err
		}
		p.UpdatedAt = time.UnixMilli(updated).UTC()
		p.BaseURL = publicProviderURL(p.BaseURL)
		p.APIKeySet = p.APIKeySet || providerEnvKey(p.Name) != ""
		result.Providers = append(result.Providers, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return result, err
	}
	rows, err = tx.QueryContext(ctx, "SELECT "+modelColumns+" FROM llm_models ORDER BY id")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		model, err := scanLLMModel(rows)
		if err != nil {
			return result, err
		}
		result.Models = append(result.Models, model)
		if model.IsDefault {
			result.DefaultModelID = model.ID
		}
	}
	return result, rows.Err()
}

// ResolveLLMModel 读取同一目录快照中的模型及其提供商。
func (s *Store) ResolveLLMModel(ctx context.Context, id string) (protocol.FaceModelView, LLMProvider, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.FaceModelView{}, LLMProvider{}, err
	}
	defer tx.Rollback()
	return resolveLLMModel(ctx, tx, id)
}

func resolveLLMModel(ctx context.Context, tx *sql.Tx, id string) (protocol.FaceModelView, LLMProvider, error) {
	model, err := lookupLLMModel(ctx, tx, id)
	if err != nil {
		return model, LLMProvider{}, err
	}
	provider, err := lookupLLMProvider(ctx, tx, model.Provider)
	return model, provider, err
}

// ResolveSessionLLMModel 原子读取会话设置和有效模型。
func (s *Store) ResolveSessionLLMModel(ctx context.Context, sessionID string) (protocol.FaceConversationSettingsResult, protocol.FaceModelView, LLMProvider, error) {
	var settings protocol.FaceConversationSettingsResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return settings, protocol.FaceModelView{}, LLMProvider{}, err
	}
	defer tx.Rollback()
	settings, err = readSessionModelSettings(ctx, tx, sessionID)
	if err != nil {
		return settings, protocol.FaceModelView{}, LLMProvider{}, err
	}
	model, provider, err := resolveLLMModel(ctx, tx, settings.ModelID)
	return settings, model, provider, err
}

// GetLLMProvider 读取用于服务端连通性检查的提供商配置。
func (s *Store) GetLLMProvider(ctx context.Context, name string) (LLMProvider, error) {
	return scanLLMProvider(s.db.QueryRowContext(ctx, "SELECT "+providerColumns+" FROM llm_providers WHERE name = ?", name))
}

// SeedLLMModels 仅在目录为空时用已有 TOML 配置初始化目录。
func (s *Store) SeedLLMModels(ctx context.Context, providers []LLMProvider, models []protocol.FaceModelView) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var empty bool
	err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM llm_providers)
		AND NOT EXISTS(SELECT 1 FROM llm_models)
		AND NOT EXISTS(SELECT 1 FROM management_audits WHERE source = 'face'
			AND target_type IN ('llm_provider', 'llm_model') AND status = 'succeeded')`).Scan(&empty)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if !empty {
		// 已有目录只接受同一 TOML 端点此前缺失的密钥。Face 明确清除后保持为空。
		for _, p := range providers {
			if p.APIKey == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE llm_providers SET api_key = ?, updated_at = ?
				WHERE name = ? AND adapter = ? AND base_url = ? AND api_key = ''
				AND NOT EXISTS(SELECT 1 FROM management_audits WHERE source = 'face'
					AND operation = 'face.provider.upsert' AND target_id = ? AND code = 'api_key_cleared')`,
				p.APIKey, now.UnixMilli(), p.Name, p.Adapter, p.BaseURL, p.Name); err != nil {
				return fmt.Errorf("initialize missing configured API key: %w", err)
			}
		}
		return tx.Commit()
	}
	for _, provider := range providers {
		provider.UpdatedAt = now
		if err := writeLLMProvider(ctx, tx, provider); err != nil {
			return fmt.Errorf("seed provider: %w", err)
		}
	}
	for _, model := range models {
		model.ContextWindowOptions = normalizeContextWindowOptions(model.ContextWindowOptions)
		if err := writeLLMModel(ctx, tx, model); err != nil {
			return fmt.Errorf("seed model: %w", err)
		}
	}
	if len(models) > 0 {
		if _, err := lookupLLMModel(ctx, tx, ""); err != nil {
			return fmt.Errorf("configured default model is missing: %w", err)
		}
	}
	return tx.Commit()
}

func writeLLMProvider(ctx context.Context, tx *sql.Tx, p LLMProvider) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO llm_providers (`+providerColumns+`) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET adapter=excluded.adapter, base_url=excluded.base_url, api_key=excluded.api_key,
		script_path=excluded.script_path, updated_at=excluded.updated_at`,
		p.Name, p.Adapter, p.BaseURL, p.APIKey, p.ScriptPath, p.UpdatedAt.UnixMilli())
	return err
}

func normalizeContextWindowOptions(options []int) []int {
	sorted := append([]int{}, options...)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

func writeLLMModel(ctx context.Context, tx *sql.Tx, m protocol.FaceModelView) error {
	caps, err := json.Marshal(append([]string{}, m.Capabilities...))
	if err != nil {
		return err
	}
	levels, err := json.Marshal(append([]string{}, m.ReasoningLevels...))
	if err != nil {
		return err
	}
	contextOptions, err := json.Marshal(m.ContextWindowOptions)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO llm_models (`+modelColumns+`, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, provider=excluded.provider,
		capabilities_json=excluded.capabilities_json, context_window=excluded.context_window, max_tokens=excluded.max_tokens,
		temperature=excluded.temperature, supports_reasoning=excluded.supports_reasoning,
		reasoning_levels_json=excluded.reasoning_levels_json, default_reasoning_effort=excluded.default_reasoning_effort,
		context_window_options_json=excluded.context_window_options_json, is_default=excluded.is_default, updated_at=excluded.updated_at`,
		m.ID, m.Name, m.Provider, string(caps), m.ContextWindow, m.MaxTokens, m.Temperature, m.SupportsReasoning,
		string(levels), m.DefaultReasoningEffort, string(contextOptions), m.IsDefault, time.Now().UTC().UnixMilli())
	return err
}

func commitModelChange(tx *sql.Tx, audit ManagementAudit) error {
	if err := insertManagementAudit(tx, audit); err != nil {
		return err
	}
	return tx.Commit()
}

// UpsertLLMProvider 按写入指令保存或清除密钥，并在同一事务写入审计。
func (s *Store) UpsertLLMProvider(ctx context.Context, cmd protocol.FaceProviderUpsert, audit ManagementAudit) (protocol.FaceProviderView, error) {
	var view protocol.FaceProviderView
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return view, err
	}
	defer tx.Rollback()
	old, err := lookupLLMProvider(ctx, tx, cmd.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return view, err
	}
	if old.Name == "" && providerEnvKey(cmd.Name) != "" {
		return view, fmt.Errorf("%w: configure the endpoint for this environment API key in config.toml", ErrModelConflict)
	}
	if old.Name != "" && (old.Adapter != cmd.Adapter || !sameProviderOrigin(old.BaseURL, cmd.BaseURL)) &&
		(providerEnvKey(cmd.Name) != "" || (old.APIKey != "" && cmd.APIKey == "" && !cmd.ClearAPIKey)) {
		return view, fmt.Errorf("%w: endpoint or adapter change requires replacing or clearing the stored API key; environment keys stay bound to the configured endpoint", ErrModelConflict)
	}
	p := LLMProvider{Name: cmd.Name, Adapter: cmd.Adapter, BaseURL: cmd.BaseURL, APIKey: old.APIKey, UpdatedAt: audit.CreatedAt}
	if cmd.ClearAPIKey {
		p.APIKey = ""
		audit.Code = "api_key_cleared"
	} else if cmd.APIKey != "" {
		p.APIKey = cmd.APIKey
	}
	if err := writeLLMProvider(ctx, tx, p); err != nil {
		return view, err
	}
	view = protocol.FaceProviderView{Name: p.Name, Adapter: p.Adapter, BaseURL: p.BaseURL,
		APIKeySet: p.RuntimeAPIKey() != "", UpdatedAt: time.UnixMilli(p.UpdatedAt.UnixMilli()).UTC()}
	return view, commitModelChange(tx, audit)
}

func publicProviderURL(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = nil, "", "", "", false
	return u.String()
}

func sameProviderOrigin(a, b string) bool {
	first, errA := url.Parse(a)
	second, errB := url.Parse(b)
	if errA != nil || errB != nil || first.Scheme != second.Scheme || !strings.EqualFold(first.Hostname(), second.Hostname()) {
		return false
	}
	port := func(endpoint *url.URL) string {
		if endpoint.Port() != "" {
			return endpoint.Port()
		}
		if endpoint.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return port(first) == port(second)
}

// DeleteLLMProvider 删除未被模型引用的提供商。
func (s *Store) DeleteLLMProvider(ctx context.Context, name string, audit ManagementAudit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lookupLLMProvider(ctx, tx, name); err != nil {
		return err
	}
	var referenced bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM llm_models WHERE provider = ?)`, name).Scan(&referenced); err != nil {
		return err
	}
	if referenced || providerEnvKey(name) != "" {
		return fmt.Errorf("%w: provider is referenced by a model or has an environment API key", ErrModelConflict)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM llm_providers WHERE name = ?`, name); err != nil {
		return err
	}
	return commitModelChange(tx, audit)
}

// UpsertLLMModel 保存模型。首个模型自动成为默认。
func (s *Store) UpsertLLMModel(ctx context.Context, cmd protocol.FaceModelUpsert, audit ManagementAudit) (protocol.FaceModelView, error) {
	var m protocol.FaceModelView
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	if _, err := lookupLLMProvider(ctx, tx, cmd.Provider); err != nil {
		return m, err
	}
	var defaultID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM llm_models WHERE is_default = 1`).Scan(&defaultID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return m, err
	}
	m = protocol.FaceModelView{ID: cmd.ID, Name: cmd.Name, Provider: cmd.Provider,
		Capabilities: append([]string{}, cmd.Capabilities...), ReasoningLevels: append([]string{}, cmd.ReasoningLevels...),
		ContextWindow: cmd.ContextWindow, MaxTokens: cmd.MaxTokens, Temperature: cmd.Temperature,
		DefaultReasoningEffort: cmd.DefaultReasoningEffort, ContextWindowOptions: normalizeContextWindowOptions(cmd.ContextWindowOptions),
		SupportsReasoning: cmd.SupportsReasoning, IsDefault: cmd.SetDefault || defaultID == "" || defaultID == cmd.ID}
	if m.IsDefault && defaultID != m.ID {
		if _, err := tx.ExecContext(ctx, `UPDATE llm_models SET is_default = 0 WHERE is_default = 1`); err != nil {
			return m, err
		}
	}
	if err := writeLLMModel(ctx, tx, m); err != nil {
		return m, err
	}
	return m, commitModelChange(tx, audit)
}

// SetDefaultLLMModel 原子切换默认模型。
func (s *Store) SetDefaultLLMModel(ctx context.Context, id string, audit ManagementAudit) (protocol.FaceModelView, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.FaceModelView{}, err
	}
	defer tx.Rollback()
	model, err := lookupLLMModel(ctx, tx, id)
	if err != nil {
		return model, err
	}
	if !model.IsDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE llm_models SET is_default = 0 WHERE is_default = 1`); err != nil {
			return model, err
		}
		model.IsDefault = true
		if _, err := tx.ExecContext(ctx, `UPDATE llm_models SET is_default = 1, updated_at = ? WHERE id = ?`, audit.CreatedAt.UnixMilli(), id); err != nil {
			return model, err
		}
	}
	return model, commitModelChange(tx, audit)
}

// DeleteLLMModel 删除未被会话引用且非默认的模型。
func (s *Store) DeleteLLMModel(ctx context.Context, id string, audit ManagementAudit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	model, err := lookupLLMModel(ctx, tx, id)
	if err != nil {
		return err
	}
	if model.IsDefault {
		return fmt.Errorf("%w: select another default model before deleting this model", ErrModelConflict)
	}
	var referenced bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE model_id = ?)`, id).Scan(&referenced); err != nil {
		return err
	}
	if referenced {
		return fmt.Errorf("%w: model is selected by a conversation", ErrModelConflict)
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_settings WHERE key = 'review_model_id' AND value = ?)`, id).Scan(&referenced); err != nil {
		return err
	}
	if referenced {
		return fmt.Errorf("%w: model is configured as workspace review model", ErrModelConflict)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM llm_models WHERE id = ?`, id); err != nil {
		return err
	}
	return commitModelChange(tx, audit)
}

func readSessionModelSettings(ctx context.Context, tx *sql.Tx, id string) (protocol.FaceConversationSettingsResult, error) {
	var settings protocol.FaceConversationSettingsResult
	err := tx.QueryRowContext(ctx, `SELECT model_id, reasoning_effort, context_window, mode, project_id, active_workspace_dir FROM sessions WHERE id = ?`, id).
		Scan(&settings.ModelID, &settings.ReasoningEffort, &settings.ContextWindow, &settings.Mode, &settings.ProjectID, &settings.ActiveWorkspaceDir)
	return settings, err
}

// SetSessionModelSettings 合并会话覆盖值并在同一事务校验有效模型与写入审计。
func (s *Store) SetSessionModelSettings(ctx context.Context, cmd protocol.FaceConversationSettingsSet, audit ManagementAudit) (protocol.FaceConversationSettingsResult, error) {
	var settings protocol.FaceConversationSettingsResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return settings, err
	}
	defer tx.Rollback()
	settings, err = readSessionModelSettings(ctx, tx, cmd.ConversationID)
	if err != nil {
		return settings, err
	}
	if cmd.ModelID != nil {
		settings.ModelID = *cmd.ModelID
	}
	if cmd.ReasoningEffort != nil {
		settings.ReasoningEffort = *cmd.ReasoningEffort
	}
	if cmd.ContextWindow != nil {
		settings.ContextWindow = *cmd.ContextWindow
	}
	if cmd.ModelID != nil || cmd.ReasoningEffort != nil || cmd.ContextWindow != nil {
		m, err := lookupLLMModel(ctx, tx, settings.ModelID)
		if errors.Is(err, sql.ErrNoRows) {
			return settings, fmt.Errorf("%w: model or default model does not exist", ErrModelSettings)
		}
		if err != nil {
			return settings, err
		}
		if !protocol.ValidFaceReasoningEffort(settings.ReasoningEffort) ||
			(settings.ReasoningEffort != "" && settings.ReasoningEffort != "none" && !m.SupportsReasoning) {
			return settings, fmt.Errorf("%w: model does not support the requested reasoning effort", ErrModelSettings)
		}
		if settings.ContextWindow < 0 || (m.ContextWindow > 0 && settings.ContextWindow > m.ContextWindow) {
			return settings, fmt.Errorf("%w: context_window exceeds the model context window", ErrModelSettings)
		}
	}
	var modeChanged int
	if cmd.Mode != nil {
		if !protocol.ValidFaceSecurityMode(*cmd.Mode) {
			return settings, fmt.Errorf("%w: invalid conversation mode", ErrModelSettings)
		}
		settings.Mode = *cmd.Mode
		modeChanged = 1
	}
	if cmd.ProjectID != nil {
		if *cmd.ProjectID != "" {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE id = ?)`, *cmd.ProjectID).Scan(&exists); err != nil {
				return settings, fmt.Errorf("check conversation project: %w", err)
			}
			if !exists {
				return settings, fmt.Errorf("%w: project not found", ErrModelSettings)
			}
		}
		settings.ProjectID = *cmd.ProjectID
	}
	if cmd.ActiveWorkspaceDir != nil {
		settings.ActiveWorkspaceDir = strings.TrimSpace(*cmd.ActiveWorkspaceDir)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET model_id = ?, reasoning_effort = ?, context_window = ?,
		mode = ?, project_id = ?, active_workspace_dir = ?, updated_at = datetime('now') WHERE id = ?`,
		settings.ModelID, settings.ReasoningEffort, settings.ContextWindow, settings.Mode, settings.ProjectID, settings.ActiveWorkspaceDir, cmd.ConversationID); err != nil {
		return settings, fmt.Errorf("write conversation settings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE session_runtime SET snapshot_version = snapshot_version + 1,
		history_view_generation = history_view_generation + ?, updated_at = ? WHERE session_id = ?`,
		modeChanged, audit.CreatedAt.UnixMilli(), cmd.ConversationID); err != nil {
		return settings, fmt.Errorf("advance conversation settings snapshot: %w", err)
	}
	return settings, commitModelChange(tx, audit)
}
