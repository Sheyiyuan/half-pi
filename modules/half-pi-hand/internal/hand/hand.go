// Package hand Hand 远程执行节点：接收 Mind 的 RPC 请求，执行工具并返回结果。
package hand

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/taskmanager"
)

// Connection 提供 Hand 已认证连接的消息读写及生命周期。
type Connection interface {
	Read() (protocol.Envelope, error)
	Send(protocol.Envelope) error
	Close() error
	LocalID() string
}

// Hand 远程执行节点，接收 Mind 派发的工具执行请求。
type Hand struct {
	conn        Connection
	cfg         *config.Config
	send        func(string, any) error
	taskManager *taskmanager.Manager
	lifecycle   *corelifecycle.LifecycleRegistry
	catalog     *executor.Catalog
	sessions    *tools.SessionManager

	tasksMu sync.Mutex
	tasks   map[string]*task

	sandboxMu   sync.Mutex
	sandboxInit bool
	sandbox     sandbox.Runner
	sandboxErr  error
}

// New 创建 Hand 实例。
func New(conn Connection, cfg *config.Config) *Hand {
	return NewWithTaskManager(conn, cfg, nil)
}

// NewWithTaskManager 创建共享进程级后台任务管理器的 Hand 实例。
func NewWithTaskManager(conn Connection, cfg *config.Config, manager *taskmanager.Manager) *Hand {
	return &Hand{
		conn: conn, cfg: cfg, taskManager: manager, lifecycle: corelifecycle.NewRegistry(),
		catalog: executor.DefaultCatalog(), tasks: make(map[string]*task),
		sessions: tools.NewSessionManager(tools.SessionManagerConfig{}),
	}
}

// SetSandbox 绑定 Hand 启动时探测完成的 OS 沙箱运行器。
func (h *Hand) SetSandbox(runner sandbox.Runner) {
	h.sandboxMu.Lock()
	h.sandbox = runner
	h.sandboxErr = nil
	h.sandboxInit = true
	h.sandboxMu.Unlock()
}

func (h *Hand) resolveSandbox(ctx context.Context) (sandbox.Runner, error) {
	h.sandboxMu.Lock()
	if h.sandboxInit {
		runner, err := h.sandbox, h.sandboxErr
		h.sandboxMu.Unlock()
		return runner, err
	}
	h.sandboxMu.Unlock()

	if h.cfg == nil {
		return nil, nil
	}
	var runner sandbox.Runner
	sb, err := InitSandbox(ctx, h.cfg)
	if err == nil {
		runner = sb
	}
	h.sandboxMu.Lock()
	if !h.sandboxInit {
		h.sandbox = runner
		h.sandboxErr = err
		h.sandboxInit = true
	}
	runner, err = h.sandbox, h.sandboxErr
	h.sandboxMu.Unlock()
	return runner, err
}

func (h *Hand) escalationAllowed() bool {
	if h.cfg == nil {
		return true
	}
	return h.cfg.Hand.Sandbox.EscalateAllowed()
}

// toolCatalog 返回本节点解析工具所用的目录。
// 目录只描述本节点存在哪些工具；allow/deny 权限过滤始终由 Hand Authorizer 负责。
func (h *Hand) toolCatalog() *executor.Catalog {
	if h.catalog == nil {
		return executor.DefaultCatalog()
	}
	return h.catalog
}

// Serve 启动消息读取循环，阻塞直到连接断开或 ctx 取消。
func (h *Hand) Serve(ctx context.Context) error {
	runCtx, cancelRuns := context.WithCancel(ctx)
	defer h.closeLifecycle()
	defer h.closeSessions()
	defer cancelRuns()
	h.startMonitors(runCtx)

	stopClosing := context.AfterFunc(ctx, func() { _ = h.conn.Close() })
	defer stopClosing()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		env, err := h.conn.Read()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read: %w", err)
		}

		switch env.Type {
		case protocol.TypeRPC:
			go h.handleRPC(runCtx, env)
		case protocol.TypeRPCCancel:
			go h.handleRPCCancel(env)
		case protocol.TypeTaskStatusReq:
			go h.handleTaskStatus(env)
		case protocol.TypeTaskLogReq:
			go h.handleTaskLog(env)
		case protocol.TypeTaskResultReq:
			go h.handleTaskResult(env)
		case protocol.TypeTaskCancel:
			go h.handleTaskCancel(env)
		case protocol.TypeHandInfoReq:
			go h.handleHandInfoReq(env)
		case protocol.TypeError:
			msg, _ := protocol.DecodePayload[protocol.ErrorMsg](&env)
			fmt.Fprintf(os.Stderr, "server error [%s]: %s\n", msg.Code, msg.Message)
		default:
			fmt.Fprintf(os.Stderr, "unhandled message type: %s\n", env.Type)
		}
	}
}

// Close 关闭 Hand 连接并终止本节点的交互执行会话。
func (h *Hand) Close() error {
	h.closeSessions()
	if h.conn != nil {
		return h.conn.Close()
	}
	return nil
}

func (h *Hand) closeSessions() {
	if h.sessions != nil {
		h.sessions.Close()
	}
}

func (h *Hand) closeLifecycle() {
	if h.lifecycle == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = h.lifecycle.CloseObservers(ctx)
}

// maxOutputSize 返回输出截断上限。
func (h *Hand) maxOutputSize() int64 {
	if h.cfg == nil {
		return 1 << 20
	}
	size := h.cfg.Hand.Limits.MaxOutputSize
	if size <= 0 {
		return 1 << 20
	}
	return size
}

func (h *Hand) maxProgressSize() int64 {
	return min(h.maxOutputSize(), int64(protocol.MaxRPCProgressBytes))
}

func (h *Hand) sendRPCReply(runID string, success bool, output, errMsg string, truncated bool, blocks []protocol.ToolResultBlock, progressDigest string, session *protocol.ExecSessionResult) error {
	reply := protocol.RPCResult{
		RunID:          runID,
		Success:        success,
		Output:         output,
		Error:          errMsg,
		Truncated:      truncated,
		Blocks:         blocks,
		ProgressDigest: progressDigest,
		ExecSession:    session,
	}
	return h.sendRPCMessage(protocol.TypeRPCResult, reply)
}

func (h *Hand) sendRPCMessage(typ string, payload any) error {
	if h.send != nil {
		return h.send(typ, payload)
	}
	env, err := protocol.NewEnvelope("", typ, payload)
	if err != nil {
		return fmt.Errorf("create %s: %w", typ, err)
	}
	if err := h.conn.Send(*env); err != nil {
		return fmt.Errorf("send %s: %w", typ, err)
	}
	return nil
}

func truncateBytes(s string, max int64) (string, bool) {
	if int64(len(s)) <= max {
		return s, false
	}
	end := int(max)
	for end > 0 && !utf8.ValidString(s[:end]) {
		end--
	}
	return s[:end] + "\n…(truncated)", true
}
