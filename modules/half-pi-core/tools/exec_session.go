package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// PTYStarter 为 cmd 启动独立伪终端，返回可关闭以解除读写阻塞的主端和并发安全的进程树终止函数。
// 实现负责配置子进程的标准输入输出，成功后由 SessionManager 调用 cmd.Wait。
type PTYStarter func(cmd *exec.Cmd) (terminal io.ReadWriteCloser, terminate func(), err error)

// SessionManagerConfig 配置节点的会话容量、空闲回收和输出保留上限。
type SessionManagerConfig struct {
	MaxSessions    int
	IdleTimeout    time.Duration
	MaxBufferBytes int
	PTYStarter     PTYStarter
}

// ExecSessionRequest 描述待启动的单个命令进程。
type ExecSessionRequest struct {
	Command         string
	CWD             string
	Shell           string
	TTY             bool
	YieldTime       time.Duration
	SandboxEscalate bool
	Justification   string
}

// ExecSessionResult 包含当前状态和本次读取的增量输出。
type ExecSessionResult struct {
	SessionID string        `json:"session_id,omitempty"`
	Running   bool          `json:"running"`
	ExitCode  *int          `json:"exit_code,omitempty"`
	Duration  time.Duration `json:"-"`
	Output    string        `json:"output"`
	Truncated bool          `json:"truncated,omitempty"`
}

// SessionManager 管理节点上的有界进程会话表。
type SessionManager struct {
	cfg      SessionManagerConfig
	launchMu sync.Mutex
	mu       sync.Mutex
	entries  map[string]*execSession
	stop     chan struct{}
	reaped   chan struct{}
	workers  sync.WaitGroup
}

type execSession struct {
	id        string
	started   time.Time
	lastUsed  time.Time // 由 SessionManager.mu 保护。
	users     int
	cmd       *exec.Cmd
	tty       bool
	pollOnly  bool
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	stderr    io.ReadCloser
	terminate func()
	cleanup   func()
	redactor  *security.SecretRedactor
	killOnce  sync.Once
	closeOnce sync.Once
	removed   chan struct{}
	done      chan struct{}
	poll      chan struct{}
	input     chan sessionInput

	mu            sync.Mutex
	changed       chan struct{}
	finished      time.Time
	exitCode      int
	waitErr       error
	exitDelivered bool
	output        sessionOutput
	progress      *sessionProgress
}

type sessionInput struct {
	chars string
	done  chan error
}

type sessionManagerContextKey struct{}

var defaultSessionManager = sync.OnceValue(func() *SessionManager {
	return NewSessionManager(SessionManagerConfig{})
})

var errSessionRemoved = errors.New("执行会话已关闭或被回收")

// NewSessionManager 创建会话管理器，首次启动进程时启用空闲回收。
func NewSessionManager(cfg SessionManagerConfig) *SessionManager {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 32
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 15 * time.Minute
	}
	if cfg.MaxBufferBytes <= 0 {
		cfg.MaxBufferBytes = 256 << 10
	}
	m := &SessionManager{
		cfg: cfg, entries: make(map[string]*execSession),
		stop: make(chan struct{}),
	}
	return m
}

// WithSessionManager 为工具调用绑定节点或会话所拥有的进程表。
func WithSessionManager(ctx context.Context, mgr *SessionManager) context.Context {
	return context.WithValue(ctx, sessionManagerContextKey{}, mgr)
}

// SessionManagerFromContext 返回已绑定的进程表，缺省时使用进程级实例。
func SessionManagerFromContext(ctx context.Context) *SessionManager {
	if ctx != nil {
		if mgr, _ := ctx.Value(sessionManagerContextKey{}).(*SessionManager); mgr != nil {
			return mgr
		}
	}
	return defaultSessionManager()
}

func clampExecYieldTime(value, fallback time.Duration) time.Duration {
	if value == 0 {
		value = fallback
	}
	return min(max(value, 250*time.Millisecond), 30*time.Second)
}

// Start 启动进程并等待退出或让出会话；让出后的进程由管理器持有。
func (m *SessionManager) Start(ctx context.Context, req ExecSessionRequest) (ExecSessionResult, error) {
	if secrets := takeTransientSecrets(ctx); len(secrets) > 0 {
		zeroTransientSecrets(secrets)
		return ExecSessionResult{}, fmt.Errorf("transient secrets require authorized exec_command mappings")
	}
	p := commandArgs{
		Command:         req.Command,
		CWD:             req.CWD,
		Shell:           req.Shell,
		TTY:             req.TTY,
		SandboxEscalate: req.SandboxEscalate,
		Justification:   req.Justification,
	}
	if err := validateCommandArgs(&p, ""); err != nil {
		return ExecSessionResult{}, err
	}
	return m.startCommand(ctx, p, req.YieldTime, nil)
}

func (m *SessionManager) startCommand(ctx context.Context, p commandArgs, yieldTime time.Duration, secrets []TransientSecret) (ExecSessionResult, error) {
	s, err := m.launch(ctx, p, secrets)
	if err != nil {
		return ExecSessionResult{}, err
	}
	defer m.release(s)
	defer s.clearProgress()
	timer := time.NewTimer(clampExecYieldTime(yieldTime, 10*time.Second))
	defer timer.Stop()

	select {
	case <-s.done:
	case <-s.removed:
		return ExecSessionResult{}, errSessionRemoved
	case <-ctx.Done():
	case <-timer.C:
	}
	if err := ctx.Err(); err != nil {
		m.mu.Lock()
		m.removeLocked(s)
		m.mu.Unlock()
		s.kill()
		<-s.done
		return ExecSessionResult{}, err
	}
	return s.snapshot(0, executor.FinalOutputLimit(ctx), true)
}

func (m *SessionManager) launch(ctx context.Context, p commandArgs, secrets []TransientSecret) (*execSession, error) {
	if p.SandboxEscalate {
		return nil, errSandboxEscalationSession
	}
	prepared, err := prepareExecSecrets(secrets)
	if err != nil {
		return nil, err
	}
	cleanupPrepared := true
	defer func() {
		if cleanupPrepared && prepared != nil {
			prepared.Cleanup()
		}
	}()

	m.launchMu.Lock()
	defer m.launchMu.Unlock()

	m.mu.Lock()
	if err := m.launchError(ctx); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	removed := m.reapLocked(time.Now(), len(m.entries) >= m.cfg.MaxSessions)
	if len(m.entries) >= m.cfg.MaxSessions {
		var oldest *execSession
		for _, entry := range m.entries {
			if oldest == nil || entry.lastUsed.Before(oldest.lastUsed) {
				oldest = entry
			}
		}
		m.removeLocked(oldest)
		removed = append(removed, oldest)
	}
	m.mu.Unlock()

	for _, s := range removed {
		s.kill()
	}
	for _, s := range removed {
		select {
		case <-s.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.launchError(ctx); err != nil {
		return nil, err
	}
	var id string
	for id == "" || m.entries[id] != nil {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, fmt.Errorf("生成执行会话 ID: %w", err)
		}
		id = hex.EncodeToString(raw[:])
	}

	cmd := platformCommand(p.Shell, shellFlag(p.Shell), p.Command)
	cmd.Dir = p.CWD
	var extraRO []string
	var redactor *security.SecretRedactor
	var cleanup func()
	if prepared != nil {
		prepared.applyEnv(cmd)
		extraRO = prepared.extraReadOnly
		redactor = prepared.redactor
		cleanup = prepared.Cleanup
	}
	cmd, err = wrapExecCommand(ctx, cmd, p.SandboxEscalate, extraRO...)
	if err != nil {
		return nil, fmt.Errorf("准备沙箱命令: %w", err)
	}
	now := time.Now()
	s := &execSession{
		id: id, cmd: cmd, tty: p.TTY, pollOnly: len(secrets) > 0, started: now, lastUsed: now, users: 1,
		cleanup: cleanup, redactor: redactor,
		removed: make(chan struct{}), done: make(chan struct{}), changed: make(chan struct{}),
		poll:     make(chan struct{}, 1),
		output:   sessionOutput{limit: m.cfg.MaxBufferBytes},
		progress: &sessionProgress{ctx: ctx},
	}
	if !s.pollOnly {
		s.input = make(chan sessionInput)
	}
	s.poll <- struct{}{}
	if err := s.start(m.cfg.PTYStarter); err != nil {
		return nil, fmt.Errorf("启动执行会话: %w", err)
	}
	cleanupPrepared = false
	m.entries[id] = s
	if m.reaped == nil {
		m.reaped = make(chan struct{})
		go m.reapLoop(m.reaped)
	}
	m.workers.Go(s.run)
	return s, nil
}

func (m *SessionManager) launchError(ctx context.Context) error {
	select {
	case <-m.stop:
		return errSessionRemoved
	default:
		return ctx.Err()
	}
}

// WriteStdin 写入可选输入并等待输出或退出；空输入只读取输出。
func (m *SessionManager) WriteStdin(ctx context.Context, sessionID, chars string, yieldTime time.Duration, maxOutputBytes int) (ExecSessionResult, error) {
	m.mu.Lock()
	s := m.entries[sessionID]
	if s != nil {
		s.users++
		s.lastUsed = time.Now()
	}
	m.mu.Unlock()
	if s == nil {
		return ExecSessionResult{}, fmt.Errorf("执行会话不存在或已被回收")
	}
	defer m.release(s)
	if chars != "" && s.pollOnly {
		return ExecSessionResult{}, fmt.Errorf("密钥执行会话仅支持轮询，stdin 已关闭")
	}

	yieldTime = clampExecYieldTime(yieldTime, 5*time.Second)
	timer := time.NewTimer(yieldTime)
	defer timer.Stop()
	select {
	case <-s.poll:
		defer func() { s.poll <- struct{}{} }()
	case <-s.removed:
		return ExecSessionResult{}, errSessionRemoved
	case <-ctx.Done():
		return ExecSessionResult{}, ctx.Err()
	case <-timer.C:
		return ExecSessionResult{}, fmt.Errorf("执行会话正在处理另一条请求")
	}

	s.mu.Lock()
	s.progress = &sessionProgress{ctx: ctx}
	finished := !s.finished.IsZero()
	s.mu.Unlock()
	defer s.clearProgress()

	if chars != "" && !finished {
		if err := s.sendInput(ctx, chars, timer.C); err != nil {
			if errors.Is(err, errSessionInputPending) {
				return s.snapshot(outputByteLimit(maxOutputBytes), 0, false)
			}
			if ctx.Err() != nil || !s.exited() {
				return ExecSessionResult{}, err
			}
		}
	}

	s.mu.Lock()
	changed, available := s.changed, s.output.available()
	s.mu.Unlock()
	if !available {
		select {
		case <-s.done:
		case <-s.removed:
			return ExecSessionResult{}, errSessionRemoved
		case <-changed:
		case <-ctx.Done():
			return ExecSessionResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return ExecSessionResult{}, err
	}
	return s.snapshot(outputByteLimit(maxOutputBytes), 0, false)
}

func outputByteLimit(value int) int {
	if value == 0 {
		return 32768
	}
	return min(max(value, 256), 262144)
}

func (s *execSession) sendInput(ctx context.Context, chars string, elapsed <-chan time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if chars == "\x03" && !s.tty {
		return interruptExecSession(s.cmd)
	}
	req := sessionInput{chars: chars, done: make(chan error, 1)}
	select {
	case s.input <- req:
	case <-s.done:
		return nil
	case <-s.removed:
		return errSessionRemoved
	case <-ctx.Done():
		return ctx.Err()
	case <-elapsed:
		return fmt.Errorf("等待执行会话 stdin 可写超时")
	}
	select {
	case err := <-req.done:
		if err != nil {
			return fmt.Errorf("写入执行会话 stdin: %w", err)
		}
		return nil
	case <-s.done:
		return nil
	case <-s.removed:
		return errSessionRemoved
	case <-ctx.Done():
		return ctx.Err()
	case <-elapsed:
		// 输入已经交给唯一写入者。超时后仍由该写入者完成，避免重复发送。
		return errSessionInputPending
	}
}

var errSessionInputPending = errors.New("执行会话仍在写入 stdin")

func (s *execSession) snapshot(limit int, compatibilityLimit int64, initial bool) (ExecSessionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.removed:
		return ExecSessionResult{}, errSessionRemoved
	default:
	}
	if s.exitDelivered {
		return ExecSessionResult{}, errSessionRemoved
	}
	end := s.finished
	result := ExecSessionResult{Running: end.IsZero()}
	if result.Running {
		end = time.Now()
		result.SessionID = s.id
	} else {
		code := s.exitCode
		result.ExitCode = &code
		s.exitDelivered = true
	}
	result.Duration = end.Sub(s.started)
	result.Output, result.Truncated = s.output.drain(limit, compatibilityLimit, initial && !result.Running && !s.tty)
	if s.redactor != nil {
		result.Output = s.redactor.RedactString(result.Output)
	}
	return result, s.waitErr
}

func (m *SessionManager) release(s *execSession) {
	// 保留在一次运行态快照之后退出的会话，直到最终快照交付。
	s.mu.Lock()
	delivered := s.exitDelivered
	s.mu.Unlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	s.users--
	s.lastUsed = time.Now()
	if delivered {
		m.removeLocked(s)
	}
}

func (s *execSession) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (m *SessionManager) removeLocked(s *execSession) {
	if m.entries[s.id] == s {
		delete(m.entries, s.id)
		close(s.removed)
	}
}

func (m *SessionManager) reapLocked(now time.Time, pressure bool) []*execSession {
	var removed []*execSession
	for _, s := range m.entries {
		if s.users == 0 && (now.Sub(s.lastUsed) >= m.cfg.IdleTimeout || pressure && s.exited()) {
			m.removeLocked(s)
			removed = append(removed, s)
		}
	}
	return removed
}

// ReapIdle 终止超出空闲期限的会话并等待资源回收。
func (m *SessionManager) ReapIdle(now time.Time) {
	m.mu.Lock()
	removed := m.reapLocked(now, false)
	m.mu.Unlock()
	for _, s := range removed {
		s.kill()
	}
	for _, s := range removed {
		<-s.done
	}
}

func (m *SessionManager) reapLoop(reaped chan<- struct{}) {
	defer close(reaped)
	ticker := time.NewTicker(min(max(m.cfg.IdleTimeout/2, time.Millisecond), time.Minute))
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case now := <-ticker.C:
			m.ReapIdle(now)
		}
	}
}

// Close 停止回收器，终止所有会话并等待进程和 I/O 退出。
func (m *SessionManager) Close() {
	var removed []*execSession
	m.mu.Lock()
	select {
	case <-m.stop:
	default:
		close(m.stop)
		for _, s := range m.entries {
			m.removeLocked(s)
			removed = append(removed, s)
		}
	}
	reaped := m.reaped
	m.mu.Unlock()
	for _, s := range removed {
		s.kill()
	}
	if reaped != nil {
		<-reaped
	}
	m.workers.Wait()
}

func (s *execSession) start(custom PTYStarter) error {
	if s.tty {
		if custom == nil {
			custom = startPlatformPTY
		}
		terminal, terminate, err := custom(s.cmd)
		if err != nil {
			return err
		}
		s.stdin, s.stdout, s.terminate = terminal, terminal, terminate
		return nil
	}

	stdout, output, err := os.Pipe()
	if err != nil {
		return err
	}
	defer output.Close()
	stderr, errorOutput, err := os.Pipe()
	if err != nil {
		stdout.Close()
		return err
	}
	defer errorOutput.Close()
	var stdin *os.File
	if !s.pollOnly {
		var input *os.File
		input, stdin, err = os.Pipe()
		if err != nil {
			stdout.Close()
			stderr.Close()
			return err
		}
		defer input.Close()
		s.cmd.Stdin = input
	}
	s.cmd.Stdout, s.cmd.Stderr = output, errorOutput
	terminate, err := startSessionPipes(s.cmd)
	if err != nil {
		if stdin != nil {
			stdin.Close()
		}
		stdout.Close()
		stderr.Close()
		return err
	}
	if stdin != nil {
		s.stdin = stdin
	}
	s.stdout, s.stderr, s.terminate = stdout, stderr, terminate
	return nil
}

func (s *execSession) kill() {
	s.killOnce.Do(s.terminate)
}

func (s *execSession) run() {
	var readers sync.WaitGroup
	readers.Go(func() { s.readOutput(s.stdout, false) })
	if s.stderr != nil {
		readers.Go(func() { s.readOutput(s.stderr, true) })
	}
	var stopInput, inputStopped chan struct{}
	if s.stdin != nil {
		stopInput, inputStopped = make(chan struct{}), make(chan struct{})
		go s.writeInput(stopInput, inputStopped)
	}

	waitErr := s.cmd.Wait()
	end := time.Now()
	s.kill()
	if stopInput != nil {
		close(stopInput)
		if !s.tty {
			_ = s.stdin.Close()
		}
	}
	// 即使子孙进程脱离原进程组并继承了管道，也为输出收尾设定上限。
	drained := make(chan struct{})
	drain := time.AfterFunc(time.Second, func() {
		s.closeOutput()
		close(drained)
	})
	readers.Wait()
	if !drain.Stop() {
		<-drained
	}
	s.closeOutput()
	if inputStopped != nil {
		<-inputStopped
	}
	if s.cleanup != nil {
		s.cleanup()
	}

	s.mu.Lock()
	s.finished = end
	s.exitCode = execSessionExitCode(s.cmd.ProcessState)
	if _, ok := waitErr.(*exec.ExitError); !ok && waitErr != nil {
		s.waitErr = fmt.Errorf("等待执行会话退出: %w", waitErr)
	}
	s.mu.Unlock()
	close(s.done)
}

func (s *execSession) writeInput(stop <-chan struct{}, stopped chan<- struct{}) {
	defer close(stopped)
	for {
		select {
		case <-stop:
			return
		case req := <-s.input:
			_, err := io.WriteString(s.stdin, req.chars)
			req.done <- err
		}
	}
}

func (s *execSession) closeOutput() {
	s.closeOnce.Do(func() {
		_ = s.stdout.Close()
		if s.stderr != nil {
			_ = s.stderr.Close()
		}
	})
}
