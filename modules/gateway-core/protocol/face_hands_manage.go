package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// FaceHandCredentialList 请求列出已注册的 Hand 凭据摘要。
type FaceHandCredentialList struct {
	RequestID string `json:"request_id"`
}

// FaceHandCredentialSummary 是不含秘密的 Hand 凭据摘要及在线状态。
type FaceHandCredentialSummary struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	CreatedAt string `json:"created_at"`
	Connected bool   `json:"connected"`
}

// FaceHandCredentialListResult 返回已注册的 Hand 凭据列表与 Hand gRPC 地址。
type FaceHandCredentialListResult struct {
	Credentials []FaceHandCredentialSummary `json:"credentials"`
	HandURL     string                      `json:"hand_url,omitempty"`
}

// FaceHandAdd 请求创建绑定到 label 的新 Hand 凭据。
type FaceHandAdd struct {
	RequestID string `json:"request_id"`
	Label     string `json:"label"`
}

// FaceHandAddResult 返回新创建 Hand 凭据的一次性秘密与连接地址。
type FaceHandAddResult struct {
	ID             int64  `json:"id"`
	Label          string `json:"label"`
	Token          string `json:"token"`
	ApplicationKey string `json:"application_key"`
	CreatedAt      string `json:"created_at"`
	HandURL        string `json:"hand_url,omitempty"`
}

// FaceHandRemove 请求按 ID 或 Label 撤销 Hand 凭据。
type FaceHandRemove struct {
	RequestID string `json:"request_id"`
	ID        int64  `json:"id,omitempty"`
	Label     string `json:"label,omitempty"`
}

// FaceHandRemoveResult 返回被撤销 Hand 凭据的标识与断连结果。
type FaceHandRemoveResult struct {
	ID           int64  `json:"id"`
	Label        string `json:"label"`
	Disconnected bool   `json:"disconnected"`
}

func validateFaceHandManageResult(operation FaceOperation, data json.RawMessage) error {
	switch operation {
	case FaceOperationHandCredentialList:
		var v FaceHandCredentialListResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "credentials"); err != nil {
			return err
		}
		if v.Credentials == nil {
			return fmt.Errorf("credentials is required")
		}
		for _, cred := range v.Credentials {
			if cred.ID <= 0 || strings.TrimSpace(cred.Label) == "" {
				return fmt.Errorf("invalid hand credential summary")
			}
			if _, err := time.Parse(time.RFC3339, cred.CreatedAt); err != nil {
				return fmt.Errorf("invalid hand credential created_at")
			}
		}
		return nil
	case FaceOperationHandAdd:
		var v FaceHandAddResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "id", "label", "token", "application_key", "created_at"); err != nil {
			return err
		}
		if v.ID <= 0 || strings.TrimSpace(v.Label) == "" || v.Token == "" || v.ApplicationKey == "" {
			return fmt.Errorf("invalid hand add result")
		}
		if _, err := time.Parse(time.RFC3339, v.CreatedAt); err != nil {
			return fmt.Errorf("invalid hand add created_at")
		}
		return nil
	case FaceOperationHandRemove:
		var v FaceHandRemoveResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "id", "label", "disconnected"); err != nil {
			return err
		}
		if v.ID <= 0 || strings.TrimSpace(v.Label) == "" {
			return fmt.Errorf("invalid hand remove result")
		}
		return nil
	default:
		return fmt.Errorf("unsupported hand manage operation %q", operation)
	}
}
