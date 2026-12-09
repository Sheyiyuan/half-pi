package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// FaceFeatureProjects 协商项目管理及会话项目关联。
	FaceFeatureProjects FaceFeature = "projects.v1"
	// TypeFaceProjectList 请求列出项目。
	TypeFaceProjectList = "face.project.list"
	// TypeFaceProjectUpsert 请求创建或更新项目。
	TypeFaceProjectUpsert = "face.project.upsert"
	// TypeFaceProjectDelete 请求删除项目。
	TypeFaceProjectDelete = "face.project.delete"
	// FaceOperationProjectList 返回项目列表。
	FaceOperationProjectList FaceOperation = "project.list"
	// FaceOperationProjectUpsert 返回已保存的项目。
	FaceOperationProjectUpsert FaceOperation = "project.upsert"
	// FaceOperationProjectDelete 确认项目已删除。
	FaceOperationProjectDelete FaceOperation = "project.delete"
)

// FaceProjectWorkspace 标识项目在某个 Hand 上的工作目录。
type FaceProjectWorkspace struct {
	HandID  string `json:"hand_id"`
	WorkDir string `json:"work_dir"`
	Label   string `json:"label,omitempty"`
}

// FaceProject 描述项目、工作目录及新会话默认设置。
type FaceProject struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	Description    string                 `json:"description,omitempty"`
	Workspaces     []FaceProjectWorkspace `json:"workspaces"`
	DefaultHandID  string                 `json:"default_hand_id,omitempty"`
	DefaultMode    string                 `json:"default_mode,omitempty"`
	DefaultModelID string                 `json:"default_model_id,omitempty"`
	CreatedAt      time.Time              `json:"created_at"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

// FaceProjectList 请求读取工作区的项目列表。
type FaceProjectList struct {
	RequestID string `json:"request_id"`
}

// FaceProjectListResult 返回项目列表。
type FaceProjectListResult struct {
	Projects []FaceProject `json:"projects"`
}

// FaceProjectUpsert 创建或替换项目及其工作目录。
type FaceProjectUpsert struct {
	RequestID      string                 `json:"request_id"`
	ID             string                 `json:"id,omitempty"`
	Name           string                 `json:"name"`
	Description    string                 `json:"description,omitempty"`
	Workspaces     []FaceProjectWorkspace `json:"workspaces"`
	DefaultHandID  string                 `json:"default_hand_id,omitempty"`
	DefaultMode    string                 `json:"default_mode,omitempty"`
	DefaultModelID string                 `json:"default_model_id,omitempty"`
}

// FaceProjectDelete 按 ID 删除项目。
type FaceProjectDelete struct {
	RequestID string `json:"request_id"`
	ID        string `json:"id"`
}

func validOptionalLabel(s string) bool {
	return s == "" || validModelLabel(s)
}

// ValidateFaceProjectUpsert 校验项目字段及工作目录的唯一性。
func ValidateFaceProjectUpsert(v FaceProjectUpsert) error {
	if !validOptionalLabel(v.ID) || strings.TrimSpace(v.Name) == "" || len(v.Name) > 128 || containsControlRune(v.Name) ||
		len(v.Description) > 1024 || len(v.Workspaces) > 64 || len(v.DefaultHandID) > 128 ||
		containsControlRune(v.DefaultHandID) || !validOptionalLabel(v.DefaultModelID) ||
		(v.DefaultMode != "" && !ValidFaceSecurityMode(v.DefaultMode)) {
		return fmt.Errorf("invalid project fields")
	}
	seen := make(map[[2]string]bool, len(v.Workspaces))
	for _, w := range v.Workspaces {
		key := [2]string{w.HandID, w.WorkDir}
		if strings.TrimSpace(w.HandID) == "" || len(w.HandID) > 128 || containsControlRune(w.HandID) ||
			strings.TrimSpace(w.WorkDir) == "" || len(w.WorkDir) > 1024 || containsControlRune(w.WorkDir) ||
			len(w.Label) > 128 || containsControlRune(w.Label) || seen[key] {
			return fmt.Errorf("invalid or duplicate project workspace")
		}
		seen[key] = true
	}
	return nil
}

func validateFaceProject(v FaceProject) error {
	if !validModelLabel(v.ID) || v.Workspaces == nil || v.CreatedAt.IsZero() || v.UpdatedAt.IsZero() {
		return fmt.Errorf("invalid project metadata")
	}
	return ValidateFaceProjectUpsert(FaceProjectUpsert{
		ID: v.ID, Name: v.Name, Description: v.Description, Workspaces: v.Workspaces,
		DefaultHandID: v.DefaultHandID, DefaultMode: v.DefaultMode, DefaultModelID: v.DefaultModelID,
	})
}

func validateFaceProjectResult(operation FaceOperation, data json.RawMessage) error {
	switch operation {
	case FaceOperationProjectList:
		var v FaceProjectListResult
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		if v.Projects == nil {
			return fmt.Errorf("projects collection is required")
		}
		for _, p := range v.Projects {
			if err := validateFaceProject(p); err != nil {
				return err
			}
		}
	case FaceOperationProjectUpsert:
		var v FaceProject
		if err := decodeFacePayload(data, &v); err != nil {
			return err
		}
		return validateFaceProject(v)
	case FaceOperationProjectDelete:
		if strings.TrimSpace(string(data)) == "null" {
			return fmt.Errorf("delete result must be an object")
		}
		return decodeFacePayload(data, &struct{}{})
	}
	return nil
}
