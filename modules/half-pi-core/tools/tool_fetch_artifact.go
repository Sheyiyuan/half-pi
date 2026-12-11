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

// FetchArtifactRequest 携带已校验的附件提取参数。
type FetchArtifactRequest struct {
	ArtifactID string `json:"artifact_id"`
	Path       string `json:"path"`
	HandID     string `json:"hand_id,omitempty"`
}

// FileFetcher 将附件完整保存到工作区并返回已校验的元数据。
// 实现通过可信调用方绑定授权，错误须可向用户和模型展示。
type FileFetcher func(context.Context, FetchArtifactRequest) (executor.ArtifactPublication, error)

type fileFetcherContextKey struct{}

// WithFileFetcher 为当前工具运行上下文绑定节点的附件提取实现。
func WithFileFetcher(ctx context.Context, fetch FileFetcher) context.Context {
	return context.WithValue(ctx, fileFetcherContextKey{}, fetch)
}

func init() {
	executor.Register(executor.Tool{
		Name:           "fetch_artifact",
		Description:    "将本会话中的产物（用户上传的附件或其他 Hand 通过 publish_file 发布的文件）保存为工作区内的新文件",
		Annotations:    executor.ToolAnnotations{Group: "fs", WorkspaceBound: true, Destructive: true},
		DefaultConfirm: true,
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "artifact_id", Type: "string", Description: "本会话中的产物 ID（用户上传附件或 publish_file 返回的 artifact_id）", Review: executor.ReviewInclude},
				{Name: "path", Type: "string", Description: "工作区内的新文件路径，父目录必须已存在", Review: executor.ReviewInclude},
				{Name: "hand_id", Type: "string", Description: "目标 Hand ID，省略则按会话设置选择", Review: executor.ReviewInclude},
			},
			Required: []string{"artifact_id", "path"},
		},
		Check:   checkFetchArtifact,
		Execute: fetchArtifactExecute,
	})
}

func parseFetchArtifactRequest(args json.RawMessage) (FetchArtifactRequest, error) {
	var request FetchArtifactRequest
	if err := json.Unmarshal(args, &request); err != nil {
		return request, fmt.Errorf("解析附件提取参数: %w", err)
	}
	if !executor.ValidArtifactID(request.ArtifactID) {
		return request, fmt.Errorf("artifact_id 格式无效")
	}
	if len(request.HandID) > 512 || strings.IndexFunc(request.HandID, unicode.IsControl) >= 0 {
		return request, fmt.Errorf("hand_id 最多 512 字节且不得包含控制字符")
	}
	return request, nil
}

func checkFetchArtifact(args json.RawMessage) (executor.Decision, string) {
	request, err := parseFetchArtifactRequest(args)
	if err != nil {
		return executor.DecisionDeny, err.Error()
	}
	switch risk, reason := security.ClassifyArtifactDestination(request.Path); risk {
	case security.RiskForbidden:
		return executor.DecisionDeny, reason
	case security.RiskSensitive:
		return executor.DecisionConfirm, reason
	default:
		return executor.DecisionAllow, ""
	}
}

func fetchArtifactExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	request, err := parseFetchArtifactRequest(args)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if risk, reason := security.ClassifyArtifactDestination(request.Path); risk == security.RiskForbidden {
		return &executor.ToolResult{Error: reason}
	}
	if err := ctx.Err(); err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	fetch, _ := ctx.Value(fileFetcherContextKey{}).(FileFetcher)
	if fetch == nil {
		return &executor.ToolResult{Error: "当前执行节点未配置附件提取服务"}
	}
	publication, err := fetch(ctx, request)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("提取附件失败: %v", err)}
	}
	if err := publication.Validate(); err != nil || publication.ArtifactID != request.ArtifactID {
		return &executor.ToolResult{Error: "提取附件回执无效"}
	}
	return &executor.ToolResult{
		Success: true,
		Output:  fmt.Sprintf("已保存附件 %s 至 %s (%d 字节, sha256=%s)", request.ArtifactID, request.Path, publication.SizeBytes, publication.SHA256),
	}
}
