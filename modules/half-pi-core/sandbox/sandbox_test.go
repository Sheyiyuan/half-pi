package sandbox

import (
	"context"
	"os/exec"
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
