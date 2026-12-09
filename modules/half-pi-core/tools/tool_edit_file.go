package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func init() {
	editProperties := []executor.PropertySchema{
		{Name: "old_string", Type: "string", Description: "匹配的原文", Review: executor.ReviewRedact},
		{Name: "new_string", Type: "string", Description: "替换后的内容，可为空字符串", Review: executor.ReviewRedact},
		{Name: "replace_all", Type: "boolean", Description: "替换所有匹配，默认要求唯一匹配"},
	}
	properties := []executor.PropertySchema{
		{Name: "path", Type: "string", Description: "要编辑的文件路径"},
		{
			Name: "edits", Type: "array", Description: "按顺序应用的原子批量替换，不能与单次替换同时使用",
			Items: &executor.ObjectSchema{Properties: editProperties, Required: []string{"old_string", "new_string"}},
		},
		expectedSHA256Property(),
	}
	executor.Register(executor.Tool{
		Name:        "edit_file",
		Description: "先用 read_file 读取文件，再用 old_string/new_string 精确替换，或用 edits 顺序应用一批替换。",
		Annotations: executor.ToolAnnotations{Group: "fs", WorkspaceBound: true, Destructive: true},
		Parameters: &executor.ObjectSchema{
			Properties: append(properties, editProperties...),
			Required:   []string{"path"},
		},
		DefaultConfirm: true,
		Execute:        editFileExecute,
	})
}

type fileEdit struct {
	OldString  *string `json:"old_string"`
	NewString  *string `json:"new_string"`
	ReplaceAll *bool   `json:"replace_all"`
}

func editFileExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var p struct {
		fileEdit
		Path           string      `json:"path"`
		Edits          *[]fileEdit `json:"edits"`
		ExpectedSHA256 string      `json:"expected_sha256"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("解析编辑参数失败: %v", err)}
	}
	if p.Path == "" {
		return &executor.ToolResult{Error: "path cannot be empty"}
	}
	edits := []fileEdit{p.fileEdit}
	if p.Edits != nil {
		if p.OldString != nil || p.NewString != nil || p.ReplaceAll != nil || len(*p.Edits) == 0 {
			return &executor.ToolResult{Error: "需要非空 old_string 或非空 edits（两者只能选一）"}
		}
		edits = *p.Edits
	}
	for i, edit := range edits {
		if edit.OldString == nil || *edit.OldString == "" || edit.NewString == nil {
			return &executor.ToolResult{Error: fmt.Sprintf("编辑 %d 需要非空 old_string 和 new_string 字段", i+1)}
		}
	}

	snapshot, err := readWriteSnapshot(p.Path, p.ExpectedSHA256, false)
	if errors.Is(err, errFileTooBig) {
		return &executor.ToolResult{Error: "文件超过 16 MiB 完整摘要上限，拒绝整文件 edit_file"}
	}
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if snapshot.info == nil {
		return &executor.ToolResult{Error: "要编辑的文件不存在"}
	}
	content, changes := string(snapshot.data), 0
	for i, edit := range edits {
		old, replacement := *edit.OldString, *edit.NewString
		count := strings.Count(content, old)
		if count == 0 {
			return &executor.ToolResult{Error: fmt.Sprintf("编辑 %d 的 old_string 未找到，请用 read_file 确认当前内容", i+1)}
		}
		if count > 1 && (edit.ReplaceAll == nil || !*edit.ReplaceAll) {
			return &executor.ToolResult{Error: fmt.Sprintf("编辑 %d 的 old_string 匹配 %d 处（行号 %s），请扩大上下文或使用 replace_all",
				i+1, count, editMatchLines(content, old))}
		}
		if growth := len(replacement) - len(old); growth > 0 && count > (MaxObservationHashBytes-len(content))/growth {
			return &executor.ToolResult{Error: fmt.Sprintf("编辑 %d 的结果超过 16 MiB 完整摘要上限", i+1)}
		}
		content = strings.ReplaceAll(content, old, replacement)
		changes += count
	}

	after := []byte(content)
	obs, err := snapshot.commit(ctx, p.Path, after)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	data := observationData(obs)
	data["path"], data["post_sha256"] = p.Path, obs.SHA256
	return &executor.ToolResult{
		Success: true, Output: fmt.Sprintf("已编辑: %s (%d 处修改)", p.Path, changes), Data: data,
		Blocks: writeResultBlocks(p.Path, snapshot, after, obs, false),
	}
}

func editMatchLines(content, pattern string) string {
	var lines strings.Builder
	line := 1
	for i := 0; i < 20; i++ {
		at := strings.Index(content, pattern)
		if at < 0 {
			break
		}
		line += strings.Count(content[:at], "\n")
		if i > 0 {
			lines.WriteString(", ")
		}
		fmt.Fprint(&lines, line)
		end := at + len(pattern)
		line += strings.Count(content[at:end], "\n")
		content = content[end:]
	}
	if strings.Contains(content, pattern) {
		lines.WriteString(", …")
	}
	return lines.String()
}
