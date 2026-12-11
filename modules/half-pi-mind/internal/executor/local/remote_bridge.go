package local

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

const maxTrackedExecSessions = 256

// RemoteBridge 提供远程 Hand 工具所需的核心依赖。
type RemoteBridge struct {
	Hub           *hub.Hub
	Authority     *remoteexec.Authority
	Runs          *remoteexec.Registry
	Tasks         *remoteexec.TaskService
	Vault         *vault.Service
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
	execSessions   map[string]execSessionEntry
}

type execSessionEntry struct {
	peer        *hub.Peer
	principalID string
	connSession string
	redactor    *security.SecretRedactor
}

func (e execSessionEntry) belongsTo(peer *hub.Peer) bool {
	return peer != nil && peer == e.peer && peer.PrincipalID == e.principalID && peer.SessionID() == e.connSession
}

func (b *RemoteBridge) recordExecSession(sessionID string, peer *hub.Peer, redactor *security.SecretRedactor) error {
	if sessionID == "" || peer == nil || peer.PrincipalID == "" || peer.SessionID() == "" {
		return fmt.Errorf("exec session 缺少已认证的 Hand 连接归属")
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	if _, exists := b.execSessions[sessionID]; exists {
		return fmt.Errorf("exec session %q 已绑定，拒绝覆盖", sessionID)
	}
	if len(b.execSessions) >= maxTrackedExecSessions {
		for id, entry := range b.execSessions {
			if !entry.belongsTo(b.Hub.PeerByType(hub.PeerHand, entry.peer.ID)) {
				delete(b.execSessions, id)
			}
		}
		if len(b.execSessions) >= maxTrackedExecSessions {
			return fmt.Errorf("exec session 归属记录达到上限 %d", maxTrackedExecSessions)
		}
	}
	if b.execSessions == nil {
		b.execSessions = make(map[string]execSessionEntry)
	}
	b.execSessions[sessionID] = execSessionEntry{
		peer: peer, principalID: peer.PrincipalID, connSession: peer.SessionID(), redactor: redactor,
	}
	return nil
}

func (b *RemoteBridge) applyExecSessionResult(tool, requestedID string, peer *hub.Peer, redactor *security.SecretRedactor, result *protocol.RPCResult) error {
	if result == nil || result.ExecSession == nil {
		return nil
	}
	session := result.ExecSession
	switch tool {
	case "exec_command":
		if result.Success && !session.Exited {
			return b.recordExecSession(session.ID, peer, redactor)
		}
	case "write_stdin":
		if session.Exited && session.ID == requestedID {
			b.confirmExecSessionExit(requestedID, peer)
		}
	}
	return nil
}

// ResolveExecSession 校验远程 exec 会话的目标 Hand 和原始连接。
func (b *RemoteBridge) ResolveExecSession(sessionID, requestedHandID string) (string, *hub.Peer, bool, error) {
	entry, err := b.resolveExecSession(sessionID, requestedHandID)
	if entry.peer == nil {
		return "", nil, false, err
	}
	return entry.peer.ID, entry.peer, true, nil
}

func (b *RemoteBridge) resolveExecSession(sessionID, requestedHandID string) (execSessionEntry, error) {
	if b == nil || sessionID == "" {
		return execSessionEntry{}, nil
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	entry, ok := b.execSessions[sessionID]
	if !ok {
		return execSessionEntry{}, nil
	}
	handID := entry.peer.ID
	if requestedHandID != "" && requestedHandID != handID {
		return execSessionEntry{}, fmt.Errorf("exec session %q 绑定在 Hand %q，不能路由到 %q", sessionID, handID, requestedHandID)
	}
	if b.Hub == nil || !entry.belongsTo(b.Hub.PeerByType(hub.PeerHand, handID)) {
		// 保留原归属以拒绝替换连接，及时释放已断开连接持有的脱敏器。
		entry.redactor = nil
		b.execSessions[sessionID] = entry
		return execSessionEntry{}, fmt.Errorf("exec session %q 所属 Hand %q 连接已变化或已断开，已拒绝发送输入", sessionID, handID)
	}
	return entry, nil
}

// LookupExecSession 查询有效的远程 exec 会话所绑定的 Hand ID。
func (b *RemoteBridge) LookupExecSession(sessionID string) (string, bool) {
	owner, _, bound, _ := b.ResolveExecSession(sessionID, "")
	return owner, bound
}

func (b *RemoteBridge) confirmExecSessionExit(sessionID string, peer *hub.Peer) {
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	if entry, exists := b.execSessions[sessionID]; exists && entry.belongsTo(peer) {
		delete(b.execSessions, sessionID)
	}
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
