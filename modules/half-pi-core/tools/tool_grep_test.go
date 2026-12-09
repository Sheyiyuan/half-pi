package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrepModesPagingAndGitignore(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		".gitignore":        "# a comment\n*.txt\n!keep.txt\nignored/\n/root.go\na/**/skip?.go\n",
		"a/.gitignore":      "/local.go\n!restore.txt\n",
		"keep.txt":          "before\nNEEDLE42\nafter\nneedle43\n",
		"a/restore.txt":     "NEEDLE42\n",
		"a/root.go":         "NEEDLE42\n",
		"a/deep/b/skip1.go": "NEEDLE42\n",
		"a/skip2.go":        "NEEDLE42\n",
		"a/local.go":        "NEEDLE42\n",
		"other.txt":         "NEEDLE42\n",
		"root.go":           "NEEDLE42\n",
		"ignored/item.go":   "NEEDLE42\n",
		"node_modules/lib":  "NEEDLE42\n",
		".git/config":       "NEEDLE42\n",
		"binary.go":         "NEEDLE42\x00\n",
		"unmatched.go":      "hello world\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		putToolTestFile(t, path, content)
	}
	args := map[string]any{"path": root, "pattern": "needle[0-9]+", "regex": true, "case_insensitive": true}
	result := runTool(t, "grep", args)
	want := strings.Join([]string{filepath.Join(root, "a", "restore.txt"), filepath.Join(root, "a", "root.go"), filepath.Join(root, "keep.txt"), ""}, "\n")
	if !result.Success || result.Output != want {
		t.Fatalf("grep files = %q, %s, want %q", result.Output, result.Error, want)
	}
	args["offset"], args["head_limit"] = 1, 1
	result = runTool(t, "grep", args)
	if !result.Success || !strings.HasPrefix(result.Output, filepath.Join(root, "a", "root.go")+"\n") || !strings.Contains(result.Output, "offset=2") {
		t.Fatalf("grep page = %+v", result)
	}
	delete(args, "offset")
	delete(args, "head_limit")
	args["include"], args["output_mode"] = "keep.txt", "count"
	result = runTool(t, "grep", args)
	if !result.Success || result.Output != filepath.Join(root, "keep.txt")+":2\n" {
		t.Fatalf("grep count = %+v", result)
	}
	args["output_mode"], args["context_lines"], args["head_limit"] = "content", 1, 1
	result = runTool(t, "grep", args)
	for _, want := range []string{"-1-before", ":2:NEEDLE42", "-3-after", "offset=1"} {
		if !result.Success || !strings.Contains(result.Output, want) {
			t.Fatalf("grep content missing %q: %+v", want, result)
		}
	}
	args["context_lines"], args["offset"] = 0, 1
	result = runTool(t, "grep", args)
	if !result.Success || !strings.Contains(result.Output, ":4:needle43") || strings.Contains(result.Output, "after") {
		t.Fatalf("grep content page = %+v", result)
	}
}

func TestGrepSearchesLargeTextFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.txt")
	putToolTestFile(t, path, strings.Repeat("padding\n", 150000)+"match\n")
	got := runTool(t, "grep", map[string]any{"path": path, "pattern": "match", "output_mode": "count"})
	if !got.Success || got.Output != path+":1\n" {
		t.Fatalf("large file search = %+v", got)
	}
}
