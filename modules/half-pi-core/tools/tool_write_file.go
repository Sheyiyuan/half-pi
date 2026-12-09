package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func init() {
	executor.Register(executor.Tool{
		Name:        "write_file",
		Description: "创建文件，或在 read_file 后覆写或追加已有文件。",
		Annotations: executor.ToolAnnotations{Group: "fs", WorkspaceBound: true, Destructive: true},
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "path", Type: "string", Description: "要写入的文件路径"},
				{Name: "content", Type: "string", Description: "要写入的内容", Review: executor.ReviewRedact},
				{Name: "append", Type: "boolean", Description: "追加内容，默认覆写"},
				{Name: "create_dirs", Type: "boolean", Description: "创建缺失的父目录"},
				expectedSHA256Property(),
				{Name: "require_not_exists", Type: "boolean", Internal: true, Display: executor.DisplayHide, Review: executor.ReviewInclude},
			},
			Required: []string{"path", "content"},
		},
		DefaultConfirm: true,
		Execute:        writeFileExecute,
	})
}

func writeFileExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var p struct {
		Path             string `json:"path"`
		Content          string `json:"content"`
		Append           bool   `json:"append"`
		CreateDirs       bool   `json:"create_dirs"`
		ExpectedSHA256   string `json:"expected_sha256"`
		RequireNotExists bool   `json:"require_not_exists"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("解析写入参数失败: %v", err)}
	}
	if p.Path == "" {
		return &executor.ToolResult{Error: "path cannot be empty"}
	}
	snapshot, err := readWriteSnapshot(p.Path, p.ExpectedSHA256, p.RequireNotExists)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if p.CreateDirs && snapshot.info == nil {
		if err := os.MkdirAll(filepath.Dir(p.Path), 0755); err != nil {
			return &executor.ToolResult{Error: fmt.Sprintf("创建父目录失败: %v", err)}
		}
		// 创建父目录后重新解析其符号链接并复核目标状态。
		snapshot, err = readWriteSnapshot(p.Path, p.ExpectedSHA256, p.RequireNotExists)
		if err != nil {
			return &executor.ToolResult{Error: err.Error()}
		}
	}
	after := []byte(p.Content)
	action := "created"
	if snapshot.info != nil {
		action = "overwritten"
		if p.Append {
			action = "appended"
			after = append(append(make([]byte, 0, len(snapshot.data)+len(after)), snapshot.data...), after...)
		}
	}
	obs, err := snapshot.commit(ctx, p.Path, after)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	data := observationData(obs)
	data["path"], data["post_sha256"], data["bytes"], data["action"] = p.Path, obs.SHA256, len(p.Content), action
	return &executor.ToolResult{
		Success: true, Output: fmt.Sprintf("已写入: %s (%d 字节)", p.Path, len(p.Content)), Data: data,
		Blocks: writeResultBlocks(p.Path, snapshot, after, obs, true),
	}
}
