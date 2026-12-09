//go:build windows

package tools

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

func startSessionPipes(cmd *exec.Cmd) (func(), error) {
	job, err := startCommandInJob(cmd)
	if err != nil {
		return nil, err
	}
	return func() { _ = job.Close() }, nil
}

func startPlatformPTY(_ *exec.Cmd) (io.ReadWriteCloser, func(), error) {
	return nil, nil, fmt.Errorf("当前 Windows 节点未配置 ConPTY starter")
}

func interruptExecSession(_ *exec.Cmd) error {
	return fmt.Errorf("Windows 管道会话不支持 Ctrl-C，请使用支持 ConPTY 的终端会话")
}

func execSessionExitCode(state *os.ProcessState) int {
	return state.ExitCode()
}
