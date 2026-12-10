//go:build !windows

package artifact

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArtifactStoragePermissions(t *testing.T) {
	svc, _, dir := newArtifactService(t, Options{GCInterval: -1})
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "result.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := svc.PublishLocal(t.Context(), Binding{
		ConversationID: "conv", PrincipalID: "face", Path: "result.txt",
	}, workDir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{
		dir:                         0700,
		filepath.Join(dir, tempDir): 0700,
		filepath.Join(dir, receipt.ArtifactID[4:6]):                          0700,
		filepath.Join(dir, filepath.FromSlash(blobPath(receipt.ArtifactID))): 0600,
	} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("permissions on %s = %o, want %o", name, got, want)
		}
	}
}
