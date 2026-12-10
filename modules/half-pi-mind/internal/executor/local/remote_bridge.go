package local

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

const maxTrackedExecSessions = 256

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

	execSessionsMu sync.Mutex
	execSessions   map[string]string
	execSessionSeq []string
}

// RecordExecSession 记录运行中 exec_command PTY/进程会话与目标 Hand 的归属映射。
func (b *RemoteBridge) RecordExecSession(sessionID, handID string) {
	if b == nil || sessionID == "" || handID == "" {
		return
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	if b.execSessions == nil {
		b.execSessions = make(map[string]string)
	}
	if _, exists := b.execSessions[sessionID]; !exists {
		for len(b.execSessionSeq) >= maxTrackedExecSessions {
			evict := b.execSessionSeq[0]
			b.execSessionSeq = b.execSessionSeq[1:]
			delete(b.execSessions, evict)
		}
		b.execSessionSeq = append(b.execSessionSeq, sessionID)
	}
	b.execSessions[sessionID] = handID
}

// LookupExecSession 查询 exec_command 会话 ID 对应的目标 Hand ID。
func (b *RemoteBridge) LookupExecSession(sessionID string) (string, bool) {
	if b == nil || sessionID == "" {
		return "", false
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	handID, ok := b.execSessions[sessionID]
	return handID, ok
}

// ForgetExecSession 在会话退出或失效后移除其归属映射。
func (b *RemoteBridge) ForgetExecSession(sessionID string) {
	if b == nil || sessionID == "" {
		return
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	if _, exists := b.execSessions[sessionID]; !exists {
		return
	}
	delete(b.execSessions, sessionID)
	for i, id := range b.execSessionSeq {
		if id == sessionID {
			b.execSessionSeq = append(b.execSessionSeq[:i], b.execSessionSeq[i+1:]...)
			break
		}
	}
}

// extractRunningExecSessionID 从 exec_command 输出头解析运行中的 session_id。
func extractRunningExecSessionID(output string) string {
	const marker = "[session_id="
	idx := strings.Index(output, marker)
	if idx < 0 {
		return ""
	}
	rest := output[idx+len(marker):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return ""
	}
	header := rest[:end]
	if !strings.Contains(header, " running=true") {
		return ""
	}
	sid, _, _ := strings.Cut(header, " ")
	return strings.TrimSpace(sid)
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
