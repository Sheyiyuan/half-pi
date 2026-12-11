package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

func init() {
	executor.Register(commandTool("exec_command", ""))
}

// InteractiveExecWarning 是过渡期必须向用户展示的交互会话审批原因。
const InteractiveExecWarning = "启动交互式终端会话：在 Phase 5 OS 沙箱启用前，后续 write_stdin 不会按单条命令走完整的 Shell allow/deny 策略检查"

// DurableTTYError 是持久后台任务与交互终端互斥的错误。
const DurableTTYError = "durable 后台任务不支持 tty 交互模式"

var (
	errSandboxEscalationSession = errors.New("sandbox_escalate 不支持交互会话或 tty")
	errSecretTTYForbidden       = errors.New("exec_command 不支持在 tty 交互模式下注入密钥")
)

// IsTTYCommand 判断命令工具的参数是否请求交互终端。
func IsTTYCommand(name string, args json.RawMessage) bool {
	switch name {
	case "exec_command", "exec_cmd", "exec_ps":
		var p struct {
			TTY bool `json:"tty"`
		}
		return json.Unmarshal(args, &p) == nil && p.TTY
	default:
		return false
	}
}

// IsSandboxEscalateCommand 判断命令工具的参数是否请求沙箱提权并返回理由。
func IsSandboxEscalateCommand(name string, args json.RawMessage) (bool, string) {
	switch name {
	case "exec_command", "exec_cmd", "exec_ps":
		var p struct {
			SandboxEscalate bool   `json:"sandbox_escalate"`
			Justification   string `json:"justification"`
		}
		if json.Unmarshal(args, &p) == nil && p.SandboxEscalate {
			return true, strings.TrimSpace(p.Justification)
		}
		return false, ""
	default:
		return false, ""
	}
}

type commandArgs struct {
	Command         string            `json:"command"`
	Timeout         float64           `json:"timeout"`
	CWD             string            `json:"cwd"`
	Shell           string            `json:"shell"`
	TTY             bool              `json:"tty"`
	YieldTimeMs     int64             `json:"yield_time_ms"`
	SandboxEscalate bool              `json:"sandbox_escalate"`
	Justification   string            `json:"justification"`
	Secrets         map[string]string `json:"secrets,omitempty"`
	SecretFiles     map[string]string `json:"secret_files,omitempty"`
}

func commandTool(name, fixedShell string) executor.Tool {
	properties := []executor.PropertySchema{
		{Name: "command", Type: "string", Description: "要执行的 shell 命令"},
		{Name: "timeout", Type: "number", Description: "同步执行的超时秒数（提权调用或未请求 tty、yield_time_ms 的普通调用）"},
		{Name: "cwd", Type: "string", Description: "命令的工作目录"},
	}
	if fixedShell == "" {
		properties = append(properties, executor.PropertySchema{
			Name: "shell", Type: "string", Description: "Unix 支持 sh（默认）、bash、zsh；Windows 支持 powershell（默认）、cmd",
		})
	}
	properties = append(properties,
		executor.PropertySchema{Name: "tty", Type: "boolean", Description: "为该单个进程分配独立伪终端（PTY），用于交互式 REPL 或确认提示", Review: executor.ReviewInclude},
		executor.PropertySchema{Name: "yield_time_ms", Type: "integer", Description: "普通命令同步等待毫秒数（默认 10000，范围 250–30000）；仍在运行时返回 session_id 供 write_stdin 使用", Review: executor.ReviewInclude},
		executor.PropertySchema{Name: "sandbox_escalate", Type: "boolean", Description: "请求单次跳过 OS 沙箱执行命令（必须提供 justification 并经过显式批准；关闭 stdin，前台等待退出）", Review: executor.ReviewInclude},
		executor.PropertySchema{Name: "justification", Type: "string", Description: "请求 sandbox_escalate 时的提权理由说明", Review: executor.ReviewInclude},
		executor.PropertySchema{Name: "secrets", Type: "object", Description: "注入到子进程环境变量的密钥句柄映射（env_name -> vault:<name>）", Review: executor.ReviewInclude},
		executor.PropertySchema{Name: "secret_files", Type: "object", Description: "落盘为 0600 临时文件并将路径写入环境变量的密钥句柄映射（env_name -> vault:<name>）", Review: executor.ReviewInclude},
	)
	check := func(args json.RawMessage, checkPolicy func(string) (security.Decision, string)) (executor.Decision, string) {
		// shell 和 cwd 由实际执行节点校验，Mind 的平台与目录可能不同。
		var p commandArgs
		if err := json.Unmarshal(args, &p); err != nil {
			return executor.DecisionDeny, fmt.Sprintf("failed to parse args: %v", err)
		}
		if p.Command == "" {
			return executor.DecisionDeny, "command cannot be empty"
		}
		if err := checkEscalationArgs(p); err != nil {
			return executor.DecisionDeny, err.Error()
		}
		if err := validateSecretArgs(p); err != nil {
			return executor.DecisionDeny, err.Error()
		}
		decision, reason := checkPolicy(p.Command)
		switch {
		case decision == security.Deny:
			return executor.DecisionDeny, "blocked by security policy: " + reason
		case p.SandboxEscalate:
			return executor.DecisionConfirm, "sandbox escalation requested: " + strings.TrimSpace(p.Justification)
		case p.TTY:
			return executor.DecisionConfirm, InteractiveExecWarning
		case decision == security.NeedApproval:
			return executor.DecisionConfirm, "requires approval: " + reason
		default:
			return executor.DecisionAllow, ""
		}
	}
	return executor.Tool{
		Name:        name,
		Description: "执行 shell 命令，返回输出或可继续交互的会话 ID",
		Annotations: executor.ToolAnnotations{Group: "runtime", WorkspaceBound: true, Destructive: true},
		Parameters:  &executor.ObjectSchema{Properties: properties, Required: []string{"command"}},
		Check: func(args json.RawMessage) (executor.Decision, string) {
			return check(args, security.Check)
		},
		PolicyCheck: func(args json.RawMessage, policy *security.Policy) (executor.Decision, string) {
			return check(args, policy.Check)
		},
		Execute: func(ctx context.Context, args json.RawMessage) *executor.ToolResult {
			return executeCommand(ctx, args, fixedShell)
		},
	}
}

func parseCommandArgs(args json.RawMessage, fixedShell string) (commandArgs, error) {
	var p commandArgs
	if err := json.Unmarshal(args, &p); err != nil {
		return p, fmt.Errorf("failed to parse args: %w", err)
	}
	err := validateCommandArgs(&p, fixedShell)
	return p, err
}

func validateCommandArgs(p *commandArgs, fixedShell string) error {
	if p.Command == "" {
		return fmt.Errorf("command cannot be empty")
	}
	if err := checkEscalationArgs(*p); err != nil {
		return err
	}
	if err := validateSecretArgs(*p); err != nil {
		return err
	}
	if fixedShell != "" {
		p.Shell = fixedShell
	}
	if p.Shell == "" {
		p.Shell = defaultShell
	}
	if shellFlag(p.Shell) == "" {
		return fmt.Errorf("unknown shell %q", p.Shell)
	}
	if p.CWD != "" {
		info, err := os.Stat(p.CWD)
		if err != nil {
			return fmt.Errorf("validate cwd: %w", err)
		}
		if !info.IsDir() {
			return fmt.Errorf("cwd is not a directory: %s", p.CWD)
		}
	}
	return nil
}

func checkEscalationArgs(p commandArgs) error {
	if !p.SandboxEscalate {
		return nil
	}
	if strings.TrimSpace(p.Justification) == "" {
		return errors.New("sandbox_escalate requires a non-empty justification")
	}
	if p.TTY {
		return errSandboxEscalationSession
	}
	return nil
}

func validateSecretArgs(p commandArgs) error {
	if len(p.Secrets) == 0 && len(p.SecretFiles) == 0 {
		return nil
	}
	if p.TTY {
		return errSecretTTYForbidden
	}
	if len(p.Secrets)+len(p.SecretFiles) > MaxExecSecretMappings {
		return fmt.Errorf("exec_command supports at most %d secret mappings", MaxExecSecretMappings)
	}
	for envName, handle := range p.Secrets {
		if err := security.ValidateSecretEnvName(envName); err != nil {
			return err
		}
		if _, err := security.ValidateSecretHandle(handle); err != nil {
			return err
		}
	}
	for envName, handle := range p.SecretFiles {
		if err := security.ValidateSecretEnvName(envName); err != nil {
			return err
		}
		if _, err := security.ValidateSecretHandle(handle); err != nil {
			return err
		}
		if _, dup := p.Secrets[envName]; dup {
			return fmt.Errorf("duplicate secret env name %q across secrets and secret_files", envName)
		}
	}
	return nil
}

func execYieldMillis(value int64) time.Duration {
	if value == 0 {
		return 0
	}
	return time.Duration(min(max(value, 250), 30000)) * time.Millisecond
}

func executeCommand(ctx context.Context, args json.RawMessage, fixedShell string) *executor.ToolResult {
	transientSecrets := takeTransientSecrets(ctx)
	defer zeroTransientSecrets(transientSecrets)
	p, err := parseCommandArgs(args, fixedShell)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	background := executor.IsBackgroundExecution(ctx)
	if background && p.TTY {
		return &executor.ToolResult{Error: DurableTTYError}
	}
	if p.TTY && len(transientSecrets) > 0 {
		return &executor.ToolResult{Error: errSecretTTYForbidden.Error()}
	}
	if err := validateTransientSecrets(execSecretRefs(p), transientSecrets); err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	legacyTimeout := p.Timeout > 0 && p.YieldTimeMs == 0 && !p.TTY
	if !background && !legacyTimeout && !p.SandboxEscalate {
		session, err := SessionManagerFromContext(ctx).startCommand(ctx, p, execYieldMillis(p.YieldTimeMs), transientSecrets)
		if err != nil {
			return &executor.ToolResult{Error: err.Error()}
		}
		return sessionToolResult(session, p.TTY)
	}
	if p.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(p.Timeout*float64(time.Second)))
		defer cancel()
	}

	prepared, err := prepareExecSecrets(transientSecrets)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("准备执行密钥失败: %v", err)}
	}
	defer prepared.Cleanup()

	cmd := platformCommand(p.Shell, shellFlag(p.Shell), p.Command)
	cmd.Dir = p.CWD
	var extraRO []string
	var redactor *security.SecretRedactor
	if prepared != nil {
		prepared.applyEnv(cmd)
		extraRO = prepared.extraReadOnly
		redactor = prepared.redactor
	}
	// 保持 Stdin 为 nil，子进程从空设备读取，且不进入 SessionManager。
	cmd, err = wrapExecCommand(ctx, cmd, p.SandboxEscalate, extraRO...)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("准备沙箱命令失败: %v", err)}
	}
	stdout := commandOutput{ctx: ctx, kind: "stdout"}
	stderr := commandOutput{ctx: ctx, kind: "stderr"}
	if redactor != nil {
		stdout.redactor = redactor.NewStream()
		stderr.redactor = redactor.NewStream()
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err = runCommand(ctx, cmd)
	stdout.Flush()
	stderr.Flush()
	if err != nil {
		msg := fmt.Sprintf("执行失败: %v", err)
		if stderr.Len() > 0 {
			msg += "\n" + strings.TrimSpace(redactor.RedactString(stderr.String()))
		}
		return &executor.ToolResult{Error: redactor.RedactString(msg)}
	}
	output := strings.TrimSpace(redactor.RedactString(stdout.String()))
	if stderr.Len() > 0 {
		output = strings.TrimSpace(redactor.RedactString(output + "\n" + stderr.String()))
	}
	return &executor.ToolResult{Success: true, Output: output}
}

func sessionToolResult(session ExecSessionResult, showExit bool) *executor.ToolResult {
	stable := session
	stable.SessionID = "" // 新生成的会话 ID 和耗时不反映工具进展。
	encoded, _ := json.Marshal(stable)
	output := session.Output
	duration := session.Duration.Milliseconds()
	if session.Running {
		output = fmt.Sprintf("[session_id=%s running=true duration_ms=%d truncated=%t]\n%s",
			session.SessionID, duration, session.Truncated, output)
	} else if showExit || *session.ExitCode != 0 {
		output = fmt.Sprintf("[running=false exit_code=%d duration_ms=%d truncated=%t]\n%s",
			*session.ExitCode, duration, session.Truncated, output)
	}
	result := &executor.ToolResult{Data: session, Success: session.Running || *session.ExitCode == 0, ProgressDigest: lifecycle.HashDigest(encoded)}
	if result.Success {
		result.Output = output
	} else {
		result.Error = output
	}
	return result
}
