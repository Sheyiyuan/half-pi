//go:build linux

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestUnifiedExecRealProcesses(t *testing.T) {
	root := t.TempDir()
	fixture := prepareProcessFixture(t, root)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveUnifiedExecModel(t, w, r)
	}))
	t.Cleanup(model.Close)
	config := strings.Replace(mindConfig(), "adapter = \"scripted\"\nscript_path = \"fixtures/face-e2e.json\"",
		fmt.Sprintf("adapter = \"openai\"\nbase_url = %q\napi_key = \"unified-exec-fixture\"", model.URL), 1)
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), config, 0600)

	const conversationID = "unified-exec-e2e"
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	group, err := db.UpsertGroup(fixture.workDir)
	if err == nil {
		err = db.CreateSession(group.ID, conversationID)
	}
	if err == nil {
		err = db.SetSessionMode(conversationID, "yolo")
	}
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("prepare YOLO conversation: %v, close: %v", err, closeErr)
	}

	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	mind := startTestProcess(t, "unified-mind", binaries.mind, fixture.workDir, fixture.home)
	ready := awaitReady(t, mind, func(value mindReady) bool { return value.Type == "mind.ready" })
	writeHandConfig(t, fixture.handConfig, ready.HandURL, fixture.handCredential, fixture.workDir, filepath.Join(root, "tasks"))
	// 显式关闭 OS 沙箱，固定验证无沙箱 Hand 在 yolo 模式下对 tty=true 的强制人工审批路径（不受宿主 bwrap 可用性影响）。
	handCfgBytes, err := os.ReadFile(fixture.handConfig)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, fixture.handConfig, string(handCfgBytes)+"\n[hand.sandbox]\nmode = \"danger-full-access\"\n", 0600)
	hand := startTestProcess(t, "unified-hand", binaries.hand, fixture.workDir, fixture.home, "--config", fixture.handConfig)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	for _, label := range []string{"face-a", "face-c"} {
		writeFaceConfig(t, fixture.faceConfig[label], ready.FaceURL, fixture.credentials[label], "headless")
	}
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "unified-face")
	approver := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-c"], "unified-approver")
	subscribe(t, approver, "subscribe-unified-approval", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	const requestID = "unified-exec-chat"
	face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: requestID, ConversationID: conversationID, Content: "exercise unified exec"})
	awaitAccepted(t, face, requestID, protocol.FaceOperationChat)
	pending := awaitApproval(t, approver, requestID, "exec_command")
	if pending.TargetNode != handID || pending.Reason != tools.InteractiveExecWarning {
		t.Fatalf("unexpected PTY approval: %+v", pending)
	}
	resolveApproval(t, approver, "allow-unified-tty", pending.ApprovalID)
	requireChatResult(t, awaitResult(t, face, requestID), "unified exec completed")
}

var unifiedSessionID = regexp.MustCompile(`session_id=([a-f0-9]{32}) running=true`)

func serveUnifiedExecModel(t *testing.T, w http.ResponseWriter, r *http.Request) {
	var request struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			ToolID  string `json:"tool_call_id"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
		t.Errorf("decode Unified Exec model request: %v", err)
		http.Error(w, "invalid fixture request", http.StatusBadRequest)
		return
	}
	last := request.Messages[len(request.Messages)-1]
	var sessionID string
	var received bool
	for _, message := range request.Messages {
		if message.ToolID == "unified-start" {
			match := unifiedSessionID.FindStringSubmatch(message.Content)
			if len(match) == 2 {
				sessionID = match[1]
			}
		}
		received = received || message.Role == "tool" && strings.Contains(message.Content, "received:from-mind")
	}
	call := func(id, name string, args map[string]any) map[string]any {
		args["hand_id"] = handID
		return pilotCall(t, id, name, args)
	}
	var message map[string]any
	switch {
	case last.Role == "user":
		message = call("unified-start", "exec_command", map[string]any{
			"command": `printf 'ready\n'; IFS= read -r line; printf 'received:%s\n' "$line"`, "yield_time_ms": 300,
		})
	case last.ToolID == "unified-start" && sessionID != "" && strings.Contains(last.Content, "ready"):
		message = call("unified-blocked", "write_stdin", map[string]any{"session_id": sessionID, "chars": "mkfs\n"})
	case last.ToolID == "unified-blocked" && strings.Contains(last.Content, "status=rejected") &&
		strings.Contains(last.Content, "blocked by security policy"):
		message = call("unified-feed", "write_stdin", map[string]any{"session_id": sessionID, "chars": "from-mind\n", "yield_time_ms": 300})
	case last.ToolID == "unified-feed" || strings.HasPrefix(last.ToolID, "unified-poll-"):
		if received && strings.Contains(last.Content, "running=false exit_code=0") {
			message = call("unified-durable-tty", "exec_command", map[string]any{
				"command": "echo invalid", "tty": true, "durable": true, "task_timeout_ms": 1000,
			})
		} else if strings.Contains(last.Content, "running=true") && len(request.Messages) < 16 {
			message = call(fmt.Sprintf("unified-poll-%d", len(request.Messages)), "write_stdin", map[string]any{
				"session_id": sessionID, "yield_time_ms": 300,
			})
		}
	case last.ToolID == "unified-durable-tty" && strings.Contains(last.Content, tools.DurableTTYError):
		message = call("unified-tty", "exec_command", map[string]any{"command": "test -t 0 && printf terminal-ready", "tty": true})
	case last.ToolID == "unified-tty" && strings.Contains(last.Content, "terminal-ready") &&
		strings.Contains(last.Content, "running=false exit_code=0"):
		message = map[string]any{"content": "unified exec completed"}
	}
	if message == nil {
		t.Errorf("unexpected Unified Exec model input %s: %q", last.ToolID, last.Content)
		http.Error(w, "unexpected fixture input", http.StatusBadRequest)
		return
	}
	key := "message"
	if request.Stream {
		key = "delta"
	}
	response := pilotJSON(t, map[string]any{"choices": []any{map[string]any{key: message}},
		"usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 25}})
	if request.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", response)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(w, response)
}
