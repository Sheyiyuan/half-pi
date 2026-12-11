package protocol

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MinFaceSecretValueBytes 是保险箱密钥明文值的最小字节数。
	MinFaceSecretValueBytes = 6
	// MaxFaceSecretValueBytes 限制通过 Face 提交的单个密钥明文或候选值字节数。
	MaxFaceSecretValueBytes = 1 << 20
)

// FaceSecretMeta 是不含任何明文或密文的保险箱密钥元数据视图。
type FaceSecretMeta struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Kind           string   `json:"kind"` // "env" | "file"
	Version        int64    `json:"version"`
	AllowedHands   []string `json:"allowed_hands"`
	RequireConfirm bool     `json:"require_confirm"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

// FaceSecretList 请求列出已存储的保险箱密钥元数据清单。
type FaceSecretList struct {
	RequestID string `json:"request_id"`
}

// FaceSecretListResult 返回保险箱密钥元数据清单。
type FaceSecretListResult struct {
	Secrets []FaceSecretMeta `json:"secrets"`
}

// FaceSecretUpsert 请求写入或轮换保险箱密钥（只写，不回显明文）。
type FaceSecretUpsert struct {
	RequestID      string   `json:"request_id"`
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	Kind           string   `json:"kind"`                   // "env" | "file"
	Value          string   `json:"value,omitempty"`        // UTF-8 plaintext (Write-Only, >= 6 bytes)
	ValueBase64    string   `json:"value_base64,omitempty"` // optional base64 for binary file secrets (mutually exclusive with Value)
	AllowedHands   []string `json:"allowed_hands,omitempty"`
	RequireConfirm *bool    `json:"require_confirm,omitempty"` // defaults to true when omitted
}

// FaceSecretUpsertResult 返回写入或轮换后的密钥元数据（永不回显明文）。
type FaceSecretUpsertResult struct {
	Secret FaceSecretMeta `json:"secret"`
}

// FaceSecretVerify 请求核验候选值是否匹配指定保险箱密钥。
type FaceSecretVerify struct {
	RequestID       string `json:"request_id"`
	Name            string `json:"name"`
	Candidate       string `json:"candidate,omitempty"`
	CandidateBase64 string `json:"candidate_base64,omitempty"`
}

// FaceSecretVerifyResult 返回密钥核验匹配结果。
type FaceSecretVerifyResult struct {
	Name    string `json:"name"`
	Matched bool   `json:"matched"`
}

// FaceSecretDelete 请求删除指定保险箱密钥。
type FaceSecretDelete struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
}

// FaceSecretDeleteResult 返回密钥删除结果。
type FaceSecretDeleteResult struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

func validateFaceSecretCommand(typ string, payload json.RawMessage) error {
	switch typ {
	case TypeFaceSecretList:
		var v FaceSecretList
		if err := decodeFacePayload(payload, &v); err != nil {
			return err
		}
		return requireFields(v.RequestID, "request_id")
	case TypeFaceSecretUpsert:
		var v FaceSecretUpsert
		if err := decodeFacePayload(payload, &v); err != nil {
			return err
		}
		if err := requireFields(v.RequestID, "request_id", v.Name, "name", v.Kind, "kind"); err != nil {
			return err
		}
		if v.Kind != "env" && v.Kind != "file" {
			return fmt.Errorf("kind must be \"env\" or \"file\"")
		}
		if v.Value != "" && v.ValueBase64 != "" {
			return fmt.Errorf("value and value_base64 are mutually exclusive")
		}
		if v.Value == "" && v.ValueBase64 == "" {
			return fmt.Errorf("value or value_base64 is required")
		}
		if v.Value != "" {
			if !utf8.ValidString(v.Value) {
				return fmt.Errorf("value must be valid UTF-8")
			}
			if len(v.Value) < MinFaceSecretValueBytes {
				return fmt.Errorf("value must be at least %d bytes", MinFaceSecretValueBytes)
			}
			if len(v.Value) > MaxFaceSecretValueBytes {
				return fmt.Errorf("value exceeds %d bytes", MaxFaceSecretValueBytes)
			}
		} else {
			decoded, err := base64.StdEncoding.DecodeString(v.ValueBase64)
			defer clear(decoded)
			if err != nil {
				return fmt.Errorf("invalid value_base64: %w", err)
			}
			if len(decoded) < MinFaceSecretValueBytes {
				return fmt.Errorf("decoded value_base64 must be at least %d bytes", MinFaceSecretValueBytes)
			}
			if len(decoded) > MaxFaceSecretValueBytes {
				return fmt.Errorf("decoded value_base64 exceeds %d bytes", MaxFaceSecretValueBytes)
			}
		}
		return nil
	case TypeFaceSecretVerify:
		var v FaceSecretVerify
		if err := decodeFacePayload(payload, &v); err != nil {
			return err
		}
		if err := requireFields(v.RequestID, "request_id", v.Name, "name"); err != nil {
			return err
		}
		if v.Candidate != "" && v.CandidateBase64 != "" {
			return fmt.Errorf("candidate and candidate_base64 are mutually exclusive")
		}
		if v.Candidate == "" && v.CandidateBase64 == "" {
			return fmt.Errorf("candidate or candidate_base64 is required")
		}
		if v.Candidate != "" {
			if !utf8.ValidString(v.Candidate) {
				return fmt.Errorf("candidate must be valid UTF-8")
			}
			if len(v.Candidate) > MaxFaceSecretValueBytes {
				return fmt.Errorf("candidate exceeds %d bytes", MaxFaceSecretValueBytes)
			}
		} else {
			decoded, err := base64.StdEncoding.DecodeString(v.CandidateBase64)
			defer clear(decoded)
			if err != nil {
				return fmt.Errorf("invalid candidate_base64: %w", err)
			}
			if len(decoded) > MaxFaceSecretValueBytes {
				return fmt.Errorf("decoded candidate_base64 exceeds %d bytes", MaxFaceSecretValueBytes)
			}
		}
		return nil
	case TypeFaceSecretDelete:
		var v FaceSecretDelete
		if err := decodeFacePayload(payload, &v); err != nil {
			return err
		}
		return requireFields(v.RequestID, "request_id", v.Name, "name")
	default:
		return fmt.Errorf("unsupported secret command %q", typ)
	}
}

func validateFaceSecretResult(operation FaceOperation, data json.RawMessage) error {
	switch operation {
	case FaceOperationSecretList:
		var v FaceSecretListResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "secrets"); err != nil {
			return err
		}
		if v.Secrets == nil {
			return fmt.Errorf("secrets is required")
		}
		for _, item := range v.Secrets {
			if err := validateFaceSecretMeta(item); err != nil {
				return err
			}
		}
		return nil
	case FaceOperationSecretUpsert:
		var v FaceSecretUpsertResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "secret"); err != nil {
			return err
		}
		return validateFaceSecretMeta(v.Secret)
	case FaceOperationSecretVerify:
		var v FaceSecretVerifyResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "name", "matched"); err != nil {
			return err
		}
		if strings.TrimSpace(v.Name) == "" {
			return fmt.Errorf("name is required")
		}
		return nil
	case FaceOperationSecretDelete:
		var v FaceSecretDeleteResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if err := requireJSONFields(data, "name", "deleted"); err != nil {
			return err
		}
		if strings.TrimSpace(v.Name) == "" {
			return fmt.Errorf("name is required")
		}
		return nil
	default:
		return fmt.Errorf("unsupported secret operation %q", operation)
	}
}

func validateFaceSecretMeta(meta FaceSecretMeta) error {
	if strings.TrimSpace(meta.ID) == "" || strings.TrimSpace(meta.Name) == "" {
		return fmt.Errorf("invalid secret metadata identity")
	}
	if meta.Kind != "env" && meta.Kind != "file" {
		return fmt.Errorf("invalid secret metadata kind")
	}
	if meta.Version < 1 {
		return fmt.Errorf("invalid secret metadata version")
	}
	if meta.AllowedHands == nil {
		return fmt.Errorf("allowed_hands must not be null")
	}
	if _, err := time.Parse(time.RFC3339, meta.CreatedAt); err != nil {
		return fmt.Errorf("invalid secret created_at")
	}
	if _, err := time.Parse(time.RFC3339, meta.UpdatedAt); err != nil {
		return fmt.Errorf("invalid secret updated_at")
	}
	return nil
}
