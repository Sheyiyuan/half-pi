package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeatbeltProfileProtectsWorkspaceDescendants(t *testing.T) {
	work := t.TempDir()
	readOnly := filepath.Join(work, "read-only")
	masked := filepath.Join(work, "masked")
	sb := Sandbox{
		cfg:  Config{WorkDir: work, ExtraReadOnly: []string{readOnly}, MaskedPaths: []string{masked}},
		info: Info{Mode: ModeWorkspaceWrite},
	}
	profile, err := sb.buildSeatbeltProfile()
	if err != nil {
		t.Fatal(err)
	}
	allow := strings.Index(profile, fmt.Sprintf(`(allow file-write* (subpath %q))`, work))
	readOnlyDeny := strings.Index(profile, fmt.Sprintf(`(deny file-write* (subpath %q))`, readOnly))
	maskDeny := strings.Index(profile, fmt.Sprintf(`(deny file-read* file-write* (subpath %q))`, masked))
	if allow < 0 || readOnlyDeny <= allow || maskDeny <= allow {
		t.Fatalf("workspace allowance must precede both deny rules:\n%s", profile)
	}
	if strings.Contains(profile, fmt.Sprintf(`(deny file-read* file-write* (subpath %q))`, readOnly)) {
		t.Fatalf("extra read-only path also denies reads:\n%s", profile)
	}
}

func TestSeatbeltProfileDeniesWritesAtCanonicalExtraReadOnlyPath(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(work, "alias")
	if err := os.Symlink(target, alias); errors.Is(err, fs.ErrPermission) {
		t.Skipf("symlink creation unavailable: %v", err)
	} else if err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	sb := Sandbox{
		cfg:  Config{WorkDir: work, ExtraReadOnly: []string{filepath.Join(alias, "future-dir")}},
		info: Info{Mode: ModeWorkspaceWrite},
	}
	profile, err := sb.buildSeatbeltProfile()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{alias, canonical} {
		want := fmt.Sprintf(`(deny file-write* (subpath %q))`, filepath.Join(path, "future-dir"))
		if !strings.Contains(profile, want) {
			t.Fatalf("profile missing %s:\n%s", want, profile)
		}
	}
}

func TestEscapeSeatbeltPath(t *testing.T) {
	if got := escapeSBPL(`/path/with\a"quote`); got != `/path/with\\a\"quote` {
		t.Fatalf("escaped path = %q", got)
	}
}
