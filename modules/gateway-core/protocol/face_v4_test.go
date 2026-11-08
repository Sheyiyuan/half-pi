package protocol

import (
	"encoding/json"
	"testing"
)

const testV4Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func TestFaceV4CommandsReferencesAndResults(t *testing.T) {
	commands := []struct {
		typ     string
		payload any
	}{
		{TypeFaceHandSelect, FaceHandSelect{RequestID: "hand", ConversationID: "conversation", HandID: "laptop"}},
		{TypeFacePathComplete, FacePathComplete{RequestID: "path", DraftID: "draft", HandID: "laptop", Directory: "src", Prefix: "app"}},
		{TypeFaceSkillList, FaceSkillList{RequestID: "skill", ConversationID: "conversation", Prefix: "go"}},
		{TypeFaceSkillList, FaceSkillList{RequestID: "skill-draft", DraftID: "draft", Prefix: "go"}},
		{TypeFaceTaskResult, FaceTaskResult{RequestID: "result", ConversationID: "conversation", TaskID: "task"}},
		{TypeFaceChat, FaceChat{
			RequestID: "chat", ConversationID: "conversation", Content: "check @src/app.go with $go-review",
			PathReferences:  []FacePathReference{{Token: "@src/app.go", HandID: "laptop", Path: "src/app.go"}},
			SkillReferences: []FaceSkillReference{{Name: "go-review", Revision: 2, Digest: testV4Digest}},
		}},
		// 手工输入的名称没有本地快照：revision/digest 留空由 Mind 在 admission 时解析。
		{TypeFaceChat, FaceChat{
			RequestID: "chat-manual", ConversationID: "conversation", Content: "$go-review",
			SkillReferences: []FaceSkillReference{{Name: "go-review"}},
		}},
	}
	for _, command := range commands {
		raw, err := json.Marshal(command.payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateFacePayload(command.typ, raw); err != nil {
			t.Errorf("valid %s rejected: %v", command.typ, err)
		}
	}

	diff := "--- app.go\n+++ app.go\n-old\n+new\n"
	results := []struct {
		operation FaceOperation
		value     any
	}{
		{FaceOperationHandSelect, HandSelectResult{ConversationID: "conversation", ActiveHand: "laptop"}},
		{FaceOperationPathComplete, PathCompleteResult{HandID: "laptop", Directory: "src", Candidates: []PathCandidate{{Path: "src/internal", Name: "internal", IsDir: true}, {Path: "src/app.go", Name: "app.go", Size: 42}}}},
		{FaceOperationSkillList, SkillListResult{Skills: []SkillSummary{{Name: "go-review", Description: "Review Go", Revision: 2, Digest: testV4Digest}}}},
		{FaceOperationTaskResult, TaskResultResult{TaskID: "task", Blocks: []ToolResultBlock{{Kind: ToolResultBlockDiff, Title: "app.go", Content: diff, Bytes: len(diff)}}}},
	}
	for _, result := range results {
		raw, err := json.Marshal(result.value)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateFaceResultData(result.operation, raw); err != nil {
			t.Errorf("valid %s result rejected: %v", result.operation, err)
		}
	}
}

func TestFaceV4RejectsMalformedReferencesAndBlocks(t *testing.T) {
	invalidCommands := []struct {
		typ string
		raw string
	}{
		{TypeFacePathComplete, `{"request_id":"path","conversation_id":"conversation","draft_id":"draft","hand_id":"laptop"}`},
		{TypeFacePathComplete, `{"request_id":"path","draft_id":"draft","hand_id":"laptop","directory":"../escape"}`},
		{TypeFacePathComplete, `{"request_id":"path","draft_id":"draft","hand_id":"laptop","prefix":"a/b"}`},
		{TypeFaceSkillList, `{"request_id":"skill","conversation_id":"conversation","unknown":true}`},
		{TypeFaceSkillList, `{"request_id":"skill"}`},
		{TypeFaceSkillList, `{"request_id":"skill","conversation_id":"conversation","draft_id":"draft"}`},
		{TypeFaceChat, `{"request_id":"chat","conversation_id":"conversation","content":"@file","path_references":[{"token":"@missing","hand_id":"laptop","path":"file"}]}`},
		{TypeFaceChat, `{"request_id":"chat","conversation_id":"conversation","content":"@file","path_references":[{"token":"@file","hand_id":"laptop","path":"/absolute"}]}`},
		{TypeFaceChat, `{"request_id":"chat","conversation_id":"conversation","content":"$skill","skill_references":[{"name":"skill","revision":0,"digest":"sha256:bad"}]}`},
		{TypeFaceChat, `{"request_id":"chat","conversation_id":"conversation","content":"$skill","skill_references":[{"name":"skill","revision":2,"digest":""}]}`},
		{TypeFaceChat, `{"request_id":"chat","conversation_id":"conversation","content":"$skill","skill_references":[{"name":"sk\u001bill"}]}`},
	}
	for _, test := range invalidCommands {
		if err := ValidateFacePayload(test.typ, json.RawMessage(test.raw)); err == nil {
			t.Errorf("invalid %s accepted: %s", test.typ, test.raw)
		}
	}

	fileList := `[{"path":"src","name":"src","is_dir":true}]`
	invalidBlocks := []string{
		`{"task_id":"task","blocks":[{"kind":"raw","content":"{}","bytes":2}]}`,
		`{"task_id":"task","blocks":[{"kind":"diff","content":"abc","bytes":2}]}`,
		`{"task_id":"task","blocks":[{"kind":"diff","content":"abc","bytes":4}]}`,
		`{"task_id":"task","blocks":[{"kind":"file_list","content":"{}","bytes":2}]}`,
		`{"task_id":"task","blocks":[{"kind":"diff","content":"abc","bytes":3,"warnings":[""]}]}`,
	}
	for _, raw := range invalidBlocks {
		if err := ValidateFaceResultData(FaceOperationTaskResult, json.RawMessage(raw)); err == nil {
			t.Errorf("invalid block accepted: %s", raw)
		}
	}
	valid, err := json.Marshal(TaskResultResult{TaskID: "task", Blocks: []ToolResultBlock{{
		Kind: ToolResultBlockFileList, Content: fileList, Bytes: len(fileList),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateFaceResultData(FaceOperationTaskResult, valid); err != nil {
		t.Fatalf("valid file list block rejected: %v: %s", err, valid)
	}
}

func TestFaceV4RejectsControlCharactersInPaths(t *testing.T) {
	for _, value := range []string{"a\x1bb", "a\nb", "a\tb", "a\x00b", "a\rb"} {
		if ValidFaceRelativePath(value) {
			t.Errorf("relative path accepted control characters: %q", value)
		}
		if ValidFacePathName(value) {
			t.Errorf("path name accepted control characters: %q", value)
		}
	}
	for _, value := range []string{"src/app.go", "目录/文件.md"} {
		if !ValidFaceRelativePath(value) {
			t.Errorf("relative path rejected %q", value)
		}
	}
	if !ValidFacePathName("app.go") || ValidFacePathName("a/b") || ValidFacePathName("") {
		t.Fatal("path name validation is incorrect")
	}
}
