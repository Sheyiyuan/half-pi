package facegateway

import (
	"encoding/json"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func TestCompletionCandidatesDropUnsafeRemotePaths(t *testing.T) {
	content := `[
		{"path":"src","name":"src","is_dir":true},
		{"path":"/etc/passwd","name":"passwd"},
		{"path":"../escape","name":"escape"},
		{"path":"evil\u001b[31m","name":"evil\u001b[31m"},
		{"path":"new\nline","name":"new\nline"},
		{"path":"app.go","name":"app.go","size":42}
	]`
	candidates, ok := completionCandidates([]executor.ResultBlock{{
		Kind: executor.ResultBlockFileList, Content: content,
	}})
	if !ok {
		t.Fatal("valid block was rejected")
	}
	if len(candidates) != 2 || candidates[0].Path != "src" || candidates[1].Path != "app.go" {
		t.Fatalf("filtered candidates = %+v", candidates)
	}
}

func TestCompletionCandidatesRejectMalformedBlock(t *testing.T) {
	if _, ok := completionCandidates([]executor.ResultBlock{{Kind: executor.ResultBlockDiff, Content: "{}"}}); ok {
		t.Fatal("diff block was treated as a file list")
	}
	raw, err := json.Marshal([]map[string]any{{"path": "a", "name": "a", "size": -1}})
	if err != nil {
		t.Fatal(err)
	}
	if candidates, ok := completionCandidates([]executor.ResultBlock{{Kind: executor.ResultBlockFileList, Content: string(raw)}}); !ok || len(candidates) != 0 {
		t.Fatalf("negative size candidates = %+v, %t", candidates, ok)
	}
}
