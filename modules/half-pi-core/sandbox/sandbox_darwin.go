//go:build darwin

package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// Probe 探测当前 macOS 宿主是否可用 sandbox-exec Seatbelt 沙箱。
func Probe(ctx context.Context) error {
	return ProbePath(ctx, "")
}

// ProbePath 探测 macOS sandbox-exec 是否可用。
func ProbePath(ctx context.Context, _ string) error {
	bin, err := resolveSeatbeltPath()
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, "-p", "(version 1)(allow default)", "/usr/bin/true")
	cmd.Env = security.WithoutHandCredentials(cmd.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("sandbox-exec probe failed: %w (%s)", err, detail)
		}
		return fmt.Errorf("sandbox-exec probe failed: %w", err)
	}
	return nil
}

func resolveSeatbeltPath() (string, error) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err == nil {
		return "/usr/bin/sandbox-exec", nil
	}
	path, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return "", fmt.Errorf("sandbox-exec not found: %w", err)
	}
	return path, nil
}

func newPlatformSandbox(ctx context.Context, cfg Config) (*Sandbox, error) {
	if cfg.Mode == ModeDangerFullAccess {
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
	if err := Probe(ctx); err != nil {
		if cfg.Mode == ModeAuto {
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
		return nil, fmt.Errorf("darwin seatbelt sandbox unavailable: %w", err)
	}
	bin, err := resolveSeatbeltPath()
	if err != nil {
		return nil, err
	}
	effective := cfg.Mode
	if effective == ModeAuto {
		effective = ModeWorkspaceWrite
	}
	return &Sandbox{
		cfg:          cfg,
		seatbeltPath: bin,
		info: Info{
			Mode:         effective,
			Backend:      BackendSeatbelt,
			AllowNetwork: cfg.AllowNetwork,
			Available:    true,
		},
	}, nil
}

func (s *Sandbox) wrapPlatform(cmd *exec.Cmd, extraReadOnly []string) (*exec.Cmd, error) {
	argv := commandArgv(cmd)
	if len(argv) == 0 {
		return nil, fmt.Errorf("sandbox wrap: command has no executable")
	}
	profile, err := s.buildSeatbeltProfile(extraReadOnly...)
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, len(argv)+2)
	args = append(args, "-p", profile)
	args = append(args, argv...)

	wrapped := exec.Command(s.seatbeltPath, args...)
	wrapped.Dir = cmd.Dir
	wrapped.Env = cmd.Env
	wrapped.Stdin = cmd.Stdin
	wrapped.Stdout = cmd.Stdout
	wrapped.Stderr = cmd.Stderr
	wrapped.SysProcAttr = cmd.SysProcAttr
	wrapped.ExtraFiles = cmd.ExtraFiles
	return wrapped, nil
}
