//go:build linux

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

// Probe 探测当前 Linux 宿主是否可用默认路径的 bwrap 创建隔离沙箱。
func Probe(ctx context.Context) error {
	return ProbePath(ctx, "")
}

// ProbePath 探测指定路径（为空时从 PATH 查找）的 bwrap 是否可用。
func ProbePath(ctx context.Context, bwrapPath string) error {
	resolved, err := resolveBwrapPath(bwrapPath)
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
	trueBin := "/bin/true"
	if _, statErr := os.Stat(trueBin); statErr != nil {
		if looked, lookErr := exec.LookPath("true"); lookErr == nil {
			trueBin = looked
		}
	}
	cmd := exec.CommandContext(ctx, resolved,
		"--unshare-user",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--die-with-parent",
		"--new-session",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--", trueBin,
	)
	cmd.Env = security.WithoutHandCredentials(cmd.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("bwrap probe failed: %w (%s)", err, detail)
		}
		return fmt.Errorf("bwrap probe failed: %w", err)
	}
	return nil
}

func resolveBwrapPath(configured string) (string, error) {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		if _, err := os.Stat(trimmed); err != nil {
			return "", fmt.Errorf("bwrap binary %q not accessible: %w", trimmed, err)
		}
		return trimmed, nil
	}
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return "", fmt.Errorf("bwrap not found in PATH: %w", err)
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
	if err := ProbePath(ctx, cfg.BwrapPath); err != nil {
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
		return nil, fmt.Errorf("linux bwrap sandbox unavailable: %w", err)
	}
	resolved, err := resolveBwrapPath(cfg.BwrapPath)
	if err != nil {
		return nil, err
	}
	effective := cfg.Mode
	if effective == ModeAuto {
		effective = ModeWorkspaceWrite
	}
	return &Sandbox{
		cfg:       cfg,
		bwrapPath: resolved,
		info: Info{
			Mode:         effective,
			Backend:      BackendBwrap,
			AllowNetwork: cfg.AllowNetwork,
			Available:    true,
		},
	}, nil
}

func (s *Sandbox) wrapPlatform(cmd *exec.Cmd, extraReadOnly []string) (*exec.Cmd, error) {
	args, err := s.buildBwrapArgs(cmd, extraReadOnly...)
	if err != nil {
		return nil, err
	}
	wrapped := exec.Command(s.bwrapPath, args...)
	wrapped.Env = cmd.Env
	wrapped.Stdin = cmd.Stdin
	wrapped.Stdout = cmd.Stdout
	wrapped.Stderr = cmd.Stderr
	wrapped.SysProcAttr = cmd.SysProcAttr
	wrapped.ExtraFiles = cmd.ExtraFiles
	return wrapped, nil
}

func (s *Sandbox) buildBwrapArgs(cmd *exec.Cmd, extraReadOnly ...string) ([]string, error) {
	argv := commandArgv(cmd)
	if len(argv) == 0 {
		return nil, fmt.Errorf("sandbox wrap: command has no executable")
	}

	args := []string{
		"--unshare-user",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
	}
	if !s.cfg.AllowNetwork {
		args = append(args, "--unshare-net")
	}
	args = append(args,
		"--die-with-parent",
		"--new-session",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	)

	if s.cfg.WorkDir != "" {
		if s.info.Mode == ModeWorkspaceWrite {
			args = append(args, "--bind", s.cfg.WorkDir, s.cfg.WorkDir)
		} else {
			args = append(args, "--ro-bind", s.cfg.WorkDir, s.cfg.WorkDir)
		}
	}

	for _, ro := range s.cfg.ExtraReadOnly {
		if _, err := os.Stat(ro); err != nil {
			continue
		}
		args = append(args, "--ro-bind", ro, ro)
	}
	for _, ro := range extraReadOnly {
		ro = strings.TrimSpace(ro)
		if ro == "" {
			continue
		}
		if _, err := os.Stat(ro); err != nil {
			continue
		}
		args = append(args, "--ro-bind", ro, ro)
	}

	for _, masked := range s.cfg.MaskedPaths {
		fi, err := os.Stat(masked)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect sandbox masked path: %w", err)
		}
		protected, err := canonicalSandboxPath(masked)
		if err != nil {
			return nil, fmt.Errorf("resolve sandbox masked path: %w", err)
		}
		if fi.IsDir() {
			args = append(args, "--tmpfs", protected)
		} else {
			args = append(args, "--ro-bind", "/dev/null", protected)
		}
	}

	if cwd := resolveCWD(cmd.Dir, s.cfg.WorkDir); cwd != "" {
		args = append(args, "--chdir", cwd)
	}

	args = append(args, "--")
	args = append(args, argv...)
	return args, nil
}
