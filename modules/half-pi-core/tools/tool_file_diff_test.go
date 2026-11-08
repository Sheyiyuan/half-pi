package tools

import (
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func TestBuildFileDiffExistingFile(t *testing.T) {
	block, ok := buildFileDiff("internal/app.go", []byte("one\nold\nthree\n"), []byte("one\nnew\nthree\n"), true)
	if !ok || block.Kind != executor.ResultBlockDiff || block.Title != "internal/app.go" {
		t.Fatalf("block = %+v, ok=%t", block, ok)
	}
	for _, fragment := range []string{"--- internal/app.go", "+++ internal/app.go", "-old", "+new", " one", " three"} {
		if !strings.Contains(block.Content, fragment) {
			t.Fatalf("diff does not contain %q:\n%s", fragment, block.Content)
		}
	}
}

func TestBuildFileDiffNewBinarySameAndTruncated(t *testing.T) {
	created, ok := buildFileDiff("new.txt", nil, []byte("alpha\nbeta\n"), false)
	if !ok || !strings.Contains(created.Content, "--- /dev/null") || !strings.Contains(created.Content, "+alpha") {
		t.Fatalf("new file diff = %+v", created)
	}
	binary, ok := buildFileDiff("data.bin", []byte{0xff, 0xfe}, []byte{0xff, 0xfd}, true)
	if !ok || binary.Content != "Binary files differ\n" {
		t.Fatalf("binary diff = %+v", binary)
	}
	if _, ok := buildFileDiff("same.txt", []byte("same"), []byte("same"), true); ok {
		t.Fatal("unchanged content produced a diff block")
	}
	large, ok := buildFileDiff("large.txt", nil, []byte(strings.Repeat("added line with content\n", 100000)), false)
	if !ok || !large.Truncated || len(large.Content) > executor.MaxResultBlockBytes ||
		len(large.Warnings) != 1 || large.Warnings[0] != "diff_truncated" {
		t.Fatalf("large diff = bytes=%d truncated=%t warnings=%v", len(large.Content), large.Truncated, large.Warnings)
	}
}

func TestUnavailableDiffBlock(t *testing.T) {
	block := unavailableDiffBlock("nested/file.txt")
	if block.Content != "diff unavailable\n" || len(block.Warnings) != 1 || block.Warnings[0] != "diff_unavailable" {
		t.Fatalf("unavailable block = %+v", block)
	}
}
