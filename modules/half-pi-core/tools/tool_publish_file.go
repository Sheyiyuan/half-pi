package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// PublishFileRequest 携带通过发布工具校验的参数。
type PublishFileRequest struct {
	Path        string `json:"path"`
	Title       string `json:"title,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	HandID      string `json:"hand_id,omitempty"`
}

// FilePublisher 在执行节点发布文件并返回已提交的回执。实现方负责校验实际文件的工作区归属、
// 源路径策略、文件类型和大小，并遵循 context 取消。授权和传输凭据通过可信调用方绑定，
// 返回的错误须可向用户和模型展示。
type FilePublisher func(context.Context, PublishFileRequest) (executor.ArtifactPublication, error)

type filePublisherContextKey struct{}

// WithFilePublisher 为当前工具运行上下文绑定节点的文件发布实现。
func WithFilePublisher(ctx context.Context, publish FilePublisher) context.Context {
	return context.WithValue(ctx, filePublisherContextKey{}, publish)
}

func init() {
	executor.Register(executor.Tool{
		Name:           "publish_file",
		Description:    "将工作区中的文件发布给用户下载，或作为会话产物供其他 Hand 通过 fetch_artifact 拉取（跨 Hand 传文件请先 publish_file 再在目标 Hand 调用 fetch_artifact）",
		Annotations:    executor.ToolAnnotations{Group: "fs", WorkspaceBound: true},
		DefaultConfirm: true,
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "path", Type: "string", Description: "工作区内的相对或绝对文件路径", Review: executor.ReviewInclude},
				{Name: "title", Type: "string", Description: "展示给用户的可选简短说明", Review: executor.ReviewInclude},
				{Name: "display_name", Type: "string", Description: "可选下载文件名，使用单个文件名", Review: executor.ReviewInclude},
				{Name: "hand_id", Type: "string", Description: "目标 Hand ID，省略则按会话设置选择", Review: executor.ReviewInclude},
			},
			Required: []string{"path"},
		},
		Check:   checkPublishFile,
		Execute: publishFileExecute,
	})
}

func parsePublishFileRequest(args json.RawMessage) (PublishFileRequest, error) {
	var request PublishFileRequest
	if err := json.Unmarshal(args, &request); err != nil {
		return request, fmt.Errorf("解析发布文件参数: %w", err)
	}
	if request.DisplayName != "" && !security.ValidArtifactFilename(request.DisplayName) {
		return request, fmt.Errorf("display_name 必须是有效的单个文件名")
	}
	if len(request.Title) > 1024 || strings.IndexFunc(request.Title, unicode.IsControl) >= 0 {
		return request, fmt.Errorf("title 最多 1024 字节且不得包含控制字符")
	}
	if len(request.HandID) > 512 || strings.IndexFunc(request.HandID, unicode.IsControl) >= 0 {
		return request, fmt.Errorf("hand_id 最多 512 字节且不得包含控制字符")
	}
	return request, nil
}

func checkPublishFile(args json.RawMessage) (executor.Decision, string) {
	request, err := parsePublishFileRequest(args)
	if err != nil {
		return executor.DecisionDeny, err.Error()
	}
	risk, reason := security.ClassifyArtifactPath(request.Path)
	switch risk {
	case security.RiskForbidden:
		return executor.DecisionDeny, reason
	case security.RiskSensitive:
		return executor.DecisionConfirm, reason
	default:
		return executor.DecisionAllow, ""
	}
}

func publishFileExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	request, err := parsePublishFileRequest(args)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if risk, reason := security.ClassifyArtifactPath(request.Path); risk == security.RiskForbidden {
		return &executor.ToolResult{Error: reason}
	}
	if err := ctx.Err(); err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	publish, _ := ctx.Value(filePublisherContextKey{}).(FilePublisher)
	if publish == nil {
		return &executor.ToolResult{Error: "当前执行节点未配置文件发布服务"}
	}
	publication, err := publish(ctx, request)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("发布文件失败: %v", err)}
	}
	if err := publication.Validate(); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("发布文件回执无效: %v", err)}
	}
	content, _ := json.Marshal(publication)
	return &executor.ToolResult{
		Success: true,
		Output: fmt.Sprintf("已将文件发送给用户：%s (%s, %d 字节, artifact_id=%s, sha256=%s)",
			publication.Filename, publication.MediaType, publication.SizeBytes, publication.ArtifactID, publication.SHA256),
		Blocks: []executor.ResultBlock{{Kind: executor.ResultBlockArtifact, Title: request.Title, Content: string(content)}},
	}
}
