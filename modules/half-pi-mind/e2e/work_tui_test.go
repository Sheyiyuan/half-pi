//go:build !windows

package e2e

import (
	"fmt"
	"path/filepath"
	"testing"
)

func checkTUIWorkPaused(t *testing.T, binaries testBinaries, fixture processFixture, faceURL, conversationID, workID, conclusion string) {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "face.toml")
	writeFaceConfig(t, configPath, faceURL, fixture.credentials["face-a"], "tui")
	tui := startTTYTestProcess(t, "work-tui", binaries.face, fixture.workDir, fixture.home, "--config", configPath)
	awaitOutputContains(t, tui, "ready")
	if _, err := fmt.Fprintf(tui.stdin, "/open %s\r", conversationID); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "Delegation E2E")
	if _, err := fmt.Fprint(tui.stdin, "/works\r"); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "taken over · "+workID, "r resume")
	if _, err := fmt.Fprint(tui.stdin, "\r"); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "[detail]", conclusion)
	if _, err := fmt.Fprint(tui.stdin, "\x1b"); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "[list]")
	if _, err := fmt.Fprint(tui.stdin, "\x1b"); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "│Chat")
	if _, err := fmt.Fprint(tui.stdin, "\x03\x03"); err != nil {
		t.Fatal(err)
	}
	if err := tui.wait(processWaitTimeout); err != nil {
		t.Fatalf("stop Work TUI: %v\n%s", err, tui.diagnostics())
	}
}
