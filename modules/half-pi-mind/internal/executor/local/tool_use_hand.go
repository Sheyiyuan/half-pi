package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func init() {
	executor.Register(executor.Tool{
		Annotations: executor.ToolAnnotations{Group: "hand", Destructive: true},
		Name:        "use_hand",
		Description: "在指定 Hand 上执行工具。若不指定 hand_id，使用当前会话默认 Hand。",
		OwnsConfirm: true,
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "tool", Type: "string", Description: "要执行的工具名称"},
				{Name: "args", Type: "object", Description: "工具参数"},
				{Name: "hand_id", Type: "string", Description: "目标 Hand ID，不传则用默认 Hand"},
				{Name: "confirm", Type: "boolean", Description: "设为 true 会在执行前请求用户确认"},
				{Name: "timeout_ms", Type: "integer", Description: "超时毫秒数（默认 30000）"},
				{Name: "background", Type: "boolean", Description: "作为 Hand 持久化后台任务启动（强制确认）"},
				{Name: "task_timeout_ms", Type: "integer", Description: "后台任务最长运行毫秒数"},
			},
			Required: []string{"tool", "args"},
		},
		Execute: executeUseHand,
	})
}

// HandCallOptions 描述一次发送给目标 Hand 的工具调用。
type HandCallOptions struct {
	Tool          string         `json:"tool"`
	Args          map[string]any `json:"args"`
	HandID        string         `json:"hand_id"`
	Confirm       bool           `json:"confirm"`
	TimeoutMs     int            `json:"timeout_ms"`
	Background    bool           `json:"background"`
	TaskTimeoutMs int64          `json:"task_timeout_ms"`
	Purpose       string         `json:"-"`
}

func executeUseHand(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var params HandCallOptions
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.UseNumber()
	if err := decoder.Decode(&params); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("参数解析失败: %v", err)}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return &executor.ToolResult{Error: "参数解析失败: JSON 后存在多余内容"}
	}
	if params.Tool == "" {
		return &executor.ToolResult{Error: "tool 参数不能为空"}
	}
	if params.Args == nil {
		return &executor.ToolResult{Error: "args 参数必须是对象"}
	}

	return executeDeviceTool(ctx, RemoteBridgeFromContext(ctx), params)
}
