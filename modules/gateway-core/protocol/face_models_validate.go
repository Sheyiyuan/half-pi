package protocol

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
)

const maxDiscoveredModelInteger = 1<<53 - 1

// ValidFaceReasoningEffort 校验会话允许的推理强度。
func ValidFaceReasoningEffort(effort string) bool {
	switch effort {
	case "", "none", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func validModelLabel(value string) bool {
	return len(value) > 0 && len(value) <= 256 && strings.TrimSpace(value) == value && !containsControlRune(value)
}

func validateFaceModelCommand(typ string, data json.RawMessage) error {
	var requestID string
	switch typ {
	case TypeFaceModelList:
		var v FaceModelList
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
	case TypeFaceProviderUpsert:
		var v FaceProviderUpsert
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if !validFaceProviderAdapter(v.Adapter) {
			return fmt.Errorf("invalid provider adapter")
		}
		if !validFaceProviderBaseURL(v.BaseURL) {
			return fmt.Errorf("base_url must be an HTTP(S) API base URL without credentials, query or fragment")
		}
		if !validModelLabel(v.Name) || len(v.APIKey) > 8192 || containsControlRune(v.APIKey) ||
			(v.APIKey != "" && (strings.TrimSpace(v.APIKey) != v.APIKey || v.ClearAPIKey)) {
			return fmt.Errorf("invalid provider name or API key operation")
		}
	case TypeFaceProviderDelete:
		var v FaceProviderDelete
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if !validModelLabel(v.Name) {
			return fmt.Errorf("invalid provider name")
		}
	case TypeFaceProviderTest:
		var v FaceProviderTest
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if !validModelLabel(v.Name) || (v.ModelID != "" && !validModelLabel(v.ModelID)) {
			return fmt.Errorf("invalid provider name or model_id")
		}
	case TypeFaceProviderModels:
		var v FaceProviderModels
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if !validModelLabel(v.Name) {
			return fmt.Errorf("invalid provider name")
		}
	case TypeFaceModelUpsert:
		var v FaceModelUpsert
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if err := validateModelOptionTypes(data); err != nil {
			return err
		}
		if err := validateModelFields(v.ID, v.Name, v.Provider, v.Capabilities, v.ReasoningLevels, v.DefaultReasoningEffort, v.ContextWindowOptions,
			v.ContextWindow, v.MaxTokens, v.Temperature, v.SupportsReasoning); err != nil {
			return err
		}
	case TypeFaceModelDelete:
		var v FaceModelDelete
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if !validModelLabel(v.ID) {
			return fmt.Errorf("invalid model id")
		}
	case TypeFaceModelDefaultSet:
		var v FaceModelDefaultSet
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if !validModelLabel(v.ModelID) {
			return fmt.Errorf("invalid model_id")
		}
	case TypeFaceConversationSettingsSet:
		var v FaceConversationSettingsSet
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		requestID = v.RequestID
		if v.ConversationID == "" {
			return fmt.Errorf("conversation_id is required")
		}
		if v.ModelID == nil && v.ReasoningEffort == nil && v.ContextWindow == nil && v.Mode == nil && v.ProjectID == nil && v.ActiveWorkspaceDir == nil {
			return fmt.Errorf("at least one setting is required")
		}
		if (v.ModelID != nil && *v.ModelID != "" && !validModelLabel(*v.ModelID)) ||
			(v.ReasoningEffort != nil && !ValidFaceReasoningEffort(*v.ReasoningEffort)) ||
			(v.ContextWindow != nil && *v.ContextWindow < 0) ||
			(v.Mode != nil && !ValidFaceSecurityMode(*v.Mode)) || (v.ProjectID != nil && !validOptionalLabel(*v.ProjectID)) ||
			(v.ActiveWorkspaceDir != nil && !validOptionalWorkspaceDir(*v.ActiveWorkspaceDir)) {
			return fmt.Errorf("invalid conversation model settings")
		}
	}
	return requireFields(requestID, "request_id")
}

func validateModelOptionTypes(data json.RawMessage) error {
	var fields struct {
		DefaultReasoningEffort json.RawMessage `json:"default_reasoning_effort"`
		ContextWindowOptions   json.RawMessage `json:"context_window_options"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if string(fields.DefaultReasoningEffort) == "null" || string(fields.ContextWindowOptions) == "null" {
		return fmt.Errorf("model options must be omitted or non-null")
	}
	return nil
}

func validateModelFields(id, name, provider string, capabilities, levels []string, defaultEffort string, contextOptions []int, contextWindow, maxTokens int, temperature float64, supports bool) error {
	if !validModelLabel(id) || !validModelLabel(name) || !validModelLabel(provider) ||
		contextWindow < 0 || maxTokens < 0 || temperature < 0 || temperature > math.MaxFloat32 || len(capabilities) > 64 {
		return fmt.Errorf("invalid model fields")
	}
	for _, capability := range capabilities {
		if !validModelLabel(capability) {
			return fmt.Errorf("invalid model capability")
		}
	}
	seen := make(map[string]bool, len(levels))
	for _, level := range levels {
		if !supports || level == "" || !ValidFaceReasoningEffort(level) || seen[level] {
			return fmt.Errorf("invalid model reasoning levels")
		}
		seen[level] = true
	}
	if !ValidFaceReasoningEffort(defaultEffort) || (defaultEffort != "" && (!supports || len(levels) > 0 && !seen[defaultEffort])) {
		return fmt.Errorf("invalid model default_reasoning_effort")
	}
	if len(contextOptions) > 16 {
		return fmt.Errorf("too many context_window_options")
	}
	sizes := make(map[int]bool, len(contextOptions))
	for _, size := range contextOptions {
		if size <= 0 || (contextWindow > 0 && size > contextWindow) || sizes[size] {
			return fmt.Errorf("invalid model context_window_options")
		}
		sizes[size] = true
	}
	return nil
}

func validateProviderView(v FaceProviderView) error {
	if !validModelLabel(v.Name) || v.UpdatedAt.IsZero() {
		return fmt.Errorf("invalid provider view")
	}
	switch v.Adapter {
	case "openai", "deepseek", "anthropic", "gemini", "scripted":
		return nil
	default:
		return fmt.Errorf("invalid provider adapter")
	}
}

func validateFaceModelResult(operation FaceOperation, data json.RawMessage) error {
	switch operation {
	case FaceOperationModelList:
		var v struct {
			FaceModelListResult
			Models []json.RawMessage `json:"models"`
		}
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "providers", "models", "default_model_id", "can_manage"); err != nil {
			return err
		}
		if v.Providers == nil || v.Models == nil {
			return fmt.Errorf("model catalog collections are required")
		}
		if v.Presets != nil {
			if err := ValidateFaceOfficialCatalog(*v.Presets); err != nil {
				return err
			}
		}
		for _, provider := range v.Providers {
			if err := validateProviderView(provider); err != nil {
				return err
			}
		}
		defaultID := ""
		for _, modelJSON := range v.Models {
			var model FaceModelView
			if err := decodeFacePayload(modelJSON, &model); err != nil {
				return err
			}
			if err := validateModelView(modelJSON, model); err != nil {
				return err
			}
			if model.IsDefault {
				if defaultID != "" {
					return fmt.Errorf("model catalog contains multiple defaults")
				}
				defaultID = model.ID
			}
		}
		if defaultID != v.DefaultModelID || (len(v.Models) > 0 && defaultID == "") {
			return fmt.Errorf("model catalog has an invalid default")
		}
	case FaceOperationProviderUpsert:
		var v FaceProviderView
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "name", "adapter", "base_url", "api_key_set", "updated_at"); err != nil {
			return err
		}
		return validateProviderView(v)
	case FaceOperationModelUpsert, FaceOperationModelDefaultSet:
		var v FaceModelView
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "id", "name", "provider", "capabilities", "context_window", "max_tokens",
			"temperature", "supports_reasoning", "reasoning_levels", "is_default"); err != nil {
			return err
		}
		return validateModelView(data, v)
	case FaceOperationProviderTest:
		var v FaceProviderTestResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "ok", "latency_ms", "message"); err != nil {
			return err
		}
		if v.LatencyMS < 0 || v.Message == "" || len(v.Message) > 1024 {
			return fmt.Errorf("invalid provider test result")
		}
	case FaceOperationProviderModels:
		return validateFaceProviderModelsResult(data)
	case FaceOperationConversationSettingsSet:
		var v FaceConversationSettingsResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "model_id", "reasoning_effort", "context_window"); err != nil {
			return err
		}
		if (v.ModelID != "" && !validModelLabel(v.ModelID)) || !ValidFaceReasoningEffort(v.ReasoningEffort) || v.ContextWindow < 0 ||
			(v.Mode != "" && !ValidFaceSecurityMode(v.Mode)) || !validOptionalLabel(v.ProjectID) ||
			!validOptionalWorkspaceDir(v.ActiveWorkspaceDir) {
			return fmt.Errorf("invalid conversation model settings")
		}
	case FaceOperationProviderDelete, FaceOperationModelDelete:
		if err := decodeFacePayload(data, &struct{}{}); err != nil {
			return err
		}
		if strings.TrimSpace(string(data)) == "null" {
			return fmt.Errorf("delete result must be an object")
		}
	}
	return nil
}

func validateFaceProviderModelsResult(data json.RawMessage) error {
	var v struct {
		Provider string            `json:"provider"`
		Models   []json.RawMessage `json:"models"`
	}
	if err := decodeFacePayload(data, &v); err != nil {
		return err
	}
	if err := requireJSONFields(data, "provider", "models"); err != nil {
		return err
	}
	if !validModelLabel(v.Provider) || v.Models == nil || len(v.Models) > MaxFaceProviderDiscoveredModels {
		return fmt.Errorf("invalid provider model list")
	}
	seen := make(map[string]bool, len(v.Models))
	for _, raw := range v.Models {
		var m FaceDiscoveredModel
		if err := decodeFacePayload(raw, &m); err != nil {
			return err
		}
		if err := validateModelOptionTypes(raw); err != nil {
			return err
		}
		if err := validateDiscoveredModelJSON(raw); err != nil {
			return err
		}
		if !validModelLabel(m.DisplayName) || m.Provider != v.Provider || m.LongContextThreshold < 0 || seen[m.ID] {
			return fmt.Errorf("invalid discovered model metadata")
		}
		if int64(m.ContextWindow) > maxDiscoveredModelInteger || int64(m.MaxTokens) > maxDiscoveredModelInteger ||
			int64(m.LongContextThreshold) > maxDiscoveredModelInteger {
			return fmt.Errorf("discovered model limits exceed the supported integer range")
		}
		for _, size := range m.ContextWindowOptions {
			if int64(size) > maxDiscoveredModelInteger {
				return fmt.Errorf("discovered model context_window_options exceed the supported integer range")
			}
		}
		if err := validateModelFields(m.ID, m.Name, m.Provider, nil, m.ReasoningLevels, m.DefaultReasoningEffort,
			m.ContextWindowOptions, m.ContextWindow, m.MaxTokens, 0, m.SupportsReasoning); err != nil {
			return err
		}
		seen[m.ID] = true
	}
	return nil
}

func validateDiscoveredModelJSON(data json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, name := range []string{"id", "name", "display_name", "provider", "context_window", "max_tokens", "supports_reasoning"} {
		if _, ok := fields[name]; !ok {
			return fmt.Errorf("%s is required", name)
		}
	}
	for _, value := range fields {
		if string(value) == "null" {
			return fmt.Errorf("discovered model fields must not be null")
		}
	}
	return nil
}

func validateModelView(data json.RawMessage, v FaceModelView) error {
	if err := validateModelOptionTypes(data); err != nil {
		return err
	}
	if v.Capabilities == nil || v.ReasoningLevels == nil {
		return fmt.Errorf("model capabilities and reasoning_levels are required")
	}
	return validateModelFields(v.ID, v.Name, v.Provider, v.Capabilities, v.ReasoningLevels, v.DefaultReasoningEffort, v.ContextWindowOptions,
		v.ContextWindow, v.MaxTokens, v.Temperature, v.SupportsReasoning)
}

func validFaceProviderAdapter(adapter string) bool {
	switch adapter {
	case "openai", "deepseek", "anthropic", "gemini":
		return true
	default:
		return false
	}
}

func validOptionalWorkspaceDir(value string) bool {
	if value == "" {
		return true
	}
	return strings.TrimSpace(value) != "" && len(value) <= 1024 && !containsControlRune(value)
}

func validFaceProviderBaseURL(value string) bool {
	endpoint, err := url.Parse(value)
	return err == nil && len(value) <= 2048 && endpoint.IsAbs() && endpoint.Hostname() != "" &&
		(endpoint.Scheme == "https" || endpoint.Scheme == "http") && endpoint.User == nil &&
		!endpoint.ForceQuery && endpoint.RawQuery == "" && !strings.Contains(value, "#")
}

// ValidateFaceOfficialCatalog 校验公开的官方目录元数据。
func ValidateFaceOfficialCatalog(v FaceOfficialCatalog) error {
	if strings.TrimSpace(v.UpdatedAt) == "" || v.Providers == nil || v.Models == nil {
		return fmt.Errorf("official catalog metadata and collections are required")
	}
	providers := make(map[string]bool, len(v.Providers))
	for _, p := range v.Providers {
		if !validModelLabel(p.Name) || !validModelLabel(p.DisplayName) || !validFaceProviderAdapter(p.Adapter) ||
			!validFaceProviderBaseURL(p.BaseURL) || !validModelLabel(p.EnvKey) || providers[p.Name] {
			return fmt.Errorf("invalid official provider preset")
		}
		providers[p.Name] = true
	}
	models := make(map[string]bool, len(v.Models))
	for _, m := range v.Models {
		if !validModelLabel(m.DisplayName) || m.LongContextThreshold < 0 || !providers[m.Provider] || models[m.ID] {
			return fmt.Errorf("invalid official model preset")
		}
		if err := validateModelFields(m.ID, m.Name, m.Provider, nil, m.ReasoningLevels, m.DefaultReasoningEffort,
			m.ContextWindowOptions, m.ContextWindow, m.MaxTokens, 0, m.SupportsReasoning); err != nil {
			return fmt.Errorf("official model preset: %w", err)
		}
		models[m.ID] = true
	}
	return nil
}
