package sandbox

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndValidMode(t *testing.T) {
	tests := []struct {
		raw     string
		want    Mode
		wantErr bool
	}{
		{"", ModeAuto, false},
		{"auto", ModeAuto, false},
		{"AUTO", ModeAuto, false},
		{"read-only", ModeReadOnly, false},
		{"workspace-write", ModeWorkspaceWrite, false},
		{"danger-full-access", ModeDangerFullAccess, false},
		{"invalid", "", true},
	}
	for _, tc := range tests {
		got, err := ParseMode(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseMode(%q) = %q, want error", tc.raw, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ParseMode(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
		if !ValidMode(got) {
			t.Errorf("ValidMode(%q) = false, want true", got)
		}
	}
	if ValidMode(Mode("bogus")) {
		t.Errorf("ValidMode(bogus) = true, want false")
	}
}

func TestDefaultConfigEnablesNetwork(t *testing.T) {
	cfg := DefaultConfig("/tmp/work")
	if cfg.Mode != ModeAuto {
		t.Fatalf("DefaultConfig.Mode = %q, want %q", cfg.Mode, ModeAuto)
	}
	if !cfg.AllowNetwork {
		t.Fatalf("DefaultConfig.AllowNetwork = false, want true")
	}
	if cfg.WorkDir != "/tmp/work" {
		t.Fatalf("DefaultConfig.WorkDir = %q, want /tmp/work", cfg.WorkDir)
	}
}

func TestDangerFullAccessPassesThrough(t *testing.T) {
	sb, err := New(context.Background(), Config{
		Mode:         ModeDangerFullAccess,
		WorkDir:      t.TempDir(),
		AllowNetwork: true,
	})
	if err != nil {
		t.Fatalf("New danger-full-access: %v", err)
	}
	info := sb.Info()
	if info.Mode != ModeDangerFullAccess || info.Backend != BackendNone || info.Available || !info.AllowNetwork {
		t.Fatalf("Info = %+v", info)
	}
	orig := exec.Command("sh", "-c", "echo hi")
	wrapped, err := sb.Wrap(orig)
	if err != nil {
		t.Fatalf("Wrap: %v", err)
	}
	if wrapped != orig {
		t.Fatalf("danger-full-access should return original cmd unchanged")
	}
}

func TestSandboxRejectsWorkspaceInsideProtectedPath(t *testing.T) {
	root := t.TempDir()
	protected := filepath.Join(root, "protected")
	child := filepath.Join(protected, "child")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, workspace, mask string) {
		t.Helper()
		_, err := New(t.Context(), Config{Mode: ModeWorkspaceWrite, WorkDir: workspace, MaskedPaths: []string{mask}})
		if err == nil || !strings.Contains(err.Error(), "inside protected path") {
			t.Fatalf("New with workDir %q and mask %q = %v", workspace, mask, err)
		}
	}
	t.Run("equal", func(t *testing.T) { check(t, protected, protected) })
	t.Run("descendant", func(t *testing.T) { check(t, child, protected) })
	t.Run("canonical aliases", func(t *testing.T) {
		alias := filepath.Join(root, "alias")
		if err := os.Symlink(protected, alias); errors.Is(err, fs.ErrPermission) {
			t.Skipf("symlink creation unavailable: %v", err)
		} else if err != nil {
			t.Fatal(err)
		}
		check(t, filepath.Join(alias, "child"), protected)
		check(t, child, alias)
	})
}
