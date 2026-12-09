//go:build !linux && !windows

package tools

import (
	"fmt"
	"io"
	"os/exec"
)

func startPlatformPTY(_ *exec.Cmd) (io.ReadWriteCloser, func(), error) {
	return nil, nil, fmt.Errorf("当前节点未配置 PTY starter")
}
