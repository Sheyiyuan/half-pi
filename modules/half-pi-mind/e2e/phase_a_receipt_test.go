//go:build !windows

package e2e

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func enableLocalToolsInConfig(t *testing.T, fixture processFixture) {
	t.Helper()
	configPath := filepath.Join(fixture.home, ".half-pi", "config.toml")
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read Mind config: %v", err)
	}
	updated := strings.Replace(string(raw), "enabled = true\n", "enabled = true\nallow_local_tools = true\n", 1)
	if updated == string(raw) {
		t.Fatalf("could not inject allow_local_tools into Mind config")
	}
	writeFile(t, configPath, updated, 0600)
}

func TestChatReceiptRestartE2E(t *testing.T) {
	t.Parallel()
	binaries := buildTestBinaries(t, filepath.Join(t.TempDir(), "bin"))
	for _, state := range []protocol.FaceChatReceiptState{
		protocol.FaceChatReceiptInterrupted,
		protocol.FaceChatReceiptHistoryCommitted,
		protocol.FaceChatReceiptTerminal,
	} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			testChatReceiptRestart(t, binaries, state)
		})
	}
}

func testChatReceiptRestart(t *testing.T, binaries testBinaries, state protocol.FaceChatReceiptState) {
	const (
		requestID  = "phase-a-original-chat"
		userText   = "write the recovery marker"
		finalText  = "recovery marker saved"
		markerFile = "receipt-marker.txt"
	)
	fixture := prepareProcessFixture(t, t.TempDir())
	enableLocalToolsInConfig(t, fixture)
	fixtureJSON, err := json.Marshal(map[string]any{
		"version": 1,
		"steps": []any{
			scriptStep("user", userText, "", toolResponse("write-marker", "write_file", map[string]any{
				"path": markerFile, "content": "once", "hand_id": "local",
			})),
			scriptStep("tool", "", "write-marker", map[string]any{"content": finalText}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "fixtures", "face-e2e.json"), string(fixtureJSON), 0600)
	db, err := sql.Open("sqlite", fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 2000`); err != nil {
		t.Fatal(err)
	}
	if state == protocol.FaceChatReceiptHistoryCommitted {
		_, err = db.Exec(`CREATE TRIGGER phase_a_reject_terminal BEFORE UPDATE OF result_status ON face_chat_receipts
			WHEN NEW.request_id = 'phase-a-original-chat' AND NEW.result_status <> ''
			BEGIN SELECT RAISE(ABORT, 'phase A terminal commit fault'); END`)
		if err != nil {
			t.Fatal(err)
		}
	}

	mind := startReceiptMind(t, binaries, fixture)
	owner := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "receipt-origin")
	approver := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-c"], "receipt-approver")
	conversationID := createConversation(t, owner)
	subscribe(t, approver, "receipt-approval-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	request := protocol.FaceChat{RequestID: requestID, ConversationID: conversationID, Content: userText}
	owner.send(t, protocol.TypeFaceChat, request)
	awaitAccepted(t, owner, requestID, protocol.FaceOperationChat)
	requested := awaitEvent(t, approver, protocol.FaceEventApprovalRequested, func(event protocol.FaceEvent) bool {
		return event.RequestID == requestID
	})
	approval := decodeEventData[protocol.ApprovalRequest](t, requested)
	if approval.Tool != "write_file" || approval.ApprovalID == "" {
		t.Fatalf("local tool approval = %+v", approval)
	}
	owner.stop(t)
	if state != protocol.FaceChatReceiptInterrupted {
		resolveApproval(t, approver, "receipt-resolve", approval.ApprovalID)
		awaitReceiptCommit(t, db, requestID, state == protocol.FaceChatReceiptTerminal)
	}
	approver.stop(t)
	mind.forceStop()

	markerPath := filepath.Join(fixture.workDir, markerFile)
	before, fileErr := os.Stat(markerPath)
	if state == protocol.FaceChatReceiptInterrupted && !errors.Is(fileErr, os.ErrNotExist) {
		t.Fatalf("interrupted Chat tool ran before authorization: %v", fileErr)
	}
	if state != protocol.FaceChatReceiptInterrupted && fileErr != nil {
		t.Fatalf("completed Chat tool marker: %v", fileErr)
	}

	mind = startReceiptMind(t, binaries, fixture)
	owner = startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "receipt-reconnected")
	owner.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID: "receipt-capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureChatReceipts)},
	})
	awaitAccepted(t, owner, "receipt-capabilities", protocol.FaceOperationCapabilitiesGet)
	capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](awaitResult(t, owner, "receipt-capabilities").Data)
	if err != nil || !containsFaceFeature(capabilities.Features, protocol.FaceFeatureChatReceipts) {
		t.Fatalf("receipt capability = %+v, %v", capabilities, err)
	}
	owner.send(t, protocol.TypeFaceChatReceiptGet, protocol.FaceChatReceiptGet{
		RequestID: "query-receipt", ConversationID: conversationID, TargetRequestID: requestID,
	})
	awaitAccepted(t, owner, "query-receipt", protocol.FaceOperationChatReceiptGet)
	result := awaitResult(t, owner, "query-receipt")
	requireSuccessfulResult(t, result, protocol.FaceOperationChatReceiptGet)
	receipt, err := protocol.StrictDecode[protocol.ChatReceiptGetResult](result.Data)
	if err != nil || receipt.State != state || receipt.TargetRequestID != requestID {
		t.Fatalf("receipt after restart = %+v, %v, want %s", receipt, err, state)
	}

	owner.send(t, protocol.TypeFaceChat, request)
	if state == protocol.FaceChatReceiptTerminal {
		if receipt.Result == nil {
			t.Fatal("terminal receipt omitted the command result")
		}
		requireChatResult(t, *receipt.Result, finalText)
		requireChatResult(t, awaitResult(t, owner, requestID), finalText)
	} else if replay := awaitFaceError(t, owner, requestID); replay.Code != protocol.FaceErrorRequestInProgress {
		t.Fatalf("uncertain replay = %+v", replay)
	}
	snapshot := requestSnapshot(t, owner, "receipt-snapshot", conversationID)
	inputs, checkpointFound := 0, false
	for _, message := range snapshot.Messages {
		if message.Role == "user" && message.Content == userText {
			inputs++
		}
		if message.Seq == receipt.HistorySeq && message.Role == "assistant" && message.Content == finalText {
			checkpointFound = true
		}
	}
	if inputs != 1 || checkpointFound != (state != protocol.FaceChatReceiptInterrupted) {
		t.Fatalf("inputs = %d, durable final message = %t, receipt = %+v", inputs, checkpointFound, receipt)
	}
	if before != nil {
		after, err := os.Stat(markerPath)
		if err != nil || !after.ModTime().Equal(before.ModTime()) {
			t.Fatalf("replay modified the tool marker: %v", err)
		}
	}
	owner.stop(t)
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop restarted Mind: %v\n%s", err, mind.diagnostics())
	}
}

func startReceiptMind(t *testing.T, binaries testBinaries, fixture processFixture) *testProcess {
	t.Helper()
	mind := startTestProcess(t, "receipt-mind", binaries.mind, fixture.workDir, fixture.home)
	ready := awaitReady(t, mind, func(value mindReady) bool { return value.Type == "mind.ready" })
	for _, label := range []string{"face-a", "face-c"} {
		writeFaceConfig(t, fixture.faceConfig[label], ready.FaceURL, fixture.credentials[label], "headless")
	}
	return mind
}

func awaitReceiptCommit(t *testing.T, db *sql.DB, requestID string, terminal bool) {
	t.Helper()
	deadline := time.Now().Add(processWaitTimeout)
	for time.Now().Before(deadline) {
		var historySeq, completedAt int64
		err := db.QueryRow(`SELECT history_seq, completed_at FROM face_chat_receipts WHERE request_id = ?`, requestID).Scan(&historySeq, &completedAt)
		if err != nil {
			t.Fatalf("read receipt checkpoint: %v", err)
		}
		if historySeq > 0 && (completedAt > 0) == terminal {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("receipt %s did not commit the expected checkpoint, terminal = %t", requestID, terminal)
}
