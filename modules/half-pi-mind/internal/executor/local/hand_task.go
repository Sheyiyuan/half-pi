package local

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

const taskQueryTimeout = 10 * time.Second

func taskDependencies(ctx context.Context) (*RemoteBridge, string, error) {
	bridge := RemoteBridgeFromContext(ctx)
	if bridge == nil || bridge.Tasks == nil || bridge.SessionID == nil {
		return nil, "", fmt.Errorf("后台任务系统未初始化")
	}
	sessionID := bridge.SessionID()
	if sessionID == "" {
		return nil, "", fmt.Errorf("当前会话不可用")
	}
	return bridge, sessionID, nil
}

func getHandTask(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	bridge, sessionID, err := taskDependencies(ctx)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if !canReadModelTask(ctx, sessionID, false) {
		return &executor.ToolResult{Error: "后台任务不可见"}
	}
	var params struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("参数解析失败: %v", err)}
	}
	if params.TaskID == "" {
		tasks, err := bridge.Tasks.List(sessionID)
		if err != nil {
			return &executor.ToolResult{Error: err.Error()}
		}
		if !canReadModelTask(ctx, sessionID, false) {
			return &executor.ToolResult{Error: "后台任务不可见"}
		}
		for i := range tasks {
			tasks[i].ArgsDigest = ""
			if requestctx.Source(ctx) == "face" {
				tasks[i].Error = ""
			}
		}
		result := jsonToolResult(map[string]any{"tasks": tasks})
		for _, task := range tasks {
			result.CompactFacts = append(result.CompactFacts, taskCompactFact(task))
		}
		return result
	}
	queryCtx, cancel := context.WithTimeout(ctx, taskQueryTimeout)
	defer cancel()
	task, err := bridge.Tasks.Get(queryCtx, sessionID, params.TaskID)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if !canReadModelTask(ctx, sessionID, false) {
		return &executor.ToolResult{Error: "后台任务不可见"}
	}
	if requestctx.Source(ctx) == "face" {
		task.Error = ""
	}
	return taskToolResult(task)
}

func readHandTaskLog(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	bridge, sessionID, err := taskDependencies(ctx)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if !canReadModelTask(ctx, sessionID, true) {
		return &executor.ToolResult{Error: "后台任务日志不可见"}
	}
	var params struct {
		TaskID string `json:"task_id"`
		Offset int64  `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &params); err != nil || params.TaskID == "" {
		return &executor.ToolResult{Error: "task_id 参数不能为空"}
	}
	if params.Limit == 0 {
		params.Limit = 4096
	}
	queryCtx, cancel := context.WithTimeout(ctx, taskQueryTimeout)
	defer cancel()
	read := bridge.Tasks.ReadLog
	face := requestctx.Source(ctx) == "face"
	if face {
		read = bridge.Tasks.ReadTransparentLog
	}
	page, err := read(queryCtx, sessionID, params.TaskID, params.Offset, params.Limit)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	data := string(page.Data)
	if face {
		if !canReadModelTask(ctx, sessionID, true) {
			return &executor.ToolResult{Error: "后台任务日志不可见"}
		}
		data = security.RedactSensitiveText(data).Text
	}
	result := jsonToolResult(map[string]any{
		"task_id": page.TaskID, "offset": page.Offset, "next_offset": page.NextOffset,
		"data": data, "eof": page.EOF, "truncated": page.Truncated,
	})
	result.CompactFacts = []executor.CompactFact{{Kind: "task", TaskID: page.TaskID, Truncated: page.Truncated}}
	return result
}

func canReadModelTask(ctx context.Context, sessionID string, detail bool) bool {
	if requestctx.Source(ctx) != "face" {
		return true
	}
	access, bound, err := requestctx.CurrentAccess(ctx)
	return err == nil && bound && access.Allows(sessionID, access.GroupID, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead) &&
		(!detail || access.ToolDetailMode == protocol.FaceDetailModeTransparent)
}

func cancelHandTask(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	bridge, sessionID, err := taskDependencies(ctx)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if requestctx.Source(ctx) == "face" {
		access, bound, err := requestctx.CurrentAccess(ctx)
		if err != nil || !bound || !access.Allows(sessionID, access.GroupID, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeTasksCancel) {
			return &executor.ToolResult{Error: "无权取消后台任务"}
		}
	}
	var params struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(args, &params); err != nil || params.TaskID == "" {
		return &executor.ToolResult{Error: "task_id 参数不能为空"}
	}
	queryCtx, cancel := context.WithTimeout(ctx, taskQueryTimeout)
	defer cancel()
	result, err := bridge.Tasks.Cancel(queryCtx, sessionID, params.TaskID, "user")
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	toolResult := jsonToolResult(result)
	toolResult.CompactFacts = []executor.CompactFact{{Kind: "task", TaskID: params.TaskID, Status: string(result.Status)}}
	return toolResult
}

func taskToolResult(task remoteexec.Task) *executor.ToolResult {
	task.ArgsDigest = ""
	result := jsonToolResult(task)
	result.CompactFacts = []executor.CompactFact{taskCompactFact(task)}
	return result
}

func taskCompactFact(task remoteexec.Task) executor.CompactFact {
	return executor.CompactFact{
		Kind: "task", HandID: task.HandID, TaskID: task.TaskID,
		Tool: task.Tool, Status: string(task.Status), Truncated: task.Truncated,
	}
}

func jsonToolResult(value any) *executor.ToolResult {
	data, _ := json.Marshal(value)
	return &executor.ToolResult{Success: true, Output: string(data), Data: value}
}
