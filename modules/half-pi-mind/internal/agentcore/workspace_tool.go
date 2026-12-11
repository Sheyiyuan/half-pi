package agentcore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
)

// SetAllowLocalTools 配置工作环境工具是否可以在 Mind 本机执行。
func (c *Core) SetAllowLocalTools(allow bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.allowLocalTools = &allow
}

// SetRequireExplicitLocal 控制本机工具是否必须显式指定 hand_id 为 local。
func (c *Core) SetRequireExplicitLocal(require bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.requireExplicitLocal = require
}

type workspaceTargetRequired struct {
	Code        string   `json:"code"`
	OnlineHands []string `json:"online_hands"`
	Message     string   `json:"message"`
}

func routeWorkspaceTool(ctx context.Context, meta corelifecycle.Meta, name string, args json.RawMessage, confirm bool, purpose string, allowLocal *bool, requireExplicitLocal bool) (json.RawMessage, *executor.ToolResult) {
	params := map[string]json.RawMessage{}
	if len(args) != 0 {
		if err := json.Unmarshal(args, &params); err != nil || params == nil {
			return nil, &executor.ToolResult{Error: "工作环境工具参数必须是 JSON 对象"}
		}
	}
	options := local.HandCallOptions{Tool: name, Confirm: confirm, Purpose: purpose}
	if value, ok := params["hand_id"]; ok {
		if bytes.Equal(value, []byte("null")) || json.Unmarshal(value, &options.HandID) != nil {
			return nil, &executor.ToolResult{Error: "hand_id 参数必须是字符串"}
		}
		delete(params, "hand_id")
	}
	if name == "exec_command" {
		if value, ok := params["durable"]; ok && (bytes.Equal(value, []byte("null")) || json.Unmarshal(value, &options.Background) != nil) {
			return nil, &executor.ToolResult{Error: "durable 参数必须是布尔值"}
		}
		if value, ok := params["task_timeout_ms"]; ok && (bytes.Equal(value, []byte("null")) || json.Unmarshal(value, &options.TaskTimeoutMs) != nil) {
			return nil, &executor.ToolResult{Error: "task_timeout_ms 参数必须是整数"}
		}
		if options.Background && tools.IsTTYCommand(name, args) {
			return nil, &executor.ToolResult{Error: tools.DurableTTYError}
		}
		delete(params, "durable")
		delete(params, "task_timeout_ms")
	}

	bridge := local.RemoteBridgeFromContext(ctx)
	localEnabled := bridge == nil
	if allowLocal != nil {
		localEnabled = *allowLocal
	}
	explicitLocal := options.HandID == "local"
	if explicitLocal && !localEnabled {
		return nil, &executor.ToolResult{Error: `当前 Mind 服务模式未启用本地工具执行，请指定在线 Hand 或使用 hand(action="list") 查看可用设备`}
	}
	if name == "write_stdin" && bridge != nil {
		if rawSID, ok := params["session_id"]; ok {
			var sid string
			if json.Unmarshal(rawSID, &sid) == nil && sid != "" {
				owner, _, bound, err := bridge.ResolveExecSession(sid, options.HandID)
				if err != nil {
					return nil, &executor.ToolResult{Error: err.Error()}
				}
				if bound && options.HandID == "" {
					options.HandID = owner
				}
			}
		}
	}
	if options.HandID == "" {
		if bridge != nil && bridge.ActiveHand != nil {
			options.HandID = bridge.ActiveHand()
		}
		if options.HandID == "" {
			online := make([]string, 0)
			if bridge != nil && bridge.Hub != nil {
				for _, peer := range bridge.Hub.PeersByType(hub.PeerHand) {
					online = append(online, peer.ID)
				}
			}
			if !localEnabled || requireExplicitLocal || len(online) > 0 {
				sort.Strings(online)
				detail := workspaceTargetRequired{Code: "hand_target_required", OnlineHands: online,
					Message: `请指定 hand_id，或调用 hand(action="select", hand_id="...") 设置默认 Hand`}
				encoded, _ := json.Marshal(detail)
				return nil, &executor.ToolResult{Error: string(encoded), Data: detail}
			}
		}
	}
	clean, _ := json.Marshal(params)
	// 只有显式请求 local 才是本机覆盖，持久化的默认 Hand ID 始终是远程设备。
	if options.HandID == "" || explicitLocal {
		if options.Background {
			return nil, &executor.ToolResult{Error: "durable=true 需要远程 Hand，本机不支持持久后台任务"}
		}
		return clean, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(clean))
	decoder.UseNumber()
	if err := decoder.Decode(&options.Args); err != nil {
		return nil, &executor.ToolResult{Error: fmt.Sprintf("参数解析失败: %v", err)}
	}
	ctx = executor.WithLifecycleMeta(ctx, meta)
	return nil, local.ExecuteWorkspaceToolOnHand(ctx, bridge, options)
}
