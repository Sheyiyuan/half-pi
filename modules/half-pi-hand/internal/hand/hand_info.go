package hand

import (
	"context"
	"os"
	"runtime"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/config"
)

// InitSandbox 根据 Hand 配置探测并初始化 OS 沙箱。
// mode 为 auto 时可用则启用 workspace-write，不可用则回退为 danger-full-access；
// mode 显式设为 read-only 或 workspace-write 且不可用时 fail closed 返回错误。
func InitSandbox(ctx context.Context, cfg *config.Config) (*sandbox.Sandbox, error) {
	workDir := ""
	if cfg != nil {
		workDir = cfg.Hand.WorkDir
	}
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	scfg := sandbox.DefaultConfig(workDir)
	if cfg != nil {
		mode, err := sandbox.ParseMode(cfg.Hand.Sandbox.Mode)
		if err != nil {
			return nil, err
		}
		scfg.Mode = mode
		scfg.AllowNetwork = cfg.Hand.Sandbox.NetworkAllowed()
		scfg.BwrapPath = cfg.Hand.Sandbox.BwrapPath
		scfg.ExtraReadOnly = append([]string(nil), cfg.Hand.Sandbox.ExtraROPaths...)
	}
	return sandbox.New(ctx, scfg)
}

// SandboxInfoFromCore 将 half-pi-core 的沙箱状态转换为协议层 SandboxInfo。
func SandboxInfoFromCore(info sandbox.Info) *protocol.SandboxInfo {
	return &protocol.SandboxInfo{
		Mode:         string(info.Mode),
		Backend:      info.Backend,
		AllowNetwork: info.AllowNetwork,
		Available:    info.Available,
	}
}

// CollectHandInfo 收集 Hand 静态设备信息。WorkDir 始终返回进程当前目录。
func CollectHandInfo() *protocol.HandInfo {
	return CollectHandInfoWithSandbox(nil)
}

// CollectHandInfoWithSandbox 收集 Hand 静态设备信息并附带当前生效的 OS 沙箱状态。
func CollectHandInfoWithSandbox(info *sandbox.Info) *protocol.HandInfo {
	host, _ := os.Hostname()
	wd, _ := os.Getwd()
	handInfo := &protocol.HandInfo{
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Hostname: host,
		WorkDir:  wd,
	}
	if info != nil {
		handInfo.Sandbox = SandboxInfoFromCore(*info)
	}
	return handInfo
}
