package local

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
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
	execSessionSeq []string
}

type execSessionEntry struct {
	handID      string
	peer        *hub.Peer
	principalID string
	connSession string
	stale       bool
}

// RecordExecSession 记录运行中 exec_command PTY/进程会话与目标 Hand 的归属映射。
func (b *RemoteBridge) RecordExecSession(sessionID, handID string) {
	if b == nil || sessionID == "" || handID == "" {
		return
	}
	b.recordExecSession(sessionID, execSessionEntry{handID: handID})
}

// RecordExecSessionForPeer 记录运行中 exec_command 会话与精确 Hand 连接实例的归属映射。
func (b *RemoteBridge) RecordExecSessionForPeer(sessionID string, peer *hub.Peer) {
	if b == nil || sessionID == "" || peer == nil || peer.ID == "" {
		return
	}
	b.recordExecSession(sessionID, execSessionEntry{
		handID:      peer.ID,
		peer:        peer,
		principalID: peer.PrincipalID,
		connSession: peer.SessionID(),
	})
}

func (b *RemoteBridge) recordExecSession(sessionID string, entry execSessionEntry) {
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	if b.execSessions == nil {
		b.execSessions = make(map[string]execSessionEntry)
	}
	if _, exists := b.execSessions[sessionID]; !exists {
		for len(b.execSessionSeq) >= maxTrackedExecSessions {
			evict := b.execSessionSeq[0]
			b.execSessionSeq = b.execSessionSeq[1:]
			delete(b.execSessions, evict)
		}
		b.execSessionSeq = append(b.execSessionSeq, sessionID)
	}
	b.execSessions[sessionID] = entry
}

// ResolveExecSession 校验并解析 exec_command 会话归属的目标 Hand 与连接实例。
// 当显式指定的 hand_id 与会话归属冲突，或原连接已断开/替换时返回错误并拒绝转发输入。
func (b *RemoteBridge) ResolveExecSession(sessionID, requestedHandID string) (string, *hub.Peer, bool, error) {
	if b == nil || sessionID == "" {
		return "", nil, false, nil
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	entry, ok := b.execSessions[sessionID]
	if !ok {
		return "", nil, false, nil
	}
	if requestedHandID != "" && requestedHandID != entry.handID {
		return "", nil, true, fmt.Errorf("exec session %q 绑定在 Hand %q，不能路由到 %q", sessionID, entry.handID, requestedHandID)
	}
	if entry.stale {
		return "", nil, true, fmt.Errorf("exec session %q 所属 Hand %q 连接已失效，已拒绝发送输入", sessionID, entry.handID)
	}
	if entry.peer != nil {
		var live *hub.Peer
		if b.Hub != nil {
			live = b.Hub.PeerByType(hub.PeerHand, entry.handID)
		}
		if live == nil || live != entry.peer || live.PrincipalID != entry.principalID || live.SessionID() != entry.connSession {
			entry.stale = true
			entry.peer = nil
			b.execSessions[sessionID] = entry
			return "", nil, true, fmt.Errorf("exec session %q 所属 Hand %q 连接已变化或已断开，已拒绝发送输入", sessionID, entry.handID)
		}
		return entry.handID, live, true, nil
	}
	return entry.handID, nil, true, nil
}

// InvalidateExecSessionsForPeer 将绑定到指定连接实例的 exec 会话全部标记为失效。
func (b *RemoteBridge) InvalidateExecSessionsForPeer(peer *hub.Peer) {
	if b == nil || peer == nil {
		return
	}
	b.execSessionsMu.Lock()
	defer b.execSessionsMu.Unlock()
	for sid, entry := range b.execSessions {
		if entry.peer == peer {
			entry.stale = true
			entry.peer = nil
			b.execSessions[sid] = entry
		}
	}
}

// LookupExecSession 查询 exec_command 会话 ID 对应的目标 Hand ID。
func (b *RemoteBridge) LookupExecSession(sessionID string) (string, bool) {
	owner, _, bound, err := b.ResolveExecSession(sessionID, "")
	if err != nil || !bound {
		return "", false
	}
	return owner, true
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
