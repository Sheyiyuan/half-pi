package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/tooloutput"
)

func init() {
	executor.Register(executor.Tool{
		Annotations: executor.ToolAnnotations{Group: "runtime", ReadOnly: true, Idempotent: true},
		Name:        tooloutput.ReadToolName,
		Description: "按字节分页读取当前会话的工具证据。使用结果的 next_offset 读下一页，直到 eof。",
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "output_id", Type: "string", Description: "工具结果提供的证据 ID"},
				{Name: "offset", Type: "integer", Description: "字节偏移，默认 0"},
				{Name: "limit", Type: "integer", Description: fmt.Sprintf("每页字节上限，默认及最大为 %d", tooloutput.ModelPageBytes)},
			},
			Required: []string{"output_id"},
		},
		Execute: readToolOutput,
	})
}

func readToolOutput(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var request struct {
		ID     string `json:"output_id"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &request); err != nil || request.Offset < 0 || request.Limit < 0 ||
		request.Limit > tooloutput.ModelPageBytes {
		return &executor.ToolResult{Error: "证据查询参数无效"}
	}
	if request.Limit == 0 {
		request.Limit = tooloutput.ModelPageBytes
	}
	page, err := tooloutput.Read(ctx, request.ID, request.Offset, request.Limit)
	switch {
	case errors.Is(err, store.ErrToolOutputNotFound):
		return &executor.ToolResult{Error: "工具证据不存在"}
	case errors.Is(err, store.ErrToolOutputPosition):
		return &executor.ToolResult{Error: "无效的字节位置或页长"}
	case err != nil:
		return &executor.ToolResult{Error: "工具证据不可用"}
	}
	// 正文只在本 Chat 的模型上下文重新鉴权后读取，工具历史保存页元数据。
	page.Details = ""
	return jsonToolResult(page.ToolOutputPage)
}
