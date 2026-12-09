package local

import (
	"context"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func bindLegacyCommand(ctx context.Context, authority *remoteexec.Authority, peer *hub.Peer, args map[string]any) (string, remoteexec.DeviceToolBinding, *protocol.ToolInfo, error) {
	var empty remoteexec.DeviceToolBinding
	if peer.Info == nil || peer.Info.OS != "windows" {
		return "", empty, nil, nil
	}
	name := "exec_ps"
	shell, specified := args["shell"]
	switch shell {
	case "", "powershell":
	case nil:
		if specified {
			return "", empty, nil, fmt.Errorf("shell 参数必须是字符串")
		}
	case "cmd":
		name = "exec_cmd"
	default:
		return "", empty, nil, fmt.Errorf("旧版 Windows Hand 仅支持 powershell 和 cmd")
	}
	binding, advertised, err := authority.BindDeviceTool(ctx, peer, name)
	if err == nil && advertised == nil && (!specified || shell == "") {
		name = "exec_cmd"
		binding, advertised, err = authority.BindDeviceTool(ctx, peer, name)
	}
	if err != nil {
		return "", empty, nil, fmt.Errorf("绑定旧版 Windows 工具 %s: %w", name, err)
	}
	if advertised == nil {
		return "", empty, nil, fmt.Errorf("目标 Windows Hand 未提供 %s", name)
	}
	properties, _ := advertised.Parameters["properties"].(map[string]any)
	if _, supplied := args["cwd"]; supplied {
		if _, supported := properties["cwd"]; !supported {
			return "", empty, nil, fmt.Errorf("目标 Windows Hand 的 %s 不支持 cwd", name)
		}
	}
	return name, binding, advertised, nil
}
