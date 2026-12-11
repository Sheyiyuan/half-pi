package local

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func init() {
	executor.Register(executor.Tool{
		Name:        "hand",
		Description: "查看在线 Hand、选择会话默认设备、检查工具契约或管理持久后台任务。",
		Annotations: executor.ToolAnnotations{Group: "hand"},
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "action", Review: executor.ReviewInclude, Type: "string", Description: "list | info | select | task_list | task_log | task_cancel | tool_schema"},
				{Name: "hand_id", Review: executor.ReviewInclude, Type: "string", Description: "info、select 或 tool_schema 的目标 Hand；省略时使用或查询当前默认值"},
				{Name: "tool", Review: executor.ReviewInclude, Type: "string", Description: "tool_schema 要查询的工具名"},
				{Name: "task_id", Review: executor.ReviewInclude, Type: "string", Description: "task_log、task_cancel 所需的任务 ID；task_list 可指定一个任务"},
				{Name: "offset", Review: executor.ReviewInclude, Type: "integer", Description: "日志起始字节，默认 0"},
				{Name: "limit", Review: executor.ReviewInclude, Type: "integer", Description: "日志读取字节数，默认 4096，最大 65536"},
			},
			Required: []string{"action"},
		},
		Execute: executeHand,
	})
}

type handEnvironment struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
	WorkDir  string `json:"work_dir"`
}

type handSecretSummary struct {
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Description    string `json:"description"`
	RequireConfirm bool   `json:"require_confirm"`
}

func availableHandSecrets(vaultSvc *vault.Service, peer *hub.Peer) []handSecretSummary {
	if vaultSvc == nil || peer == nil || peer.ID == "" || peer.PrincipalID == "" {
		return nil
	}
	metas, err := vaultSvc.ListForHand(peer.ID, peer.PrincipalID)
	if err != nil || len(metas) == 0 {
		return nil
	}
	out := make([]handSecretSummary, 0, len(metas))
	for _, meta := range metas {
		out = append(out, handSecretSummary{
			Name:           meta.Name,
			Kind:           meta.Kind,
			Description:    meta.Description,
			RequireConfirm: meta.RequireConfirm,
		})
	}
	return out
}

func peerEnvironment(peer *hub.Peer) handEnvironment {
	if peer.Info == nil {
		return handEnvironment{}
	}
	return handEnvironment{OS: peer.Info.OS, Arch: peer.Info.Arch, Hostname: peer.Info.Hostname, WorkDir: peer.Info.WorkDir}
}

func executeHand(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var params struct {
		Action string `json:"action"`
		HandID string `json:"hand_id"`
		Tool   string `json:"tool"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("参数解析失败: %v", err)}
	}
	switch params.Action {
	case "task_list":
		return getHandTask(ctx, args)
	case "task_log":
		return readHandTaskLog(ctx, args)
	case "task_cancel":
		return cancelHandTask(ctx, args)
	case "list", "info", "select", "tool_schema":
	default:
		return &executor.ToolResult{Error: "未知的 hand action"}
	}

	bridge := RemoteBridgeFromContext(ctx)
	if bridge == nil {
		return &executor.ToolResult{Error: "远程执行系统未初始化"}
	}
	var active string
	if bridge.ActiveHand != nil {
		active = bridge.ActiveHand()
	}
	if params.Action == "select" && params.HandID == "" {
		var secrets []handSecretSummary
		if active != "" && bridge.Hub != nil {
			secrets = availableHandSecrets(bridge.Vault, bridge.Hub.PeerByType(hub.PeerHand, active))
		}
		result := jsonToolResult(struct {
			ActiveHand       string              `json:"active_hand"`
			AvailableSecrets []handSecretSummary `json:"available_secrets,omitempty"`
		}{active, secrets})
		result.CompactFacts = []executor.CompactFact{{Kind: "hand", HandID: active}}
		return result
	}
	if bridge.Hub == nil {
		return &executor.ToolResult{Error: "远程执行系统未初始化"}
	}
	if params.Action == "list" {
		return listOnlineHands(bridge.Hub, active)
	}
	if params.HandID == "" {
		params.HandID = active
	}
	if params.HandID == "" {
		return &executor.ToolResult{Error: `请指定 hand_id，或调用 hand(action="select") 设置默认 Hand`}
	}
	if params.Action == "tool_schema" && params.Tool == "" {
		return &executor.ToolResult{Error: "tool_schema 需要指定 tool"}
	}
	peer := bridge.Hub.PeerByType(hub.PeerHand, params.HandID)
	if peer == nil {
		return &executor.ToolResult{Error: fmt.Sprintf("Hand %q 不在线或不存在", params.HandID)}
	}
	if bridge.Authority == nil {
		return &executor.ToolResult{Error: "远程执行系统未初始化"}
	}
	query, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if params.Action == "tool_schema" {
		_, tool, err := bridge.Authority.BindDeviceTool(query, peer, params.Tool)
		if err != nil {
			return deviceCallFailure(err)
		}
		if tool == nil {
			return &executor.ToolResult{Error: fmt.Sprintf("Hand %q 未公开工具 %q", params.HandID, params.Tool)}
		}
		result := jsonToolResult(tool)
		result.CompactFacts = []executor.CompactFact{{Kind: "hand_info", HandID: params.HandID, ToolNames: []string{tool.Name}}}
		return result
	}

	info, err := bridge.Authority.GetHandInfo(query, params.HandID)
	if bridge.Hub.PeerByType(hub.PeerHand, params.HandID) != peer {
		return &executor.ToolResult{Error: fmt.Sprintf("Hand %q 已断开或更换连接", params.HandID)}
	}
	if params.Action == "select" {
		if bridge.SetActiveHand == nil {
			return &executor.ToolResult{Error: "无法设置默认 Hand"}
		}
		if err := bridge.SetActiveHand(params.HandID); err != nil {
			return &executor.ToolResult{Error: fmt.Sprintf("设置默认 Hand 失败: %v", err)}
		}
		custom := CustomHandToolNames(info.Tools)
		result := jsonToolResult(struct {
			handEnvironment
			ActiveHand       string              `json:"active_hand"`
			Status           string              `json:"status"`
			CustomTools      []string            `json:"custom_tools"`
			AvailableSecrets []handSecretSummary `json:"available_secrets,omitempty"`
		}{peerEnvironment(peer), params.HandID, "online", custom, availableHandSecrets(bridge.Vault, peer)})
		result.CompactFacts = []executor.CompactFact{{Kind: "hand", HandID: params.HandID, Status: "online", ToolNames: custom}}
		return result
	}
	if err != nil {
		return deviceCallFailure(err)
	}

	type toolSummary struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	tools := make([]toolSummary, 0, len(info.Tools))
	names := make([]string, 0, len(info.Tools))
	for _, tool := range info.Tools {
		tools = append(tools, toolSummary{tool.Name, tool.Description})
		names = append(names, tool.Name)
	}
	environment := peerEnvironment(peer)
	environment.OS, environment.Hostname, environment.WorkDir = info.OS, info.Host, info.WorkDir
	result := jsonToolResult(struct {
		handEnvironment
		ID               string              `json:"id"`
		Tools            []toolSummary       `json:"tools"`
		AvailableSecrets []handSecretSummary `json:"available_secrets,omitempty"`
	}{environment, params.HandID, tools, availableHandSecrets(bridge.Vault, peer)})
	result.CompactFacts = []executor.CompactFact{{Kind: "hand_info", HandID: params.HandID, Status: "online", ToolNames: names}}
	return result
}

func listOnlineHands(deviceHub *hub.Hub, active string) *executor.ToolResult {
	type handEntry struct {
		handEnvironment
		ID     string `json:"id"`
		Active bool   `json:"active"`
	}
	peers := deviceHub.PeersByType(hub.PeerHand)
	sort.Slice(peers, func(i, j int) bool { return peers[i].ID < peers[j].ID })
	hands := make([]handEntry, 0, len(peers))
	facts := make([]executor.CompactFact, 0, len(peers))
	for _, peer := range peers {
		hands = append(hands, handEntry{peerEnvironment(peer), peer.ID, peer.ID == active})
		facts = append(facts, executor.CompactFact{Kind: "hand", HandID: peer.ID, Status: "online"})
	}
	result := jsonToolResult(map[string]any{"hands": hands})
	result.CompactFacts = facts
	return result
}

// CustomHandToolNames 返回 Hand 公布的非标准工具名称，按名称排序。
func CustomHandToolNames(tools []protocol.ToolInfo) []string {
	names := make([]string, 0)
	for _, tool := range tools {
		switch tool.Name {
		case "exec_command", "exec_ps", "exec_cmd", "write_stdin", "read_file", "edit_file", "write_file", "grep", "list_files":
		default:
			names = append(names, tool.Name)
		}
	}
	sort.Strings(names)
	return names
}
