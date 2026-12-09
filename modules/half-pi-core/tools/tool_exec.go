package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

func init() {
	executor.Register(commandTool("exec_command", ""))
}

type commandArgs struct {
	Command string  `json:"command"`
	Timeout float64 `json:"timeout"`
	CWD     string  `json:"cwd"`
	Shell   string  `json:"shell"`
}

func commandTool(name, fixedShell string) executor.Tool {
	properties := []executor.PropertySchema{
		{Name: "command", Type: "string", Description: "要执行的 shell 命令"},
		{Name: "timeout", Type: "number", Description: "超时秒数，默认 30"},
		{Name: "cwd", Type: "string", Description: "命令的工作目录"},
	}
	if fixedShell == "" {
		properties = append(properties, executor.PropertySchema{
			Name: "shell", Type: "string", Description: "Unix 支持 sh（默认）、bash、zsh；Windows 支持 powershell（默认）、cmd",
		})
	}
	check := func(args json.RawMessage, checkPolicy func(string) (security.Decision, string)) (executor.Decision, string) {
		// shell 和 cwd 由实际执行节点校验，Mind 的平台与目录可能不同。
		var p commandArgs
		if err := json.Unmarshal(args, &p); err != nil {
			return executor.DecisionDeny, fmt.Sprintf("failed to parse args: %v", err)
		}
		if p.Command == "" {
			return executor.DecisionDeny, "command cannot be empty"
		}
		decision, reason := checkPolicy(p.Command)
		switch decision {
		case security.Deny:
			return executor.DecisionDeny, "blocked by security policy: " + reason
		case security.NeedApproval:
			return executor.DecisionConfirm, "requires approval: " + reason
		default:
			return executor.DecisionAllow, ""
		}
	}
	return executor.Tool{
		Name:        name,
		Description: "执行 shell 命令，返回命令输出",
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
	if p.Command == "" {
		return p, fmt.Errorf("command cannot be empty")
	}
	if fixedShell != "" {
		p.Shell = fixedShell
	}
	if p.Shell == "" {
		p.Shell = defaultShell
	}
	if shellFlag(p.Shell) == "" {
		return p, fmt.Errorf("unknown shell %q", p.Shell)
	}
	if p.CWD != "" {
		info, err := os.Stat(p.CWD)
		if err != nil {
			return p, fmt.Errorf("validate cwd: %w", err)
		}
		if !info.IsDir() {
			return p, fmt.Errorf("cwd is not a directory: %s", p.CWD)
		}
	}
	if p.Timeout <= 0 {
		p.Timeout = 30
	}
	return p, nil
}

func executeCommand(ctx context.Context, args json.RawMessage, fixedShell string) *executor.ToolResult {
	p, err := parseCommandArgs(args, fixedShell)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(p.Timeout*float64(time.Second)))
	defer cancel()

	cmd := platformCommand(p.Shell, shellFlag(p.Shell), p.Command)
	cmd.Dir = p.CWD
	stdout := commandOutput{ctx: ctx, kind: "stdout"}
	stderr := commandOutput{ctx: ctx, kind: "stderr"}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err = runCommand(cmdCtx, cmd)
	stdout.Flush()
	stderr.Flush()
	if err != nil {
		msg := fmt.Sprintf("执行失败: %v", err)
		if stderr.Len() > 0 {
			msg += "\n" + strings.TrimSpace(stderr.String())
		}
		return &executor.ToolResult{Error: msg}
	}
	output := strings.TrimSpace(stdout.String())
	if stderr.Len() > 0 {
		output = strings.TrimSpace(output + "\n" + stderr.String())
	}
	return &executor.ToolResult{Success: true, Output: output}
}
