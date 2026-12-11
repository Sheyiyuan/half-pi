package tools

import (
	"context"
	"os/exec"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

type execSandboxContextKey struct{}
type sandboxEscalationApprovedKey struct{}

// WithExecSandbox 为命令执行工具绑定 OS 沙箱运行器。
func WithExecSandbox(ctx context.Context, runner sandbox.Runner) context.Context {
	return context.WithValue(ctx, execSandboxContextKey{}, runner)
}

// ExecSandboxFromContext 返回当前上下文绑定的 OS 沙箱运行器，未绑定时返回 nil。
func ExecSandboxFromContext(ctx context.Context) sandbox.Runner {
	if ctx == nil {
		return nil
	}
	runner, _ := ctx.Value(execSandboxContextKey{}).(sandbox.Runner)
	return runner
}

// WithSandboxEscalationApproved 标记当前工具调用的 sandbox_escalate 已获得显式批准。
func WithSandboxEscalationApproved(ctx context.Context) context.Context {
	return context.WithValue(ctx, sandboxEscalationApprovedKey{}, true)
}

// IsSandboxEscalationApproved 判断当前上下文是否已显式批准本次调用的沙箱提权。
func IsSandboxEscalationApproved(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	approved, _ := ctx.Value(sandboxEscalationApprovedKey{}).(bool)
	return approved
}

func wrapExecCommand(ctx context.Context, cmd *exec.Cmd, escalate bool, extraReadOnly ...string) (*exec.Cmd, error) {
	cmd.Env = security.WithoutHandCredentials(cmd.Environ())
	runner := ExecSandboxFromContext(ctx)
	if runner == nil {
		return cmd, nil
	}
	if escalate && IsSandboxEscalationApproved(ctx) {
		return cmd, nil
	}
	if len(extraReadOnly) > 0 {
		if roRunner, ok := runner.(sandbox.ExtraReadOnlyRunner); ok {
			return roRunner.WrapWithExtraReadOnly(cmd, extraReadOnly)
		}
	}
	return runner.Wrap(cmd)
}
