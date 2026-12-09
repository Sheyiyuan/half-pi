package local

import (
	"context"
	"encoding/json"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

// RemoteBridge 提供远程 Hand 工具所需的核心依赖。
type RemoteBridge struct {
	Hub           *hub.Hub
	Authority     *remoteexec.Authority
	Runs          *remoteexec.Registry
	Tasks         *remoteexec.TaskService
	ActiveHand    func() string
	SessionID     func() string
	Mode          func() string
	SetActiveHand func(string) error
	// FindLocalTool 从当前会话目录查找可用于校验和投影的工具定义。
	FindLocalTool func(string) (executor.Tool, bool)
	// FileGuard 绑定当前会话的文件观测和远程写入守卫。
	FileGuard interface {
		PrepareFileWriteGuard(string, string, json.RawMessage) (json.RawMessage, error)
		FileObservationRecorder() func(string, string, executor.FileObservation)
	}
	// PrepareRemote 让真实远程工具在创建 RemoteRun 前进入 Mind ToolRuntime。
	PrepareRemote func(context.Context, executor.Invocation, executor.Tool, executor.ExternalDigestFunc) (*executor.PreparedExternal, executor.Result)
}

type remoteBridgeKey struct{}

// WithRemoteBridge 将当前执行器的远程依赖绑定到上下文。
func WithRemoteBridge(ctx context.Context, bridge *RemoteBridge) context.Context {
	return context.WithValue(ctx, remoteBridgeKey{}, bridge)
}

// RemoteBridgeFromContext 返回当前调用绑定的远程执行桥。
func RemoteBridgeFromContext(ctx context.Context) *RemoteBridge {
	bridge, _ := ctx.Value(remoteBridgeKey{}).(*RemoteBridge)
	return bridge
}
