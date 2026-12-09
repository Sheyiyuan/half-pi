package protocol

import (
	"encoding/json"
	"fmt"
)

const (
	// FaceFeatureSettings 协商全局工作区默认设置。
	FaceFeatureSettings FaceFeature = "settings.v1"
	// TypeFaceSettingsGet 请求读取工作区设置。
	TypeFaceSettingsGet = "face.settings.get"
	// TypeFaceSettingsSet 请求更新工作区设置。
	TypeFaceSettingsSet = "face.settings.set"
	// FaceOperationSettingsGet 返回当前工作区设置。
	FaceOperationSettingsGet FaceOperation = "settings.get"
	// FaceOperationSettingsSet 返回已更新的工作区设置。
	FaceOperationSettingsSet FaceOperation = "settings.set"
)

// FaceSettingsGet 请求当前工作区设置。
type FaceSettingsGet struct {
	RequestID string `json:"request_id"`
}

// FaceSettingsResult 返回工作区默认模式和管理权限。
type FaceSettingsResult struct {
	DefaultMode string `json:"default_mode"`
	CanManage   bool   `json:"can_manage"`
}

// FaceSettingsSet 修改工作区默认模式。
type FaceSettingsSet struct {
	RequestID   string `json:"request_id"`
	DefaultMode string `json:"default_mode"`
}

// ValidFaceSecurityMode 校验 Face 写入允许的安全模式。
func ValidFaceSecurityMode(mode string) bool {
	switch mode {
	case "strict", "normal", "review", "yolo":
		return true
	default:
		return false
	}
}

func validateFaceSettingsResult(data json.RawMessage) error {
	var v FaceSettingsResult
	if err := decodeFacePayload(data, &v); err != nil {
		return err
	}
	if err := requireJSONFields(data, "default_mode", "can_manage"); err != nil {
		return err
	}
	if !ValidFaceSecurityMode(v.DefaultMode) {
		return fmt.Errorf("invalid workspace default_mode")
	}
	return nil
}
