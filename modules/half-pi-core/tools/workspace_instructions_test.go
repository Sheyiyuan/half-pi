package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReadWorkspaceInstructions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, workspaceInstructionsName)
	for _, tt := range []struct {
		input string
		want  string
	}{
		{" read before editing\n", " read before editing\n"},
		{"\xff", ""},
	} {
		if err := os.WriteFile(path, []byte(tt.input), 0600); err != nil {
			t.Fatal(err)
		}
		if got := ReadWorkspaceInstructions(root); got != tt.want {
			t.Errorf("instructions = %q, want %q", got, tt.want)
		}
	}
	content := strings.Repeat("界", 6000)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	got := ReadWorkspaceInstructions(root)
	prefix, noted := strings.CutSuffix(got, workspaceInstructionsTruncated)
	if !noted || len(got) > maxWorkspaceInstructionsBytes || !utf8.ValidString(got) || !strings.HasPrefix(content, prefix) {
		t.Fatal("oversize instructions were not truncated on a UTF-8 boundary")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := ReadWorkspaceInstructions(root); got != "" {
		t.Fatalf("AGENTS.md symlink returned %q", got)
	}
}
