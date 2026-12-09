package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

const maxDiscoverResponseBytes = 2 << 20

// DiscoveredModel 表示从提供商只读模型接口发现的单个模型信息。
type DiscoveredModel struct {
	ID                string
	DisplayName       string
	ContextWindow     int
	MaxTokens         int
	SupportsReasoning bool
}

// ListModels 请求提供商的只读模型列表，并过滤无法安全展示的元数据。
func ListModels(ctx context.Context, adapter, baseURL, key string) ([]DiscoveredModel, error) {
	endpoint := strings.TrimRight(baseURL, "/")
	if adapter == "anthropic" && !strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/v1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/models", nil)
	if err != nil {
		return nil, errors.New("provider endpoint is invalid")
	}
	switch adapter {
	case "anthropic":
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := providerHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("provider model discovery interrupted: %w", ctx.Err())
		}
		return nil, errors.New("provider connection failed")
	}
	defer resp.Body.Close()
	body, err := readHTTPResponse(resp, maxDiscoverResponseBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("provider model discovery interrupted: %w", ctx.Err())
		}
		var providerErr *ProviderError
		if errors.As(err, &providerErr) || errors.Is(err, ErrResponseByteLimit) {
			return nil, err
		}
		return nil, errors.New("provider model list could not be read")
	}

	var models []DiscoveredModel
	if adapter == "gemini" {
		models = decodeGeminiModels(body)
	} else {
		models = decodeCompatibleModels(body, adapter == "anthropic")
	}
	if models == nil {
		return nil, errors.New("provider returned an invalid model list")
	}
	secret := strings.TrimSpace(key)
	seen := make(map[string]bool, len(models))
	clean := models[:0]
	for _, model := range models {
		model.ID = strings.TrimSpace(model.ID)
		if !validDiscoveredLabel(model.ID, secret) || seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		model.DisplayName = strings.TrimSpace(model.DisplayName)
		if !validDiscoveredLabel(model.DisplayName, secret) {
			model.DisplayName = model.ID
		}
		clean = append(clean, model)
	}
	return clean, nil
}

func validDiscoveredLabel(value, key string) bool {
	return value != "" && len(value) <= 256 && strings.IndexFunc(value, unicode.IsControl) < 0 &&
		(key == "" || !strings.Contains(value, key))
}

func decodeCompatibleModels(body []byte, anthropic bool) []DiscoveredModel {
	var response struct {
		Data []struct {
			ID          string          `json:"id"`
			DisplayName json.RawMessage `json:"display_name"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || response.Data == nil {
		return nil
	}
	models := make([]DiscoveredModel, 0, len(response.Data))
	for _, item := range response.Data {
		model := DiscoveredModel{ID: item.ID}
		if anthropic && item.DisplayName != nil && json.Unmarshal(item.DisplayName, &model.DisplayName) != nil {
			return nil
		}
		models = append(models, model)
	}
	return models
}

func decodeGeminiModels(body []byte) []DiscoveredModel {
	var response struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			OutputTokenLimit           int      `json:"outputTokenLimit"`
			Thinking                   bool     `json:"thinking"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if json.Unmarshal(body, &response) != nil || response.Models == nil {
		return nil
	}
	models := make([]DiscoveredModel, 0, len(response.Models))
	for _, item := range response.Models {
		if slices.Contains(item.SupportedGenerationMethods, "generateContent") {
			models = append(models, DiscoveredModel{
				ID: strings.TrimPrefix(strings.TrimSpace(item.Name), "models/"), DisplayName: item.DisplayName,
				ContextWindow: max(0, item.InputTokenLimit), MaxTokens: max(0, item.OutputTokenLimit),
				SupportsReasoning: item.Thinking,
			})
		}
	}
	return models
}
