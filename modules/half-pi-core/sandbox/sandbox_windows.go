//go:build windows

package sandbox

import (
	"context"
	"errors"
	"os/exec"
)

var errWindowsSandboxUnsupported = errors.New("windows 平台暂未启用内核级沙箱，使用工作区约束与 Job Object 进程树隔离")

// Probe 在 Windows 上报告 OS 级沙箱当前不可用。
func Probe(_ context.Context) error {
	return errWindowsSandboxUnsupported
}

// ProbePath 在 Windows 上报告 OS 级沙箱当前不可用。
func ProbePath(_ context.Context, _ string) error {
	return errWindowsSandboxUnsupported
}

func newPlatformSandbox(_ context.Context, cfg Config) (*Sandbox, error) {
	if cfg.Mode == ModeReadOnly || cfg.Mode == ModeWorkspaceWrite {
		return nil, errWindowsSandboxUnsupported
	}
	return &Sandbox{
		cfg: cfg,
		info: Info{
			Mode:         ModeDangerFullAccess,
			Backend:      BackendNone,
			AllowNetwork: cfg.AllowNetwork,
			Available:    false,
		},
	}, nil
}

func (s *Sandbox) wrapPlatform(cmd *exec.Cmd, _ []string) (*exec.Cmd, error) {
	return cmd, nil
}
