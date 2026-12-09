//go:build !windows

package e2e

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestReportsRealProcessE2E(t *testing.T) {
	t.Parallel()
	binaries := buildTestBinaries(t, filepath.Join(t.TempDir(), "bin"))
	for _, window := range []string{"face-away", "hand-offline", "mind-restart", "terminal-write-retry"} {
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
	t.Run("four-hand-reconcile-latency", func(t *testing.T) {
		t.Parallel()
		testTaskReportLatency(t, binaries)
	})
}

func testTaskReportLatency(t *testing.T, binaries testBinaries) {
	const requestID, toolID = "phase-b-latency", "report-latency-tool"
	const prompt, answer = "build on four Hands", "four builds accepted"
	const release = "release-latency-builds"
	root := t.TempDir()
	fixture := prepareProcessFixture(t, root)
	credentials := []*store.Credential{fixture.handCredential}
	credentialStore, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 4; i++ {
		credential, err := credentialStore.AddHandCredential(fmt.Sprintf("report-latency-hand-%d", i))
		if err != nil {
			_ = credentialStore.Close()
			t.Fatal(err)
		}
		credentials = append(credentials, credential)
	}
	if err := credentialStore.Close(); err != nil {
		t.Fatal(err)
	}
	var calls []any
	for i, credential := range credentials {
		command := fmt.Sprintf("printf 'start\\n' >> %s.started; while [ ! -f %s ]; do sleep 0.05; done", credential.Label, release)
		calls = append(calls, map[string]any{
			"id": fmt.Sprintf("%s-%d", toolID, i), "name": "use_hand", "args": map[string]any{
				"hand_id": credential.Label, "tool": "exec_command", "confirm": true, "background": true,
				"task_timeout_ms": 45000, "args": map[string]any{"command": command},
			},
		})
	}
	writeReportScript(t, fixture, scriptStep("user", prompt, "", map[string]any{"tool_calls": calls}),
		scriptStep("tool", "", toolID+"-3", map[string]any{"content": answer}))
	mind, ready := startReportMind(t, binaries, fixture)
	var hands []*testProcess
	for _, credential := range credentials {
		config := filepath.Join(root, credential.Label+".toml")
		writeHandConfig(t, config, ready.HandURL, credential, fixture.workDir, filepath.Join(root, credential.Label+"-tasks"))
		hand := startTestProcess(t, credential.Label, binaries.hand, fixture.workDir, fixture.home, "--config", config)
		awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == credential.Label })
		hands = append(hands, hand)
	}
	owner := startReportFace(t, binaries, fixture, "face-a")
	approver := startReportFace(t, binaries, fixture, "face-c")
	conversationID := createConversation(t, owner)
	subscribe(t, approver, "latency-approve-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: requestID, ConversationID: conversationID, Content: prompt})
	awaitAccepted(t, owner, requestID, protocol.FaceOperationChat)
	var runIDs []string
	for i := range credentials {
		request := awaitApproval(t, approver, requestID, "exec_command")
		resolveApproval(t, approver, fmt.Sprintf("latency-allow-%d", i), request.ApprovalID)
		runIDs = append(runIDs, request.RunID)
	}
	requireChatResult(t, awaitResult(t, owner, requestID), answer)
	owner.stop(t)
	approver.stop(t)
	database := openReportTestDB(t, fixture.database)
	awaitReportCondition(t, "all four running tasks have been polled", func() bool {
		var count int
		return database.QueryRow(`SELECT COUNT(*) FROM remote_tasks WHERE session_id = ? AND status = ? AND reconcile_at > 0`,
			conversationID, protocol.TaskRunning).Scan(&count) == nil && count == len(credentials)
	})
	writeFile(t, filepath.Join(fixture.workDir, release), "release\n", 0600)
	latencies := make(map[string]time.Duration, len(runIDs))
	awaitReportCondition(t, "all four completed tasks have reports", func() bool {
		for _, runID := range runIDs {
			if _, seen := latencies[runID]; seen {
				continue
			}
			var finishedAt int64
			if database.QueryRow(`SELECT finished_at FROM conversation_reports WHERE conversation_id = ? AND subject_id = ?`,
				conversationID, runID).Scan(&finishedAt) == nil {
				latencies[runID] = time.Since(time.UnixMilli(finishedAt))
			}
		}
		return len(latencies) == len(runIDs)
	})
	samples := make([]time.Duration, 0, len(latencies))
	for _, latency := range latencies {
		samples = append(samples, latency)
	}
	slices.Sort(samples)
	p95 := samples[(95*len(samples)+99)/100-1]
	t.Logf("four online Hands, one task each: report-readable latencies %v, P95 %s", samples, p95)
	if p95 > 8*time.Second {
		t.Fatalf("P95 %s exceeds the 8s fixed-load budget", p95)
	}
	reader := startReportFace(t, binaries, fixture, "face-b")
	page := listProcessReports(t, reader, conversationID)
	if len(page.Reports) != len(credentials) || page.HasMore || reportModelRequests(t, database, conversationID) != 2 {
		t.Fatalf("reported builds did not converge after two model rounds: %+v", page)
	}
	for i, report := range page.Reports {
		if report.Outcome != protocol.FaceReportOutcomeSucceeded || !slices.Contains(runIDs, report.SubjectID) {
			t.Fatalf("unexpected task report: %+v", report)
		}
		value, err := os.ReadFile(filepath.Join(fixture.workDir, credentials[i].Label+".started"))
		if err != nil || string(value) != "start\n" {
			t.Fatalf("Hand %s execution marker = %q, %v", credentials[i].Label, value, err)
		}
	}
	reader.stop(t)
	for _, hand := range hands {
		if err := hand.interruptAndWait(); err != nil {
			t.Fatalf("stop Hand: %v\n%s", err, hand.diagnostics())
		}
	}
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop Mind: %v\n%s", err, mind.diagnostics())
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
	relay := newReportRelay(t, ready.HandURL)
	writeHandConfig(t, fixture.handConfig, relay.url, fixture.handCredential, fixture.workDir, tasksDir)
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

	var terminalFaultDB *sql.DB
	if window == "terminal-write-retry" {
		terminalFaultDB = openReportTestDB(t, filepath.Join(tasksDir, "tasks.db"))
		if _, err := terminalFaultDB.Exec(`CREATE TABLE terminal_write_failures (task_id TEXT PRIMARY KEY)`); err != nil {
			t.Fatal(err)
		}
		if _, err := terminalFaultDB.Exec(`CREATE TRIGGER fail_first_terminal_write BEFORE UPDATE OF status ON tasks
			WHEN NEW.status = 'succeeded' AND NOT EXISTS (SELECT 1 FROM terminal_write_failures WHERE task_id = NEW.id)
			BEGIN
				INSERT INTO terminal_write_failures VALUES (NEW.id);
				SELECT RAISE(FAIL, 'fixture transient Hand terminal write failure');
			END`); err != nil {
			t.Fatal(err)
		}
	}

	var live *faceClient
	if window == "hand-offline" {
		live = startReportFace(t, binaries, fixture, "face-b")
		subscribe(t, live, "report-live-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventReportChanged})
	}
	disconnectHand := window == "hand-offline" || window == "mind-restart"
	if disconnectHand {
		relay.forwardTo(t, "")
	}
	writeFile(t, filepath.Join(fixture.workDir, release), "release\n", 0600)
	if disconnectHand {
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
		relay.forwardTo(t, ready.HandURL)
		awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	}
	awaitReportCondition(t, "Mind committed a report without a task.get trigger", func() bool {
		return reportRows(t, database, conversationID) == 1
	})
	if terminalFaultDB != nil {
		var failures int
		if err := terminalFaultDB.QueryRow(`SELECT COUNT(*) FROM terminal_write_failures WHERE task_id = ?`, approval.RunID).Scan(&failures); err != nil || failures != 1 {
			t.Fatalf("expected one recoverable terminal write failure, got %d (%v)", failures, err)
		}
	}
	if window == "mind-restart" {
		// No Face received a hint. Restart again to verify that the report itself survives.
		relay.forwardTo(t, "")
		stopMind.forceStop()
		stopMind, ready = startReportMind(t, binaries, fixture)
		relay.forwardTo(t, ready.HandURL)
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
		checkTUIReport(t, binaries, fixture, ready.FaceURL, conversationID)
	}
	if err := hand.interruptAndWait(); err != nil {
		t.Fatalf("stop Hand: %v\n%s", err, hand.diagnostics())
	}
	if err := stopMind.interruptAndWait(); err != nil {
		t.Fatalf("stop Mind: %v\n%s", err, stopMind.diagnostics())
	}
}

func checkTUIReport(t *testing.T, binaries testBinaries, fixture processFixture, faceURL, conversationID string) {
	t.Helper()
	configPath := fixture.faceConfig["face-b"]
	writeFaceConfig(t, configPath, faceURL, fixture.credentials["face-b"], "tui")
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
	enableLocalToolsInConfig(t, fixture)
	writeReportScript(t, fixture, scriptStep("user", prompt, "", toolResponse("needs-approval", "write_file", map[string]any{
		"path": "unapproved.txt", "content": "blocked until approved", "hand_id": "local",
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
	if ready.FaceURL == "" || ready.HandURL == "" {
		t.Fatalf("Mind did not publish both new endpoints: %+v", ready)
	}
	for label, credential := range fixture.credentials {
		writeFaceConfig(t, fixture.faceConfig[label], ready.FaceURL, credential, "headless")
	}
	return mind, ready
}

func startLegacyReportMind(t *testing.T, binaries testBinaries, fixture processFixture) (*testProcess, mindReady) {
	t.Helper()
	mind := startTestProcess(t, "legacy-report-mind", binaries.mind, fixture.workDir, fixture.home)
	ready := awaitReady(t, mind, func(value mindReady) bool { return value.Type == "mind.ready" })
	if ready.LegacyURL == "" {
		t.Fatalf("legacy Mind did not publish its WebSocket endpoint: %+v", ready)
	}
	for label, credential := range fixture.credentials {
		writeFaceConfig(t, fixture.faceConfig[label], ready.LegacyURL, credential, "headless")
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
