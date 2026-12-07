//go:build !windows

package e2e

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestRulesAndReportFollowRealProcessE2E(t *testing.T) {
	t.Parallel()
	const ruleID, toolID, release = "failed-builds", "start-build", "release-phase-e"
	const prompt, answer = "Start build", "Build accepted"
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	principal := addRuleFace(t, fixture, root)
	command := fmt.Sprintf("printf 'start\\n' >> phase-e-executions; while [ ! -f %s ]; do sleep 0.05; done; exit 1", release)
	writeReportScript(t, fixture, scriptStep("user", prompt, "", toolResponse(toolID, "use_hand", map[string]any{
		"hand_id": handID, "tool": "exec_command", "confirm": true, "background": true,
		"task_timeout_ms": 60000, "args": map[string]any{"command": command},
	})), scriptStep("tool", "", toolID, map[string]any{"content": answer}))
	mind, ready := startReportMind(t, binaries, fixture)
	relay := newReportRelay(t, ready.Address)
	writeHandConfig(t, fixture.handConfig, relay.wsURL(), fixture.handCredential, fixture.workDir, filepath.Join(root, "tasks"))
	hand := startTestProcess(t, "phase-e-hand", binaries.hand, fixture.workDir, fixture.home, "--config", fixture.handConfig)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	author := startReportFace(t, binaries, fixture, "face-a")
	approver := startReportFace(t, binaries, fixture, "face-c")
	conversation := createConversation(t, author)
	subscribe(t, approver, "phase-e-approval-subscribe", conversation, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	author.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: "phase-e-build", ConversationID: conversation, Content: prompt})
	awaitAccepted(t, author, "phase-e-build", protocol.FaceOperationChat)
	approval := awaitApproval(t, approver, "phase-e-build", "exec_command")
	resolveApproval(t, approver, "phase-e-allow", approval.ApprovalID)
	requireChatResult(t, awaitResult(t, author, "phase-e-build"), answer)
	author.stop(t)
	approver.stop(t)
	db := openReportTestDB(t, fixture.database)
	relay.forwardTo("")
	mind.forceStop()

	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	writeRuleProcessConfig(t, fixture, ruleID, conversation, principal, approval.RunID, expires, true)
	mind, ready = startReportMind(t, binaries, fixture)
	relay.forwardTo(ready.Address)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	owner := startRuleFace(t, binaries, fixture, "face-rule")
	updated := expires.Add(-time.Minute)
	grant := protocol.FaceRuleAnalysisSet{RequestID: "phase-e-grant", ConversationID: conversation, RuleID: ruleID, Enabled: true, ExpiresAt: &updated}
	owner.send(t, protocol.TypeFaceRuleAnalysisSet, grant)
	awaitAccepted(t, owner, grant.RequestID, protocol.FaceOperationRuleAnalysisSet)
	firstGrant := awaitResult(t, owner, grant.RequestID)
	requireSuccessfulResult(t, firstGrant, protocol.FaceOperationRuleAnalysisSet)
	owner.send(t, protocol.TypeFaceRuleAnalysisSet, grant)
	awaitAccepted(t, owner, grant.RequestID, protocol.FaceOperationRuleAnalysisSet)
	replay := awaitResult(t, owner, grant.RequestID)
	if string(firstGrant.Data) != string(replay.Data) {
		t.Fatalf("different grant replay: %s, %s", firstGrant.Data, replay.Data)
	}
	owner.stop(t)
	legacy := startDelegationFace(t, binaries, fixture, "face-b")
	cursorPath := filepath.Join(root, "follow.json")
	follow := startRuleFollow(t, binaries, fixture, relay.wsURL(), conversation, cursorPath)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		var status, source string
		_ = db.QueryRow(`SELECT status, terminal_source FROM remote_tasks WHERE task_id = ?`, approval.RunID).Scan(&status, &source)
		var dispositions string
		_ = db.QueryRow(`SELECT COALESCE(group_concat(disposition), '') FROM rule_analysis_runs`).Scan(&dispositions)
		t.Logf("source status=%s terminal_source=%s reports=%d analysis=%s\nMind:\n%s\nHand:\n%s",
			status, source, reportRows(t, db, conversation), dispositions, mind.diagnostics(), hand.diagnostics())
	})
	started := time.Now()
	writeFile(t, filepath.Join(fixture.workDir, release), "release\n", 0600)
	ids := readRuleFollowReports(t, follow)
	waitForRuleCursor(t, cursorPath, ids[protocol.FaceReportSubjectDelegation])
	t.Logf("three persisted reports after Hand release in %s", time.Since(started).Round(time.Millisecond))
	if err := follow.interruptAndWait(); err != nil {
		t.Fatalf("stop report follow: %v\n%s", err, follow.diagnostics())
	}
	old := requireSingleReport(t, legacy, conversation)
	if old.SubjectKind != protocol.FaceReportSubjectTask || old.ReportID != ids[protocol.FaceReportSubjectTask] {
		t.Fatalf("D-only Face changed projection: %+v", old)
	}
	legacy.stop(t)
	owner = startRuleFace(t, binaries, fixture, "face-rule")
	page := listProcessReports(t, owner, conversation)
	if len(page.Reports) != 3 || slices.ContainsFunc(page.Reports, func(r protocol.FaceReport) bool {
		return ids[r.SubjectKind] != r.ReportID
	}) {
		t.Fatalf("Face and follower saw different reports: %+v and %v", page, ids)
	}
	assertRuleDelegation(t, owner, conversation, ids[protocol.FaceReportSubjectDelegation])
	assertRuleReportChat(t, db, owner, conversation, ids[protocol.FaceReportSubjectDelegation])
	owner.stop(t)
	checkRuleReportsTUI(t, binaries, fixture, ready.WSURL, conversation)

	relay.forwardTo("")
	mind.forceStop()
	writeRuleProcessConfig(t, fixture, ruleID, conversation, principal, approval.RunID, expires, false)
	mind, ready = startReportMind(t, binaries, fixture)
	relay.forwardTo(ready.Address)
	follow = startRuleFollow(t, binaries, fixture, relay.wsURL(), conversation, cursorPath)
	t.Cleanup(func() {
		if follow.stdout.String() != "" {
			t.Errorf("follower replayed checkpointed records: %s", follow.stdout.String())
		}
	})
	owner = startRuleFace(t, binaries, fixture, "face-rule")
	recovered := listProcessReports(t, owner, conversation)
	if len(recovered.Reports) != 3 || slices.ContainsFunc(recovered.Reports, func(r protocol.FaceReport) bool {
		return ids[r.SubjectKind] != r.ReportID
	}) {
		t.Fatalf("disabling the producer changed report history: %+v", recovered)
	}
	grant.RequestID, grant.ExpectedRevision = "phase-e-reenable-disabled", 1
	owner.send(t, protocol.TypeFaceRuleAnalysisSet, grant)
	if rejected := awaitFaceError(t, owner, grant.RequestID); rejected.Code != protocol.FaceErrorForbidden {
		t.Fatalf("disabled producer accepted an authorization: %+v", rejected)
	}
	grant = protocol.FaceRuleAnalysisSet{RequestID: "phase-e-revoke", ConversationID: conversation, RuleID: ruleID, ExpectedRevision: 1}
	owner.send(t, protocol.TypeFaceRuleAnalysisSet, grant)
	awaitAccepted(t, owner, grant.RequestID, protocol.FaceOperationRuleAnalysisSet)
	requireSuccessfulResult(t, awaitResult(t, owner, grant.RequestID), protocol.FaceOperationRuleAnalysisSet)
	owner.stop(t)
	var triggers, jobs, modelCalls, runs int
	if err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM rule_triggers), (SELECT COUNT(*) FROM rule_analysis_runs WHERE disposition = 'queued'),
		(SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'model_request' AND
			request_id IN (SELECT delegation_id FROM rule_analysis_runs WHERE disposition = 'queued')),
		(SELECT COUNT(*) FROM remote_runs WHERE session_id = ?)`, conversation).Scan(&triggers, &jobs, &modelCalls, &runs); err != nil {
		t.Fatal(err)
	}
	if triggers != 1 || jobs != 1 || modelCalls != 2 || runs != 1 || reportRows(t, db, conversation) != 3 {
		t.Fatalf("unexpected replay or execution: triggers=%d jobs=%d models=%d runs=%d", triggers, jobs, modelCalls, runs)
	}
	t.Logf("triggers=%d analysis jobs=%d durable reports=%d model rounds=%d task dispatches=%d", triggers, jobs, 3, modelCalls, runs)
	if err := follow.interruptAndWait(); err != nil {
		t.Fatalf("stop resumed report follow: %v\n%s", err, follow.diagnostics())
	}
	stopDelegationProcesses(t, mind, []*testProcess{hand})
}

func addRuleFace(t *testing.T, fixture processFixture, root string) string {
	t.Helper()
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	credential, err := db.AddFaceToken("face-rule", []protocol.FaceScope{
		protocol.FaceScopeRulesManage, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeChat,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.credentials["face-rule"] = credential
	fixture.faceConfig["face-rule"] = filepath.Join(root, "rule-face.toml")
	follower, err := db.AddFaceToken("face-follow", []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead})
	if err != nil {
		t.Fatal(err)
	}
	fixture.credentials["face-follow"] = follower
	fixture.faceConfig["face-follow"] = filepath.Join(root, "follow-face.toml")
	return strconv.FormatInt(credential.ID, 10)
}

func writeRuleProcessConfig(t *testing.T, fixture processFixture, rule, conversation, principal, task string, expiry time.Time, autoAnalysis bool) {
	t.Helper()
	worker := []map[string]any{
		scriptStep("user", "", "", toolResponse("rule-status", "get_task_status", map[string]any{"task_id": task})),
		scriptStep("tool", "", "rule-status", map[string]any{"content": `{"summary":"Build failure observed","needs_user":false,"references":["e1"]}`}),
	}
	workerJSON, err := json.Marshal(map[string]any{"version": 1, "steps": worker})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "fixtures", "rule-worker.json"), string(workerJSON), 0600)
	writeReportScript(t, fixture, scriptStep("user", "", "", map[string]any{"content": "Build report received"}))
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), mindConfig()+fmt.Sprintf(`
[[llm.providers]]
name = "rule-worker"
adapter = "scripted"
script_path = "fixtures/rule-worker.json"

[[llm.models]]
id = "rule-worker"
provider = "rule-worker"
context_window = 32768
max_tokens = 4096

[delegation]
enabled = true
approve_details = true
model = "rule-worker"
conversation_ids = [%q]
principal_ids = [%q]

[rule]
enabled = true
auto_analysis = %t
id = %q
revision = 1
conversation_id = %q
principal_id = %q
hand_id = %q
task_ids = [%q]
expires_at = %s
`, conversation, principal, autoAnalysis, rule, conversation, principal, handID, task, expiry.Format(time.RFC3339)), 0600)
}

func startRuleFace(t *testing.T, binaries testBinaries, fixture processFixture, label string) *faceClient {
	t.Helper()
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig[label], label)
	features := []string{string(protocol.FaceFeatureReports), string(protocol.FaceFeatureRuleReports),
		string(protocol.FaceFeatureDelegations), string(protocol.FaceFeatureRuleAnalysis)}
	const req = "rule-capabilities"
	face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: req, AcceptFeatures: features})
	awaitAccepted(t, face, req, protocol.FaceOperationCapabilitiesGet)
	result := awaitResult(t, face, req)
	requireSuccessfulResult(t, result, protocol.FaceOperationCapabilitiesGet)
	capability, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
	if err != nil || !containsFaceFeature(capability.Features, protocol.FaceFeatureRuleAnalysis) {
		t.Fatalf("rule analysis capability = %+v, %v", capability, err)
	}
	return face
}

func startRuleFollow(t *testing.T, binaries testBinaries, fixture processFixture, server, conversation, cursor string) *testProcess {
	t.Helper()
	return startTestProcess(t, "phase-e-follow", binaries.face, fixture.workDir, fixture.home,
		"--config", fixture.faceConfig["face-follow"], "--mode", "report-follow", "--server", server,
		"--conversation", conversation, "--cursor-file", cursor)
}

func readRuleFollowReports(t *testing.T, follow *testProcess) map[protocol.FaceReportSubjectKind]string {
	t.Helper()
	ids := make(map[protocol.FaceReportSubjectKind]string)
	for range 3 {
		line, err := follow.stdout.next(processWaitTimeout)
		if err != nil {
			t.Fatalf("wait for followed report: %v\n%s", err, follow.diagnostics())
		}
		var report protocol.FaceReport
		if err := json.Unmarshal([]byte(line), &report); err != nil || report.ReportID == "" ||
			ids[report.SubjectKind] != "" || strings.Contains(line, "evidence") {
			t.Fatalf("unexpected report-follow output: %s (%v)", line, err)
		}
		ids[report.SubjectKind] = report.ReportID
	}
	return ids
}

func waitForRuleCursor(t *testing.T, cursorPath, reportID string) {
	t.Helper()
	if reportID == "" {
		t.Fatal("follower did not receive delegation report")
	}
	awaitReportCondition(t, "follower checkpoint", func() bool {
		value, err := os.ReadFile(cursorPath)
		return err == nil && strings.Contains(string(value), reportID)
	})
}

func assertRuleDelegation(t *testing.T, face *faceClient, conversation, reportID string) {
	t.Helper()
	const request = "phase-e-analysis-list"
	face.send(t, protocol.TypeFaceDelegationList, protocol.FaceDelegationList{RequestID: request, ConversationID: conversation})
	awaitAccepted(t, face, request, protocol.FaceOperationDelegationList)
	result := awaitResult(t, face, request)
	requireSuccessfulResult(t, result, protocol.FaceOperationDelegationList)
	page, err := protocol.StrictDecode[protocol.FaceDelegationListResult](result.Data)
	if err != nil || len(page.Delegations) != 1 {
		t.Fatalf("rule delegation list = %+v, %v", page, err)
	}
	record := page.Delegations[0]
	if record.Origin != protocol.FaceDelegationOriginRuleTrigger || record.ParentChatID != "" || record.ReportID != reportID ||
		record.Status != protocol.FaceDelegationSucceeded {
		t.Fatalf("rule did not finish through read-only Worker: %+v", record)
	}
}

func assertRuleReportChat(t *testing.T, db *sql.DB, face *faceClient, conversation, reportID string) {
	t.Helper()
	const request = "phase-e-report-chat"
	face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: request, ConversationID: conversation,
		Content: "Explain report " + reportID + "."})
	accepted := awaitAccepted(t, face, request, protocol.FaceOperationChat)
	requireChatResult(t, awaitResult(t, face, request), "Build report received")
	if accepted.ChatID != "" {
		checkRuleReportAudit(t, db, accepted.ChatID, reportID)
	} else {
		checkRuleReportAudit(t, db, request, reportID)
	}
}

func checkRuleReportAudit(t *testing.T, db *sql.DB, request, reportID string) {
	t.Helper()
	var projection string
	err := db.QueryRow(`SELECT json_extract(details_redacted, '$.model_report_context') FROM security_decisions WHERE
		request_id = ? AND action_kind = 'model_request'`, request).Scan(&projection)
	if err != nil || !strings.Contains(projection, reportID) || !strings.Contains(projection, "digest") {
		t.Fatalf("model request lacks explicit report audit: %s, %v", projection, err)
	}
}

func checkRuleReportsTUI(t *testing.T, binaries testBinaries, fixture processFixture, server, conversation string) {
	t.Helper()
	config := fixture.faceConfig["face-b"]
	writeFaceConfig(t, config, server, fixture.credentials["face-b"], "tui")
	tui := startTTYTestProcess(t, "phase-e-tui", binaries.face, fixture.workDir, fixture.home, "--config", config)
	awaitOutputContains(t, tui, "ready")
	if _, err := fmt.Fprintf(tui.stdin, "/open %s\r", conversation); err != nil {
		t.Fatal(err)
	}
	awaitOutputContains(t, tui, "Rule matched task failure", "Delegation succeeded")
	if _, err := fmt.Fprint(tui.stdin, "\x03\x03"); err != nil {
		t.Fatal(err)
	}
	if err := tui.wait(processWaitTimeout); err != nil {
		t.Fatalf("stop rule report TUI: %v\n%s", err, tui.diagnostics())
	}
}
