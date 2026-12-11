//go:build linux

package sandbox

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuildBwrapArgs(t *testing.T) {
	workDir := t.TempDir()
	maskedDir := t.TempDir()
	insideWork := filepath.Join(workDir, ".ssh")
	if err := os.MkdirAll(insideWork, 0o700); err != nil {
		t.Fatal(err)
	}

	sb := &Sandbox{
		cfg: Config{
			Mode:         ModeWorkspaceWrite,
			WorkDir:      workDir,
			AllowNetwork: true,
			MaskedPaths:  []string{maskedDir, insideWork},
		},
		bwrapPath: "/usr/bin/bwrap",
		info: Info{
			Mode:         ModeWorkspaceWrite,
			Backend:      BackendBwrap,
			AllowNetwork: true,
			Available:    true,
		},
	}

	cmd := exec.Command("sh", "-c", "echo hi")
	cmd.Dir = workDir
	args, err := sb.buildBwrapArgs(cmd)
	if err != nil {
		t.Fatalf("buildBwrapArgs: %v", err)
	}
	if slices.Contains(args, "--unshare-net") {
		t.Fatalf("AllowNetwork=true must not include --unshare-net: %v", args)
	}
	if !containsTriple(args, "--bind", workDir, workDir) {
		t.Fatalf("workspace-write must bind workDir read-write: %v", args)
	}
	if !containsPair(args, "--tmpfs", maskedDir) {
		t.Fatalf("maskedDir outside workDir must be mounted as tmpfs: %v", args)
	}
	insideMask := slices.Index(args, insideWork)
	if !containsPair(args, "--tmpfs", insideWork) || insideMask <= slices.Index(args, workDir) {
		t.Fatalf("descendant mask must follow the workspace bind: %v", args)
	}
	if !containsPair(args, "--chdir", workDir) {
		t.Fatalf("args must include --chdir workDir: %v", args)
	}

	// 验证 read-only + AllowNetwork=false
	sbRO := &Sandbox{
		cfg: Config{
			Mode:         ModeReadOnly,
			WorkDir:      workDir,
			AllowNetwork: false,
			MaskedPaths:  []string{},
		},
		bwrapPath: "/usr/bin/bwrap",
		info: Info{
			Mode:         ModeReadOnly,
			Backend:      BackendBwrap,
			AllowNetwork: false,
			Available:    true,
		},
	}
	roArgs, err := sbRO.buildBwrapArgs(cmd)
	if err != nil {
		t.Fatalf("buildBwrapArgs read-only: %v", err)
	}
	if !slices.Contains(roArgs, "--unshare-net") {
		t.Fatalf("AllowNetwork=false must include --unshare-net: %v", roArgs)
	}
	if !containsTriple(roArgs, "--ro-bind", workDir, workDir) {
		t.Fatalf("read-only must ro-bind workDir: %v", roArgs)
	}
}

func TestLinuxBwrapSandboxIntegration(t *testing.T) {
	ctx := context.Background()
	if err := Probe(ctx); err != nil {
		t.Skipf("bwrap sandbox unavailable in current environment: %v", err)
	}

	t.Run("workspace-write allows write inside WorkDir and blocks outside", func(t *testing.T) {
		workDir := t.TempDir()
		sb, err := New(ctx, Config{
			Mode:         ModeWorkspaceWrite,
			WorkDir:      workDir,
			AllowNetwork: true,
			MaskedPaths:  []string{},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if info := sb.Info(); !info.Available || info.Backend != BackendBwrap || info.Mode != ModeWorkspaceWrite || !info.AllowNetwork {
			t.Fatalf("unexpected Info: %+v", info)
		}

		// (a) 写入工作目录内应成功。
		cmdOK := exec.Command("sh", "-c", "printf hello > ok.txt")
		cmdOK.Dir = workDir
		wrappedOK, err := sb.Wrap(cmdOK)
		if err != nil {
			t.Fatalf("Wrap ok: %v", err)
		}
		if out, err := wrappedOK.CombinedOutput(); err != nil {
			t.Fatalf("write inside WorkDir failed: %v (%s)", err, string(out))
		}
		got, err := os.ReadFile(filepath.Join(workDir, "ok.txt"))
		if err != nil || string(got) != "hello" {
			t.Fatalf("ok.txt = %q, %v", string(got), err)
		}

		// (b) 写入工作目录外只读根文件系统应失败（EROFS）。
		cmdRO := exec.Command("sh", "-c", "touch /etc/half-pi-sandbox-erofs-test")
		cmdRO.Dir = workDir
		wrappedRO, err := sb.Wrap(cmdRO)
		if err != nil {
			t.Fatalf("Wrap ro: %v", err)
		}
		out, err := wrappedRO.CombinedOutput()
		if err == nil {
			t.Fatalf("write outside WorkDir unexpectedly succeeded")
		}
		lower := strings.ToLower(string(out))
		if !strings.Contains(lower, "read-only file system") && !strings.Contains(lower, "permission denied") {
			t.Fatalf("expected EROFS/permission error, got: %s", string(out))
		}
	})

	t.Run("read-only blocks writing inside WorkDir", func(t *testing.T) {
		workDir := t.TempDir()
		sb, err := New(ctx, Config{
			Mode:         ModeReadOnly,
			WorkDir:      workDir,
			AllowNetwork: true,
			MaskedPaths:  []string{},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		cmd := exec.Command("sh", "-c", "printf nope > blocked.txt")
		cmd.Dir = workDir
		wrapped, err := sb.Wrap(cmd)
		if err != nil {
			t.Fatalf("Wrap: %v", err)
		}
		if out, err := wrapped.CombinedOutput(); err == nil {
			t.Fatalf("write inside WorkDir in read-only mode unexpectedly succeeded: %s", string(out))
		}
		if _, err := os.Stat(filepath.Join(workDir, "blocked.txt")); !os.IsNotExist(err) {
			t.Fatalf("blocked.txt should not exist")
		}
	})

	t.Run("masked workspace descendant is empty and hidden", func(t *testing.T) {
		workDir := t.TempDir()
		sensitiveDir := filepath.Join(workDir, ".secret-ssh")
		if err := os.MkdirAll(sensitiveDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sensitiveDir, "id_rsa"), []byte("PRIVATE-KEY"), 0o600); err != nil {
			t.Fatal(err)
		}

		sb, err := New(ctx, Config{
			Mode:         ModeWorkspaceWrite,
			WorkDir:      workDir,
			AllowNetwork: true,
			MaskedPaths:  []string{sensitiveDir},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		cmd := exec.Command("sh", "-c", "ls -A "+sensitiveDir)
		cmd.Dir = workDir
		wrapped, err := sb.Wrap(cmd)
		if err != nil {
			t.Fatalf("Wrap: %v", err)
		}
		out, err := wrapped.CombinedOutput()
		if err != nil {
			t.Fatalf("ls masked dir failed: %v (%s)", err, string(out))
		}
		if strings.TrimSpace(string(out)) != "" {
			t.Fatalf("masked dir should be empty, got: %q", string(out))
		}
	})

	t.Run("AllowNetwork false isolates network namespace", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		workDir := t.TempDir()
		sb, err := New(ctx, Config{
			Mode:         ModeWorkspaceWrite,
			WorkDir:      workDir,
			AllowNetwork: false,
			MaskedPaths:  []string{},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		addr := ln.Addr().(*net.TCPAddr)
		// 独立网络命名空间中没有宿主的 127.0.0.1 监听端口。
		cmd := exec.Command("bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/"+itoa(addr.Port))
		cmd.Dir = workDir
		wrapped, err := sb.Wrap(cmd)
		if err != nil {
			t.Fatalf("Wrap: %v", err)
		}
		if out, err := wrapped.CombinedOutput(); err == nil {
			t.Fatalf("network connect unexpectedly succeeded with AllowNetwork=false: %s", string(out))
		}
	})
}

func containsPair(slice []string, a, b string) bool {
	for i := 0; i+1 < len(slice); i++ {
		if slice[i] == a && slice[i+1] == b {
			return true
		}
	}
	return false
}

func containsTriple(slice []string, a, b, c string) bool {
	for i := 0; i+2 < len(slice); i++ {
		if slice[i] == a && slice[i+1] == b && slice[i+2] == c {
			return true
		}
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
