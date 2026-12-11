//go:build windows

package tools

import (
	"context"
	"os/exec"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

const defaultShell = "powershell"

func execEnvNameKey(name string) string { return strings.ToUpper(name) }

func init() {
	executor.Register(commandTool("exec_cmd", "cmd"))
	executor.Register(commandTool("exec_ps", "powershell"))
}

func shellFlag(shell string) string {
	switch shell {
	case "powershell":
		return "-Command"
	case "cmd":
		return "/c"
	default:
		return ""
	}
}

func platformCommand(shell, flag, command string) *exec.Cmd {
	return exec.Command(shell, flag, command)
}

func runCommand(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	job, err := startCommandInJob(cmd)
	if err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case err := <-done:
		if releaseErr := job.Release(); err == nil && releaseErr != nil {
			return releaseErr
		}
		return err
	case <-ctx.Done():
		if err := job.Terminate(); err != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		_ = job.Close()
		return ctx.Err()
	}
}
