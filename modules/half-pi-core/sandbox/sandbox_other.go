//go:build !linux && !darwin && !windows

package sandbox

import (
	"context"
	"errors"
	"os/exec"
)

var errPlatformSandboxUnsupported = errors.New("当前平台暂不支持 OS 级沙箱")

// Probe 在未适配平台报告 OS 级沙箱不可用。
func Probe(_ context.Context) error {
	return errPlatformSandboxUnsupported
}

// ProbePath 在未适配平台报告 OS 级沙箱不可用。
func ProbePath(_ context.Context, _ string) error {
	return errPlatformSandboxUnsupported
}

func newPlatformSandbox(_ context.Context, cfg Config) (*Sandbox, error) {
	if cfg.Mode == ModeReadOnly || cfg.Mode == ModeWorkspaceWrite {
		return nil, errPlatformSandboxUnsupported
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
