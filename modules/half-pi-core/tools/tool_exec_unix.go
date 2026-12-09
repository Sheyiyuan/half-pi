//go:build !windows

package tools

import (
	"context"
	"os/exec"
	"syscall"
)

const defaultShell = "sh"

func shellFlag(shell string) string {
	switch shell {
	case "sh", "bash", "zsh":
		return "-c"
	default:
		return ""
	}
}

func platformCommand(shell, flag, command string) *exec.Cmd {
	cmd := exec.Command(shell, flag, command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func runCommand(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		<-done
		return ctx.Err()
	}
}
