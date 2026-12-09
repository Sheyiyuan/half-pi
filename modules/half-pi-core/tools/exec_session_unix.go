//go:build !windows

package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func startSessionPipes(cmd *exec.Cmd) (func(), error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { killSessionGroup(cmd.Process.Pid) }, nil
}

func killSessionGroup(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func interruptExecSession(cmd *exec.Cmd) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("向执行会话发送 SIGINT: %w", err)
	}
	return nil
}

func execSessionExitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
