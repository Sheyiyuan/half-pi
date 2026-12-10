//go:build !windows

package hand

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

func TestArtifactSourceRejectsFIFO(t *testing.T) {
	root := t.TempDir()
	fifo := filepath.Join(root, "stream")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	file, _, err := tools.OpenArtifactSource(root, fifo)
	if file != nil {
		file.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "普通文件") {
		t.Fatalf("opening FIFO = %v", err)
	}
}
