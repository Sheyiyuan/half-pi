package local

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
)

func init() {
	executor.Register(executor.Tool{
		Annotations: executor.ToolAnnotations{Group: "delegation"},
		Name:        delegation.ToolName,
		Description: "接纳一条只读委派，立即返回委派 ID。目标设备与证据由用户为本次 Chat 选定。",
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "brief", Type: "string", Description: "本次委派要核实的问题，最多 4 KiB",
					Review: executor.ReviewRequireUser, Display: executor.DisplayHide},
				{Name: "budget", Type: "object", Description: "可选上限，字段 model_requests、evidence_reads、timeout_ms、tokens，省略字段沿用默认",
					Review: executor.ReviewRequireUser, Display: executor.DisplayHide},
			},
			Required: []string{"brief"},
		},
		Execute: delegate,
	})
}

func delegate(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	request, err := protocol.StrictDecode[delegation.Request](args)
	if err != nil {
		return &executor.ToolResult{Error: "委派参数无效"}
	}
	record, err := delegation.Submit(ctx, request)
	switch {
	case err == nil:
		return jsonToolResult(struct {
			ID     string `json:"delegation_id"`
			Status string `json:"status"`
		}{ID: record.ID, Status: string(record.Status)})
	case errors.Is(err, delegation.ErrForbidden):
		return &executor.ToolResult{Error: "本次 Chat 调用未获委派授权"}
	case errors.Is(err, delegation.ErrInvalid):
		return &executor.ToolResult{Error: "委派参数或预算无效"}
	case errors.Is(err, delegation.ErrConflict):
		return &executor.ToolResult{Error: "委派内容与原请求冲突"}
	case errors.Is(err, delegation.ErrParentQuota):
		return &executor.ToolResult{Error: "本次 Chat 已接纳一条委派"}
	case errors.Is(err, delegation.ErrQueueFull):
		return &executor.ToolResult{Error: "委派队列已满，请稍后重试"}
	case errors.Is(err, delegation.ErrPrincipalQuota):
		return &executor.ToolResult{Error: "当前主体的待处理委派已达上限，请稍后重试"}
	case errors.Is(err, delegation.ErrNotFound):
		return &executor.ToolResult{Error: "所选设备或证据不可用"}
	default:
		return &executor.ToolResult{Error: "未能确认委派接纳"}
	}
}
