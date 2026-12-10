//go:build darwin

package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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

func (s *Sandbox) wrapPlatform(cmd *exec.Cmd) (*exec.Cmd, error) {
	argv := commandArgv(cmd)
	if len(argv) == 0 {
		return nil, fmt.Errorf("sandbox wrap: command has no executable")
	}
	profile := s.buildSeatbeltProfile()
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

func (s *Sandbox) buildSeatbeltProfile() string {
	var buf strings.Builder
	buf.WriteString("(version 1)\n")
	buf.WriteString("(allow default)\n")
	buf.WriteString("(deny file-write*)\n")
	buf.WriteString("(allow file-write* (literal \"/dev/null\") (literal \"/dev/tty\") (regex #\"^/dev/ttys[0-9]+$\"))\n")

	if s.info.Mode == ModeWorkspaceWrite {
		buf.WriteString("(allow file-write* (subpath \"/tmp\") (subpath \"/private/tmp\") (subpath \"/var/folders\") (subpath \"/private/var/folders\"))\n")
		if s.cfg.WorkDir != "" {
			writeSubpathRule(&buf, "allow file-write*", s.cfg.WorkDir)
			if resolved, err := filepath.EvalSymlinks(s.cfg.WorkDir); err == nil && resolved != s.cfg.WorkDir {
				writeSubpathRule(&buf, "allow file-write*", resolved)
			}
		}
	}

	if !s.cfg.AllowNetwork {
		buf.WriteString("(deny network*)\n")
	}

	for _, masked := range s.cfg.MaskedPaths {
		if s.cfg.WorkDir != "" && (pathWithin(masked, s.cfg.WorkDir) || pathWithin(s.cfg.WorkDir, masked)) {
			continue
		}
		if _, err := os.Stat(masked); err != nil {
			continue
		}
		writeSubpathRule(&buf, "deny file-read* file-write*", masked)
		if resolved, err := filepath.EvalSymlinks(masked); err == nil && resolved != masked {
			writeSubpathRule(&buf, "deny file-read* file-write*", resolved)
		}
	}

	return buf.String()
}

func writeSubpathRule(buf *strings.Builder, action, path string) {
	buf.WriteString("(")
	buf.WriteString(action)
	buf.WriteString(" (subpath \"")
	buf.WriteString(escapeSBPL(path))
	buf.WriteString("\"))\n")
}

func escapeSBPL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
