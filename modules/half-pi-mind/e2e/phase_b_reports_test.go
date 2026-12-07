//go:build !windows

package e2e

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestReportsRealProcessE2E(t *testing.T) {
	t.Parallel()
	binaries := buildTestBinaries(t, filepath.Join(t.TempDir(), "bin"))
	for _, window := range []string{"face-away", "hand-offline", "mind-restart"} {
		t.Run(window, func(t *testing.T) {
			t.Parallel()
			testTaskReportProcess(t, binaries, window)
		})
	}
	for _, window := range []string{"approval-crash", "approval-shutdown"} {
		t.Run(window, func(t *testing.T) {
			t.Parallel()
			testApprovalReportProcess(t, binaries, window == "approval-shutdown")
		})
	}
}

func testTaskReportProcess(t *testing.T, binaries testBinaries, window string) {
	const requestID = "phase-b-build"
	const execution = "report-executions"
	const output = "phase-b-build-output"
	const release = "release-report-build"
	const toolID = "start-report-build"
	const prompt = "build and report from the Hand"
	const answer = "build accepted"
	root := t.TempDir()
	fixture := prepareProcessFixture(t, root)
	tasksDir := filepath.Join(root, "report-hand-tasks")
	command := fmt.Sprintf("printf 'start\\n' >> %s; while [ ! -f %s ]; do sleep 0.05; done; printf '%s\\n'", execution, release, output)
	writeReportScript(t, fixture, scriptStep("user", prompt, "", toolResponse(toolID, "use_hand", map[string]any{
		"hand_id": handID, "tool": "exec_command", "confirm": true, "background": true,
		"task_timeout_ms": 45000, "args": map[string]any{"command": command},
	})), scriptStep("tool", "", toolID, map[string]any{"content": answer}))
	stopMind, ready := startReportMind(t, binaries, fixture)
	relay := newReportRelay(t, ready.Address)
	writeHandConfig(t, fixture.handConfig, relay.wsURL(), fixture.handCredential, fixture.workDir, tasksDir)
	hand := startTestProcess(t, "report-hand", binaries.hand, fixture.workDir, fixture.home, "--config", fixture.handConfig)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	owner := startReportFace(t, binaries, fixture, "face-a")
	approver := startReportFace(t, binaries, fixture, "face-c")
	conversationID := createConversation(t, owner)
	subscribe(t, approver, "report-approve-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: requestID, ConversationID: conversationID, Content: prompt})
	awaitAccepted(t, owner, requestID, protocol.FaceOperationChat)
	approval := awaitApproval(t, approver, requestID, "exec_command")
	resolveApproval(t, approver, "report-allow", approval.ApprovalID)
	requireChatResult(t, awaitResult(t, owner, requestID), answer)
	executionPath := filepath.Join(fixture.workDir, execution)
	awaitReportCondition(t, "Hand started the build", func() bool {
		value, err := os.ReadFile(executionPath)
		return err == nil && string(value) == "start\n"
	})
	database := openReportTestDB(t, fixture.database)
	modelRequests := reportModelRequests(t, database, conversationID)
	if modelRequests != 2 {
		t.Fatalf("model requests before report = %d, want 2", modelRequests)
	}
	owner.stop(t)
	approver.stop(t)

	var live *faceClient
	if window == "hand-offline" {
		live = startReportFace(t, binaries, fixture, "face-b")
		subscribe(t, live, "report-live-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventReportChanged})
	}
	if window != "face-away" {
		relay.forwardTo("")
	}
	writeFile(t, filepath.Join(fixture.workDir, release), "release\n", 0600)
	if window != "face-away" {
		handDB := openReportTestDB(t, filepath.Join(tasksDir, "tasks.db"))
		awaitReportCondition(t, "Hand committed its terminal state while offline", func() bool {
			var status protocol.TaskStatus
			return handDB.QueryRow(`SELECT status FROM tasks WHERE id = ?`, approval.RunID).Scan(&status) == nil && status == protocol.TaskSucceeded
		})
		if count := reportRows(t, database, conversationID); count != 0 {
			t.Fatalf("Mind has %d reports before an authoritative status response", count)
		}
		if window == "mind-restart" {
			stopMind.forceStop()
			stopMind, ready = startReportMind(t, binaries, fixture)
		}
		relay.forwardTo(ready.Address)
		awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	}
	awaitReportCondition(t, "Mind committed a report without a task.get trigger", func() bool {
		return reportRows(t, database, conversationID) == 1
	})
	if window == "mind-restart" {
		// No Face received a hint. Restart again to verify that the report itself survives.
		relay.forwardTo("")
		stopMind.forceStop()
		stopMind, ready = startReportMind(t, binaries, fixture)
		relay.forwardTo(ready.Address)
	}
	if live == nil {
		live = startReportFace(t, binaries, fixture, "face-b")
	}
	owner = startReportFace(t, binaries, fixture, "face-a")
	first := requireSingleReport(t, owner, conversationID)
	second := requireSingleReport(t, live, conversationID)
	if first.ReportID == "" || first.ReportID != second.ReportID || first.SubjectID != approval.RunID || first.SubjectKind != protocol.FaceReportSubjectTask ||
		first.Outcome != protocol.FaceReportOutcomeSucceeded || first.NeedsAction {
		t.Fatalf("task reports = %+v and %+v", first, second)
	}
	if window == "hand-offline" {
		event := awaitEvent(t, live, protocol.FaceEventReportChanged, func(event protocol.FaceEvent) bool {
			data, err := protocol.StrictDecode[protocol.FaceReportChangedEventData](event.Data)
			return err == nil && data.ReportID == first.ReportID && data.SubjectKind == protocol.FaceReportSubjectTask
		})
		if event.ConversationID != conversationID {
			t.Fatalf("report hint conversation = %q", event.ConversationID)
		}
	}
	if window == "mind-restart" {
		awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	}
	owner.send(t, protocol.TypeFaceTaskLog, protocol.FaceTaskLog{
		RequestID: "read-report-evidence", ConversationID: conversationID, TaskID: first.SubjectID, Limit: 4096,
	})
	awaitAccepted(t, owner, "read-report-evidence", protocol.FaceOperationTaskLog)
	logResult := awaitResult(t, owner, "read-report-evidence")
	requireSuccessfulResult(t, logResult, protocol.FaceOperationTaskLog)
	log, err := protocol.StrictDecode[protocol.TaskLogResult](logResult.Data)
	if err != nil || !strings.Contains(string(log.Data), output) {
		t.Fatalf("task evidence = %+v, %v", log, err)
	}
	value, err := os.ReadFile(executionPath)
	if err != nil || string(value) != "start\n" {
		t.Fatalf("Hand execution markers = %q, %v", value, err)
	}
	if rows, calls := reportRows(t, database, conversationID), reportModelRequests(t, database, conversationID); rows != 1 || calls != modelRequests {
		t.Fatalf("report rows = %d; model requests = %d, started with %d", rows, calls, modelRequests)
	}
	owner.stop(t)
	live.stop(t)
	if window == "face-away" {
		checkTUIReport(t, binaries, fixture, ready.WSURL, conversationID)
	}
	if err := hand.interruptAndWait(); err != nil {
		t.Fatalf("stop Hand: %v\n%s", err, hand.diagnostics())
	}
	if err := stopMind.interruptAndWait(); err != nil {
		t.Fatalf("stop Mind: %v\n%s", err, stopMind.diagnostics())
	}
}

func checkTUIReport(t *testing.T, binaries testBinaries, fixture processFixture, wsURL, conversationID string) {
	t.Helper()
	configPath := fixture.faceConfig["face-b"]
	writeFaceConfig(t, configPath, wsURL, fixture.credentials["face-b"], "tui")
	tui := startTTYTestProcess(t, "report-tui", binaries.face, fixture.workDir, fixture.home, "--config", configPath)
	awaitOutputContains(t, tui, "ready")
	if _, err := fmt.Fprintf(tui.stdin, "/open %s\r", conversationID); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "Task succeeded")
	if _, err := fmt.Fprint(tui.stdin, "\x03\x03"); err != nil {
		t.Fatal(err)
	}
	if err := tui.wait(processWaitTimeout); err != nil {
		t.Fatalf("stop report TUI: %v\n%s", err, tui.diagnostics())
	}
}

func testApprovalReportProcess(t *testing.T, binaries testBinaries, shutdown bool) {
	const requestID = "phase-b-approval"
	const prompt = "write after approval"
	fixture := prepareProcessFixture(t, t.TempDir())
	writeReportScript(t, fixture, scriptStep("user", prompt, "", toolResponse("needs-approval", "write_file", map[string]any{
		"path": "unapproved.txt", "content": "blocked until approved",
	})))
	mind, _ := startReportMind(t, binaries, fixture)
	owner := startReportFace(t, binaries, fixture, "face-a")
	approver := startReportFace(t, binaries, fixture, "face-c")
	conversationID := createConversation(t, owner)
	subscribe(t, approver, "report-approval-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: requestID, ConversationID: conversationID, Content: prompt})
	awaitAccepted(t, owner, requestID, protocol.FaceOperationChat)
	event := awaitEvent(t, approver, protocol.FaceEventApprovalRequested, func(event protocol.FaceEvent) bool {
		return event.RequestID == requestID
	})
	approval := decodeEventData[protocol.ApprovalRequest](t, event)
	owner.stop(t)
	approver.stop(t)
	if shutdown {
		if err := mind.interruptAndWait(); err != nil {
			t.Fatalf("stop Mind: %v\n%s", err, mind.diagnostics())
		}
	} else {
		mind.forceStop()
	}
	mind, _ = startReportMind(t, binaries, fixture)
	owner = startReportFace(t, binaries, fixture, "face-a")
	approver = startReportFace(t, binaries, fixture, "face-c")
	report := requireSingleReport(t, approver, conversationID)
	if report.SubjectID != approval.ApprovalID || report.SubjectKind != protocol.FaceReportSubjectApproval ||
		report.Outcome != protocol.FaceReportOutcomeInterrupted || !report.NeedsAction {
		t.Fatalf("interrupted approval report = %+v", report)
	}
	if page := listProcessReports(t, owner, conversationID); len(page.Reports) != 0 {
		t.Fatalf("approval report leaked to a Face without approve: %+v", page)
	}
	if _, err := os.Stat(filepath.Join(fixture.workDir, "unapproved.txt")); !os.IsNotExist(err) {
		t.Fatalf("unapproved tool was allowed to write: %v", err)
	}
	owner.stop(t)
	approver.stop(t)
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop restarted Mind: %v\n%s", err, mind.diagnostics())
	}
}

func writeReportScript(t *testing.T, fixture processFixture, steps ...map[string]any) {
	t.Helper()
	fixtureJSON, err := json.Marshal(map[string]any{"version": 1, "steps": steps})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "fixtures", "face-e2e.json"), string(fixtureJSON), 0600)
}

func startReportMind(t *testing.T, binaries testBinaries, fixture processFixture) (*testProcess, mindReady) {
	t.Helper()
	mind := startTestProcess(t, "report-mind", binaries.mind, fixture.workDir, fixture.home)
	ready := awaitReady(t, mind, func(value mindReady) bool { return value.Type == "mind.ready" })
	for label, credential := range fixture.credentials {
		writeFaceConfig(t, fixture.faceConfig[label], ready.WSURL, credential, "headless")
	}
	return mind, ready
}

func startReportFace(t *testing.T, binaries testBinaries, fixture processFixture, label string) *faceClient {
	t.Helper()
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig[label], label)
	face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID: "report-capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureReports)},
	})
	awaitAccepted(t, face, "report-capabilities", protocol.FaceOperationCapabilitiesGet)
	result := awaitResult(t, face, "report-capabilities")
	requireSuccessfulResult(t, result, protocol.FaceOperationCapabilitiesGet)
	capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
	if err != nil || !containsFaceFeature(capabilities.Features, protocol.FaceFeatureReports) {
		t.Fatalf("report capabilities = %+v, %v", capabilities, err)
	}
	return face
}

func requireSingleReport(t *testing.T, face *faceClient, conversationID string) protocol.FaceReport {
	t.Helper()
	page := listProcessReports(t, face, conversationID)
	if len(page.Reports) != 1 || page.HasMore {
		t.Fatalf("expected one report, got %+v", page)
	}
	return page.Reports[0]
}

func listProcessReports(t *testing.T, face *faceClient, conversationID string) protocol.FaceReportListResult {
	t.Helper()
	face.send(t, protocol.TypeFaceReportList, protocol.FaceReportList{RequestID: "read-reports", ConversationID: conversationID})
	awaitAccepted(t, face, "read-reports", protocol.FaceOperationReportList)
	result := awaitResult(t, face, "read-reports")
	requireSuccessfulResult(t, result, protocol.FaceOperationReportList)
	page, err := protocol.StrictDecode[protocol.FaceReportListResult](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func openReportTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 2000`); err != nil {
		t.Fatal(err)
	}
	return db
}

func reportRows(t *testing.T, db *sql.DB, conversationID string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM conversation_reports WHERE conversation_id = ?`, conversationID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func reportModelRequests(t *testing.T, db *sql.DB, conversationID string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE conversation_id = ? AND action_kind = 'model_request'`, conversationID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func awaitReportCondition(t *testing.T, name string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(processWaitTimeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", name)
}
