// Package sandbox 提供跨平台的进程 OS 级沙箱封装（Linux bwrap / macOS Seatbelt / Windows 兼容直通）。
package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Mode 表示 OS 沙箱的隔离模式。
type Mode string

const (
	// ModeAuto 自动探测宿主可用沙箱；可用时退化为 workspace-write，不可用时直通。
	ModeAuto Mode = "auto"
	// ModeReadOnly 只读挂载整个文件系统与工作目录。
	ModeReadOnly Mode = "read-only"
	// ModeWorkspaceWrite 仅允许写入工作目录与临时目录。
	ModeWorkspaceWrite Mode = "workspace-write"
	// ModeDangerFullAccess 关闭 OS 沙箱，允许完全访问宿主。
	ModeDangerFullAccess Mode = "danger-full-access"
)

const (
	// BackendBwrap 表示 Linux bubblewrap 沙箱后端。
	BackendBwrap = "bwrap"
	// BackendSeatbelt 表示 macOS sandbox-exec Seatbelt 沙箱后端。
	BackendSeatbelt = "seatbelt"
	// BackendNone 表示未启用 OS 级沙箱（直通）。
	BackendNone = "none"
)

// Config 定义构造 OS 沙箱所需的配置参数。
type Config struct {
	Mode          Mode
	WorkDir       string
	AllowNetwork  bool
	BwrapPath     string
	ExtraReadOnly []string
	MaskedPaths   []string
}

// Spec 是 Config 的别名，便于按规格语义传参。
type Spec = Config

// Info 描述当前节点实际生效的 OS 沙箱状态。
type Info struct {
	Mode         Mode   `json:"mode"`
	Backend      string `json:"backend"`
	AllowNetwork bool   `json:"allow_network"`
	Available    bool   `json:"available"`
}

// Runner 将待执行的命令按沙箱策略包装或直通。
type Runner interface {
	Wrap(cmd *exec.Cmd) (*exec.Cmd, error)
	Info() Info
}

// ExtraReadOnlyRunner 是支持单次命令附加只读挂载路径的可选沙箱接口。
type ExtraReadOnlyRunner interface {
	WrapWithExtraReadOnly(cmd *exec.Cmd, extraReadOnly []string) (*exec.Cmd, error)
}

// Sandbox 是基于宿主平台能力实现的 OS 沙箱运行器。
type Sandbox struct {
	cfg          Config
	info         Info
	bwrapPath    string
	seatbeltPath string
}

// DefaultConfig 返回默认开启网络与敏感目录遮蔽的沙箱配置。
func DefaultConfig(workDir string) Config {
	return Config{
		Mode:         ModeAuto,
		WorkDir:      workDir,
		AllowNetwork: true,
		MaskedPaths:  DefaultMaskedPaths(),
	}
}

// DefaultMaskedPaths 返回宿主用户目录下默认应遮蔽的敏感目录路径。
func DefaultMaskedPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".kube"),
		filepath.Join(home, ".half-pi"),
	}
}

// ParseMode 解析并校验沙箱模式字符串，空字符串默认为 ModeAuto。
func ParseMode(raw string) (Mode, error) {
	mode := Mode(strings.ToLower(strings.TrimSpace(raw)))
	if mode == "" {
		return ModeAuto, nil
	}
	if !ValidMode(mode) {
		return "", fmt.Errorf("unknown sandbox mode %q", raw)
	}
	return mode, nil
}

// ValidMode 判断给定模式是否为合法的沙箱模式。
func ValidMode(mode Mode) bool {
	switch mode {
	case ModeAuto, ModeReadOnly, ModeWorkspaceWrite, ModeDangerFullAccess:
		return true
	default:
		return false
	}
}

// New 根据配置与当前平台能力初始化沙箱运行器。
func New(ctx context.Context, cfg Config) (*Sandbox, error) {
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	if normalized.Mode != ModeDangerFullAccess {
		if err := normalized.validateWorkspaceMasks(); err != nil {
			return nil, err
		}
	}
	return newPlatformSandbox(ctx, normalized)
}

// Info 返回当前沙箱的实际生效状态。
func (s *Sandbox) Info() Info {
	if s == nil {
		return Info{Mode: ModeDangerFullAccess, Backend: BackendNone, AllowNetwork: true, Available: false}
	}
	return s.info
}

// Wrap 将 cmd 包装为沙箱内执行的命令；当沙箱未启用或处于 danger-full-access 时直接返回原命令。
func (s *Sandbox) Wrap(cmd *exec.Cmd) (*exec.Cmd, error) {
	return s.WrapWithExtraReadOnly(cmd, nil)
}

// WrapWithExtraReadOnly 将 cmd 包装为沙箱内执行的命令，并附加本次调用专用的只读路径。
func (s *Sandbox) WrapWithExtraReadOnly(cmd *exec.Cmd, extraReadOnly []string) (*exec.Cmd, error) {
	if cmd == nil {
		return nil, fmt.Errorf("sandbox wrap: cmd cannot be nil")
	}
	if s == nil || !s.info.Available || s.info.Mode == ModeDangerFullAccess {
		return cmd, nil
	}
	if err := s.cfg.validateWorkspaceMasks(); err != nil {
		return nil, err
	}
	return s.wrapPlatform(cmd, extraReadOnly)
}

func normalizeConfig(cfg Config) (Config, error) {
	mode, err := ParseMode(string(cfg.Mode))
	if err != nil {
		return Config{}, err
	}
	cfg.Mode = mode
	if strings.TrimSpace(cfg.WorkDir) != "" {
		abs, err := filepath.Abs(cfg.WorkDir)
		if err != nil {
			return Config{}, fmt.Errorf("resolve sandbox work_dir: %w", err)
		}
		cfg.WorkDir = filepath.Clean(abs)
	}
	if cfg.MaskedPaths == nil {
		cfg.MaskedPaths = DefaultMaskedPaths()
	} else {
		cleaned := make([]string, 0, len(cfg.MaskedPaths))
		for _, p := range cfg.MaskedPaths {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if abs, err := filepath.Abs(p); err == nil {
				cleaned = append(cleaned, filepath.Clean(abs))
			}
		}
		cfg.MaskedPaths = cleaned
	}
	if len(cfg.ExtraReadOnly) > 0 {
		cleaned := make([]string, 0, len(cfg.ExtraReadOnly))
		for _, p := range cfg.ExtraReadOnly {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if abs, err := filepath.Abs(p); err == nil {
				cleaned = append(cleaned, filepath.Clean(abs))
			}
		}
		cfg.ExtraReadOnly = cleaned
	}
	return cfg, nil
}

func pathWithin(target, base string) bool {
	if target == "" || base == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (cfg Config) validateWorkspaceMasks() error {
	if cfg.WorkDir == "" || len(cfg.MaskedPaths) == 0 {
		return nil
	}
	workspace, err := canonicalSandboxPath(cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("resolve sandbox workspace: %w", err)
	}
	for _, masked := range cfg.MaskedPaths {
		protected, err := canonicalSandboxPath(masked)
		if err != nil {
			return fmt.Errorf("resolve sandbox masked path: %w", err)
		}
		if pathWithin(cfg.WorkDir, masked) || pathWithin(workspace, protected) {
			return fmt.Errorf("sandbox workspace %q is inside protected path %q", cfg.WorkDir, masked)
		}
	}
	return nil
}

// 解析已存在的路径前缀，使尚未创建的目标也能应用到其规范路径。
func canonicalSandboxPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !os.IsNotExist(err) || filepath.Dir(path) == path {
		return resolved, err
	}
	parent, err := canonicalSandboxPath(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

func commandArgv(cmd *exec.Cmd) []string {
	if len(cmd.Args) == 0 {
		if cmd.Path == "" {
			return nil
		}
		return []string{cmd.Path}
	}
	argv := make([]string, len(cmd.Args))
	copy(argv, cmd.Args)
	if cmd.Path != "" {
		argv[0] = cmd.Path
	}
	return argv
}

func resolveCWD(cmdDir, workDir string) string {
	dir := strings.TrimSpace(cmdDir)
	if dir == "" {
		dir = strings.TrimSpace(workDir)
	}
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			return wd
		}
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return filepath.Clean(abs)
	}
	return dir
}
