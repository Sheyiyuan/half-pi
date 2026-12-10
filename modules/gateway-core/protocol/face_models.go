package protocol

import "time"

const (
	TypeFaceModelList               = "face.model.list"
	TypeFaceProviderUpsert          = "face.provider.upsert"
	TypeFaceProviderDelete          = "face.provider.delete"
	TypeFaceProviderTest            = "face.provider.test"
	TypeFaceModelUpsert             = "face.model.upsert"
	TypeFaceModelDelete             = "face.model.delete"
	TypeFaceModelDefaultSet         = "face.model.default.set"
	TypeFaceConversationSettingsSet = "face.conversation.settings.set"

	FaceOperationModelList               FaceOperation = "model.list"
	FaceOperationProviderUpsert          FaceOperation = "provider.upsert"
	FaceOperationProviderDelete          FaceOperation = "provider.delete"
	FaceOperationProviderTest            FaceOperation = "provider.test"
	FaceOperationModelUpsert             FaceOperation = "model.upsert"
	FaceOperationModelDelete             FaceOperation = "model.delete"
	FaceOperationModelDefaultSet         FaceOperation = "model.default.set"
	FaceOperationConversationSettingsSet FaceOperation = "conversation.settings.set"
)

const (
	// TypeFaceProviderModels 标识实时发现提供商模型的命令。
	TypeFaceProviderModels = "face.provider.models"

	// FaceOperationProviderModels 标识实时发现提供商模型的操作。
	FaceOperationProviderModels FaceOperation = "provider.models"

	// MaxFaceProviderDiscoveredModels 是一次实时发现可返回的模型数量上限。
	MaxFaceProviderDiscoveredModels = 200
)

// FaceModelList 请求当前提供商和模型目录。
type FaceModelList struct {
	RequestID string `json:"request_id"`
}

// FaceProviderView 公开提供商配置及密钥是否可用。
type FaceProviderView struct {
	Name      string    `json:"name"`
	Adapter   string    `json:"adapter"`
	BaseURL   string    `json:"base_url"`
	APIKeySet bool      `json:"api_key_set"`
	UpdatedAt time.Time `json:"updated_at"`
}

// FaceModelView 是模型配置和默认状态的公开视图。
type FaceModelView struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	Provider               string   `json:"provider"`
	Capabilities           []string `json:"capabilities"`
	ContextWindow          int      `json:"context_window"`
	MaxTokens              int      `json:"max_tokens"`
	Temperature            float64  `json:"temperature"`
	SupportsReasoning      bool     `json:"supports_reasoning"`
	ReasoningLevels        []string `json:"reasoning_levels"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort,omitempty"`
	ContextWindowOptions   []int    `json:"context_window_options,omitempty"`
	IsDefault              bool     `json:"is_default"`
}

// FaceModelListResult 返回模型目录及当前主体是否可管理目录。
type FaceModelListResult struct {
	Presets        *FaceOfficialCatalog `json:"presets,omitempty"`
	Providers      []FaceProviderView   `json:"providers"`
	Models         []FaceModelView      `json:"models"`
	DefaultModelID string               `json:"default_model_id"`
	CanManage      bool                 `json:"can_manage"`
}

// FaceProviderUpsert 创建或更新提供商，密钥只允许写入。
type FaceProviderUpsert struct {
	RequestID   string `json:"request_id"`
	Name        string `json:"name"`
	Adapter     string `json:"adapter"`
	BaseURL     string `json:"base_url"`
	APIKey      string `json:"api_key,omitempty"`
	ClearAPIKey bool   `json:"clear_api_key,omitempty"`
}

// FaceProviderDelete 删除没有模型引用的提供商。
type FaceProviderDelete struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
}

// FaceProviderTest 请求检查提供商或指定模型的连通性。
type FaceProviderTest struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
	ModelID   string `json:"model_id,omitempty"`
}

// FaceProviderTestResult 提供不含凭据或上游正文的连通性结果。
type FaceProviderTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Message   string `json:"message"`
}

// FaceProviderModels 请求从指定提供商实时拉取可用模型列表。
type FaceProviderModels struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
}

// FaceDiscoveredModel 是从提供商实时发现并与官方目录合并后的模型元数据。
type FaceDiscoveredModel struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	DisplayName            string   `json:"display_name"`
	Provider               string   `json:"provider"`
	ContextWindow          int      `json:"context_window"`
	MaxTokens              int      `json:"max_tokens"`
	ContextWindowOptions   []int    `json:"context_window_options,omitempty"`
	LongContextThreshold   int      `json:"long_context_threshold,omitempty"`
	SupportsReasoning      bool     `json:"supports_reasoning"`
	ReasoningLevels        []string `json:"reasoning_levels,omitempty"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort,omitempty"`
	DocURL                 string   `json:"doc_url,omitempty"`
	AlreadyConfigured      bool     `json:"already_configured,omitempty"`
}

// FaceProviderModelsResult 返回提供商实时发现的模型列表。
type FaceProviderModelsResult struct {
	Provider string                `json:"provider"`
	Models   []FaceDiscoveredModel `json:"models"`
}

// FaceModelUpsert 创建或替换模型设置，可同时设为默认。
type FaceModelUpsert struct {
	RequestID              string   `json:"request_id"`
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	Provider               string   `json:"provider"`
	Capabilities           []string `json:"capabilities,omitempty"`
	ContextWindow          int      `json:"context_window,omitempty"`
	MaxTokens              int      `json:"max_tokens,omitempty"`
	Temperature            float64  `json:"temperature,omitempty"`
	SupportsReasoning      bool     `json:"supports_reasoning,omitempty"`
	ReasoningLevels        []string `json:"reasoning_levels,omitempty"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort,omitempty"`
	ContextWindowOptions   []int    `json:"context_window_options,omitempty"`
	SetDefault             bool     `json:"set_default,omitempty"`
}

// FaceModelDelete 删除未被使用的非默认模型。
type FaceModelDelete struct {
	RequestID string `json:"request_id"`
	ID        string `json:"id"`
}

// FaceModelDefaultSet 切换默认模型。
type FaceModelDefaultSet struct {
	RequestID string `json:"request_id"`
	ModelID   string `json:"model_id"`
}

// FaceConversationSettingsSet 修改指定设置。空字符串和零清除对应覆盖值。
type FaceConversationSettingsSet struct {
	Mode               *string `json:"mode,omitempty"`
	ProjectID          *string `json:"project_id,omitempty"`
	ActiveWorkspaceDir *string `json:"active_workspace_dir,omitempty"`
	RequestID          string  `json:"request_id"`
	ConversationID     string  `json:"conversation_id"`
	ModelID            *string `json:"model_id,omitempty"`
	ReasoningEffort    *string `json:"reasoning_effort,omitempty"`
	ContextWindow      *int    `json:"context_window,omitempty"`
}

// FaceConversationSettingsResult 返回会话持久化的覆盖值。
type FaceConversationSettingsResult struct {
	Mode               string `json:"mode,omitempty"`
	ProjectID          string `json:"project_id,omitempty"`
	ActiveWorkspaceDir string `json:"active_workspace_dir,omitempty"`
	ModelID            string `json:"model_id"`
	ReasoningEffort    string `json:"reasoning_effort"`
	ContextWindow      int    `json:"context_window"`
}

// FaceOfficialProviderPreset 是官方提供商预设元数据。
type FaceOfficialProviderPreset struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Adapter     string `json:"adapter"`
	BaseURL     string `json:"base_url"`
	EnvKey      string `json:"env_key"`
	DocURL      string `json:"doc_url,omitempty"`
}

// FaceOfficialModelPreset 是官方模型预设元数据。
type FaceOfficialModelPreset struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	DisplayName            string   `json:"display_name"`
	Provider               string   `json:"provider"`
	ContextWindow          int      `json:"context_window"`
	MaxTokens              int      `json:"max_tokens"`
	ContextWindowOptions   []int    `json:"context_window_options,omitempty"`
	LongContextThreshold   int      `json:"long_context_threshold,omitempty"`
	SupportsReasoning      bool     `json:"supports_reasoning"`
	ReasoningLevels        []string `json:"reasoning_levels,omitempty"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort,omitempty"`
	DocURL                 string   `json:"doc_url,omitempty"`
}

// FaceOfficialCatalog 是 Mind 提供的官方提供商与模型目录。
type FaceOfficialCatalog struct {
	UpdatedAt string                       `json:"updated_at"`
	Providers []FaceOfficialProviderPreset `json:"providers"`
	Models    []FaceOfficialModelPreset    `json:"models"`
}
