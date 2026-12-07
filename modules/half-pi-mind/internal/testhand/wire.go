// Package testhand 为进程内集成测试提供模拟 Hand 的加密协议辅助函数。
package testhand

import (
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

// Workspace 是本包模拟 Hand 在注册与动态查询中共同报告的路径。
const Workspace = "/workspace"

// ReadOperation 应答动态能力查询，直到 Mind 发来执行或其他业务消息。
func ReadOperation(hand *wss.SessionConn, tools ...string) (protocol.Envelope, error) {
	definitions := make([]protocol.ToolInfo, 0, len(tools))
	for _, name := range tools {
		if tool, ok := executor.FindTool(name); ok {
			definitions = append(definitions, protocol.ToolInfo{Name: name, Description: tool.Description, Parameters: tool.SchemaParameters()})
		}
	}
	for {
		env, err := hand.Read()
		if err != nil || env.Type != protocol.TypeHandInfoReq {
			return env, err
		}
		query, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
		if err != nil {
			return protocol.Envelope{}, err
		}
		if err := hand.SendPayload(env.MsgID, protocol.TypeHandInfoResp, protocol.HandInfoResp{
			ID: query.ID, OS: "linux", Host: "test", WorkDir: Workspace, Tools: definitions,
		}); err != nil {
			return protocol.Envelope{}, err
		}
	}
}
