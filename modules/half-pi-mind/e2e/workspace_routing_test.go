//go:build !windows

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestWorkspaceRoutingRealProcessE2E(t *testing.T) {
	t.Parallel()
	const (
		secondID     = "phase3-second-hand"
		prompt       = "exercise workspace routing"
		followup     = "check the active workspace"
		answer       = "workspace tools done"
		file         = "phase3.txt"
		instructions = "phase3 workspace guidelines"
	)
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	secondCredential, err := db.AddHandCredential(secondID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	steps := []any{
		scriptStep("user", prompt, "", toolResponse("list", "hand", map[string]any{"action": "list"})),
		scriptStep("tool", "", "list", toolResponse("select", "hand", map[string]any{"action": "select", "hand_id": secondID})),
		scriptStep("tool", "", "select", toolResponse("schema", "hand", map[string]any{"action": "tool_schema", "tool": "read_file"})),
		scriptStep("tool", "", "schema", toolResponse("write", "write_file", map[string]any{"path": file, "content": "original"})),
		scriptStep("tool", "", "write", toolResponse("read", "read_file", map[string]any{"path": file, "hand_id": secondID})),
		scriptStep("tool", "", "read", toolResponse("edit", "edit_file", map[string]any{"path": file, "old_string": "original", "new_string": "edited"})),
		scriptStep("tool", "", "edit", toolResponse("exec", "exec_command", map[string]any{
			"hand_id": handID, "command": "printf first-hand > phase3-exec.txt",
		})),
		scriptStep("tool", "", "exec", map[string]any{"content": answer}),
		scriptStep("user", followup, "", map[string]any{"content": "workspace context loaded"}),
	}
	encoded, err := json.Marshal(map[string]any{"version": 1, "steps": steps})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "fixtures", "face-e2e.json"), string(encoded), 0600)
	mind := startTestProcess(t, "workspace-mind", binaries.mind, fixture.workDir, fixture.home)
	ready := awaitReady(t, mind, func(value mindReady) bool { return value.Type == "mind.ready" })

	for i, credential := range []*store.Credential{fixture.handCredential, secondCredential} {
		workDir := filepath.Join(root, credential.Label)
		if err := os.MkdirAll(workDir, 0700); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			writeFile(t, filepath.Join(workDir, "AGENTS.md"), instructions, 0600)
		}
		configPath := filepath.Join(workDir, "hand.toml")
		writeHandConfig(t, configPath, ready.HandURL, credential, workDir, filepath.Join(workDir, "tasks"))
		config, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, configPath, strings.Replace(string(config), `"write_file", "exec_command"`, `"write_file", "exec_command", "read_file", "edit_file"`, 1), 0600)
		process := startTestProcess(t, credential.Label, binaries.hand, workDir, fixture.home, "--config", configPath)
		awaitReady(t, process, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == credential.Label })
	}
	for _, label := range []string{"face-a", "face-c"} {
		writeFaceConfig(t, fixture.faceConfig[label], ready.FaceURL, fixture.credentials[label], "headless")
	}
	owner := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "workspace-owner")
	approver := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-c"], "workspace-approver")
	conversationID := createConversation(t, owner)
	subscribe(t, approver, "subscribe-workspace-approvals", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})

	const chatID = "workspace-chat"
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: chatID, ConversationID: conversationID, Content: prompt})
	awaitAccepted(t, owner, chatID, protocol.FaceOperationChat)
	for _, step := range []struct{ tool, target string }{
		{"write_file", secondID}, {"edit_file", secondID}, {"exec_command", handID},
	} {
		request := awaitApproval(t, approver, chatID, step.tool)
		if request.TargetNode != step.target {
			t.Fatalf("%s approval target = %q, want %q", step.tool, request.TargetNode, step.target)
		}
		resolveApproval(t, approver, "approve-"+step.tool, request.ApprovalID)
	}
	requireChatResult(t, awaitResult(t, owner, chatID), answer)
	requireChatResult(t, runChat(t, owner, "workspace-followup", conversationID, followup), "workspace context loaded")
	for path, want := range map[string]string{
		filepath.Join(root, secondID, file):            "edited",
		filepath.Join(root, handID, "phase3-exec.txt"): "first-hand",
	} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("file %s = %q, %v, want %q", path, data, err, want)
		}
	}
	snapshot := requestSnapshot(t, owner, "workspace-snapshot", conversationID)
	requireSnapshotContents(t, snapshot, prompt, answer, followup, "workspace context loaded")
	wire, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(wire), instructions) || strings.Contains(string(wire), "<workspace_instructions") {
		t.Fatal("workspace instructions leaked into Face history")
	}
	db, err = store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	history, err := db.GetMessages(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range history {
		if message.Content == followup {
			if !strings.Contains(message.ContextBlocks, instructions) || !strings.Contains(message.ContextBlocks, `<active_hand id="phase3-second-hand" status="online"`) {
				t.Fatalf("persisted workspace context = %q", message.ContextBlocks)
			}
			return
		}
	}
	t.Fatal("follow-up history missing")
}
