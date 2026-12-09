package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Probe 检查只读模型端点。只返回本地消息，避免上游响应回显密钥。
func Probe(ctx context.Context, adapter, baseURL, key, model string) (bool, string) {
	endpoint := strings.TrimRight(baseURL, "/")
	if adapter == "anthropic" {
		endpoint += "/v1"
	}
	endpoint += "/models"
	// DeepSeek 的兼容 API 提供模型列表。
	if model != "" && adapter != "deepseek" {
		endpoint += "/" + url.PathEscape(model)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, "Provider endpoint is invalid"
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
			return false, "Provider connectivity check timed out or was cancelled"
		}
		return false, "Provider connection failed"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Sprintf("Provider returned HTTP %d", resp.StatusCode)
	}
	if adapter == "deepseek" && model != "" {
		body, err := readHTTPResponse(resp, 1<<20)
		var models struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err != nil || json.Unmarshal(body, &models) != nil || models.Data == nil {
			return false, "Provider returned an invalid model list"
		}
		for _, item := range models.Data {
			if item.ID == model {
				return true, "Provider connection succeeded"
			}
		}
		return false, "Provider did not list the configured model"
	}
	return true, "Provider connection succeeded"
}
