//go:build !windows

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type delegationBuildFixture struct {
	credential *store.Credential
	workDir    string
	taskDir    string
	config     string
	marker     string
	taskID     string
	log        protocol.TaskLogResult
}

func TestDelegationsRealProcessE2E(t *testing.T) {
	t.Parallel()
	const conversationID = "phase-d-conversation"
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	builds, principalID := createDelegationBuildFixtures(t, fixture, root, conversationID)
	runDelegationBuilds(t, binaries, fixture, conversationID, builds)

	db := openReportTestDB(t, fixture.database)
	writeDelegationScripts(t, fixture, conversationID, principalID, builds, false)
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startDelegationHands(t, binaries, fixture, ready, builds)
	owner := startDelegationFace(t, binaries, fixture, "face-a")
	reader := startDelegationFace(t, binaries, fixture, "face-b")
	subscribe(t, reader, "phase-d-reader-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventDelegationChanged})
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "phase-d-wrong-device", ConversationID: conversationID, Content: "Inspect mismatched task",
		Delegation: &protocol.FaceDelegationAuthorization{HandID: builds[1].credential.Label, TaskIDs: []string{builds[0].taskID}},
	})
	if failure := awaitFaceError(t, owner, "phase-d-wrong-device"); failure.Code != protocol.FaceErrorForbidden {
		t.Fatalf("cross-device delegation error = %+v", failure)
	}

	var parentIDs []string
	for index, build := range builds {
		requestID, brief := delegationTestPrompt(index)
		owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{
			RequestID: requestID, ConversationID: conversationID, Content: brief,
			Delegation: &protocol.FaceDelegationAuthorization{HandID: build.credential.Label, TaskIDs: []string{build.taskID}},
		})
		accepted := awaitAccepted(t, owner, requestID, protocol.FaceOperationChat)
		parentID := accepted.ChatID
		if parentID == "" {
			parentID = requestID
		}
		parentIDs = append(parentIDs, parentID)
		requireChatResult(t, awaitResult(t, owner, requestID), "Delegation accepted")
		awaitReportCondition(t, "delegation report committed", func() bool { return reportRows(t, db, conversationID) == 3+index })
	}
	awaitEvent(t, reader, protocol.FaceEventDelegationChanged, func(event protocol.FaceEvent) bool { return event.ConversationID == conversationID })
	owner.stop(t)
	reader.stop(t)
	reader = startDelegationFace(t, binaries, fixture, "face-b")
	reports := listProcessReports(t, reader, conversationID)
	if len(reports.Reports) != 4 {
		t.Fatalf("dual-negotiated reports = %+v", reports)
	}
	for index, build := range builds {
		listID := "phase-d-filter-" + strconv.Itoa(index)
		reader.send(t, protocol.TypeFaceDelegationList, protocol.FaceDelegationList{
			RequestID: listID, ConversationID: conversationID, ParentChatID: parentIDs[index],
		})
		awaitAccepted(t, reader, listID, protocol.FaceOperationDelegationList)
		result := awaitResult(t, reader, listID)
		requireSuccessfulResult(t, result, protocol.FaceOperationDelegationList)
		page, err := protocol.StrictDecode[protocol.FaceDelegationListResult](result.Data)
		if err != nil || len(page.Delegations) != 1 || page.NextCursor != "" {
			t.Fatalf("delegation parent lookup = %+v, %v", page, err)
		}
		saved := page.Delegations[0]
		if saved.HandID != build.credential.Label || saved.Status != protocol.FaceDelegationSucceeded || saved.Version < 3 {
			var decisions, events string
			_ = db.QueryRow(`SELECT COALESCE(group_concat(action_kind || '/' || resource_name || '/' || decision || '/' || reason_code, ', '), '')
				FROM security_decisions WHERE request_id = ?`, saved.DelegationID).Scan(&decisions)
			_ = db.QueryRow(`SELECT COALESCE(group_concat(event_type || '/' || COALESCE(json_extract(payload_redacted, '$.reason_code'), ''), ', '), '')
				FROM lifecycle_outbox WHERE subject_id = ? OR json_extract(payload_redacted, '$.request_id') = ?`, saved.DelegationID, saved.DelegationID).Scan(&events)
			t.Fatalf("wrong recovered delegation = %+v\ndecisions: %s\nevents: %s", saved, decisions, events)
		}
		getID := "phase-d-read-" + strconv.Itoa(index)
		reader.send(t, protocol.TypeFaceDelegationGet, protocol.FaceDelegationGet{
			RequestID: getID, ConversationID: conversationID, DelegationID: saved.DelegationID,
		})
		awaitAccepted(t, reader, getID, protocol.FaceOperationDelegationGet)
		result = awaitResult(t, reader, getID)
		requireSuccessfulResult(t, result, protocol.FaceOperationDelegationGet)
		detail, err := protocol.StrictDecode[protocol.FaceDelegation](result.Data)
		wantEvidence := []protocol.FaceReportEvidenceRef{
			{Kind: protocol.FaceReportEvidenceTaskStatus, ID: build.taskID},
			{Kind: protocol.FaceReportEvidenceTaskResult, ID: build.taskID},
			{Kind: protocol.FaceReportEvidenceTaskLog, ID: build.taskID},
		}
		if err != nil || detail.Conclusion != build.marker || !slices.Equal(detail.Evidence, wantEvidence) {
			t.Fatalf("worker inference is missing or used different evidence: %+v, %v", detail, err)
		}
		if !slices.ContainsFunc(reports.Reports, func(report protocol.FaceReport) bool {
			return report.ReportID == saved.ReportID && report.SubjectKind == protocol.FaceReportSubjectDelegation &&
				report.SubjectID == saved.DelegationID && report.Outcome == protocol.FaceReportOutcomeSucceeded
		}) {
			t.Fatalf("delegation %s is missing its durable report", saved.DelegationID)
		}
	}
	reader.stop(t)
	legacy := startReportFace(t, binaries, fixture, "face-b")
	legacyPage := listProcessReports(t, legacy, conversationID)
	if len(legacyPage.Reports) != 2 || slices.ContainsFunc(legacyPage.Reports, func(report protocol.FaceReport) bool {
		return report.SubjectKind != protocol.FaceReportSubjectTask
	}) {
		t.Fatalf("reports-only client saw delegation-only reports: %+v", legacyPage)
	}
	legacy.stop(t)
	var sends int
	if err := db.QueryRow(`SELECT COUNT(*) FROM remote_runs WHERE session_id = ?`, conversationID).Scan(&sends); err != nil || sends != 2 {
		t.Fatalf("read-only Worker generated remote execution: runs=%d, err=%v", sends, err)
	}
	stopDelegationProcesses(t, mind, hands)
}

func runDelegationBuilds(t *testing.T, binaries testBinaries, fixture processFixture, conversationID string, builds []delegationBuildFixture) {
	t.Helper()
	runDelegationBuildCommands(t, binaries, fixture, conversationID, builds, [2]string{"cat build-result.txt", "cat build-result.txt"})
}

func runDelegationBuildCommands(t *testing.T, binaries testBinaries, fixture processFixture, conversationID string, builds []delegationBuildFixture, commands [2]string) {
	t.Helper()
	const buildPrompt, buildAnswer = "Read build results from both devices", "Both builds accepted"
	var calls []any
	for index, build := range builds {
		calls = append(calls, map[string]any{
			"id": "phase-d-build-" + strconv.Itoa(index), "name": "use_hand",
			"args": map[string]any{"hand_id": build.credential.Label, "tool": "exec_command", "background": true,
				"confirm": true, "task_timeout_ms": 45000, "args": map[string]any{"command": commands[index]}},
		})
	}
	writeReportScript(t, fixture, scriptStep("user", buildPrompt, "", map[string]any{"tool_calls": calls}),
		scriptStep("tool", "", "phase-d-build-1", map[string]any{"content": buildAnswer}))
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startDelegationHands(t, binaries, fixture, ready, builds)
	owner := startReportFace(t, binaries, fixture, "face-a")
	approver := startReportFace(t, binaries, fixture, "face-c")
	subscribe(t, approver, "phase-d-approvals", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: "phase-d-builds", ConversationID: conversationID, Content: buildPrompt})
	awaitAccepted(t, owner, "phase-d-builds", protocol.FaceOperationChat)
	for index := range builds {
		request := awaitApproval(t, approver, "phase-d-builds", "exec_command")
		builds[index].taskID = request.RunID
		resolveApproval(t, approver, "phase-d-allow-"+strconv.Itoa(index), request.ApprovalID)
	}
	requireChatResult(t, awaitResult(t, owner, "phase-d-builds"), buildAnswer)
	db := openReportTestDB(t, fixture.database)
	awaitReportCondition(t, "both Hands committed completed build reports", func() bool { return reportRows(t, db, conversationID) == len(builds) })
	for index := range builds {
		build := &builds[index]
		requestID := "phase-d-build-log-" + strconv.Itoa(index)
		owner.send(t, protocol.TypeFaceTaskLog, protocol.FaceTaskLog{
			RequestID: requestID, ConversationID: conversationID, TaskID: build.taskID, Offset: 0, Limit: 2048,
		})
		awaitAccepted(t, owner, requestID, protocol.FaceOperationTaskLog)
		result := awaitResult(t, owner, requestID)
		requireSuccessfulResult(t, result, protocol.FaceOperationTaskLog)
		page, err := protocol.StrictDecode[protocol.TaskLogResult](result.Data)
		if err != nil || !page.EOF || !strings.Contains(string(page.Data), build.marker) || strings.Contains(string(page.Data), builds[1-index].marker) {
			t.Fatalf("build log did not prove the selected Hand's workspace %d: %+v, %v", index, page, err)
		}
		build.log = page
	}
	owner.stop(t)
	approver.stop(t)
	stopDelegationProcesses(t, mind, hands)
}

func createDelegationBuildFixtures(t *testing.T, fixture processFixture, root, conversationID string) ([]delegationBuildFixture, string) {
	t.Helper()
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, err := db.UpsertGroup(fixture.workDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSessionNamed(group.ID, conversationID, "Delegation E2E"); err != nil {
		t.Fatal(err)
	}
	identity, err := db.FaceIdentityByLabel("face-a")
	if err != nil || identity == nil {
		t.Fatalf("delegate identity unavailable: %v", err)
	}
	secondHand, err := db.AddHandCredential("delegation-hand-b")
	if err != nil {
		t.Fatal(err)
	}
	var builds []delegationBuildFixture
	for index, credential := range []*store.Credential{fixture.handCredential, secondHand} {
		workspace := filepath.Join(root, fmt.Sprintf("device-work-%d", index))
		if err := os.Mkdir(workspace, 0700); err != nil {
			t.Fatal(err)
		}
		marker := fmt.Sprintf("Build passed on fixture device %d.", index)
		writeFile(t, filepath.Join(workspace, "build-result.txt"), marker+"\n", 0600)
		builds = append(builds, delegationBuildFixture{credential: credential, workDir: workspace,
			taskDir: filepath.Join(root, fmt.Sprintf("device-tasks-%d", index)), config: filepath.Join(root, fmt.Sprintf("device-%d.toml", index)), marker: marker})
	}
	return builds, identity.ID
}

func delegationTestPrompt(index int) (string, string) {
	return fmt.Sprintf("phase-d-diagnose-%d", index), fmt.Sprintf("Diagnose the saved build on device %d", index)
}

func writeDelegationScripts(t *testing.T, fixture processFixture, conversationID, principalID string, builds []delegationBuildFixture, approveDetails bool) {
	t.Helper()
	var parentSteps, workerSteps []map[string]any
	for index, build := range builds {
		requestID, brief := delegationTestPrompt(index)
		parentSteps = append(parentSteps, scriptStep("user", brief, "", toolResponse(requestID, "delegate", map[string]any{"brief": brief})),
			scriptStep("tool", "", requestID, map[string]any{"content": "Delegation accepted"}))
		logData, err := json.Marshal(map[string]any{
			"text": string(build.log.Data), "offset": build.log.Offset, "next_offset": build.log.NextOffset,
			"eof": build.log.EOF, "truncated": build.log.Truncated,
		})
		if err != nil {
			t.Fatal(err)
		}
		logToolMessage, err := json.Marshal(struct {
			Reference string `json:"reference"`
			Kind      string `json:"kind"`
			Data      string `json:"data"`
		}{"e3", "log", string(logData)})
		if err != nil {
			t.Fatal(err)
		}
		conclusion, err := json.Marshal(map[string]any{"summary": build.marker, "needs_user": false, "references": []string{"e1", "e2", "e3"}})
		if err != nil {
			t.Fatal(err)
		}
		workerSteps = append(workerSteps,
			scriptStep("user", "", "", toolResponse("build-status", "get_task_status", map[string]any{"task_id": build.taskID})),
			scriptStep("tool", "", "build-status", toolResponse("build-result", "read_task_result", map[string]any{"task_id": build.taskID})),
			scriptStep("tool", "", "build-result", toolResponse("build-log", "read_task_log", map[string]any{"task_id": build.taskID, "offset": 0, "limit": 2048})),
			scriptStep("tool", string(logToolMessage), "build-log", map[string]any{"content": string(conclusion)}))
	}
	writeReportScript(t, fixture, parentSteps...)
	script, err := json.Marshal(map[string]any{"version": 1, "steps": workerSteps})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "fixtures", "delegation-e2e.json"), string(script), 0600)
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), mindConfig()+fmt.Sprintf(`
[[llm.providers]]
name = "worker-fixture-provider"
adapter = "scripted"
script_path = "fixtures/delegation-e2e.json"

[[llm.models]]
id = "worker-fixture"
provider = "worker-fixture-provider"
capabilities = []
context_window = 32768
max_tokens = 4096
temperature = 0
input_price_per_1k = 0
output_price_per_1k = 0

[delegation]
enabled = true
approve_details = %t
model = "worker-fixture"
conversation_ids = [%q]
principal_ids = [%q]
`, approveDetails, conversationID, principalID), 0600)
}

func startDelegationHands(t *testing.T, binaries testBinaries, fixture processFixture, ready mindReady, builds []delegationBuildFixture) []*testProcess {
	t.Helper()
	var hands []*testProcess
	for _, build := range builds {
		writeHandConfig(t, build.config, ready.HandURL, build.credential, build.workDir, build.taskDir)
		hand := startTestProcess(t, "phase-d-"+build.credential.Label, binaries.hand, build.workDir, fixture.home, "--config", build.config)
		awaitReady(t, hand, func(ready handReady) bool {
			return ready.Type == "hand.ready" && ready.HandID == build.credential.Label
		})
		hands = append(hands, hand)
	}
	return hands
}

func startDelegationFace(t *testing.T, binaries testBinaries, fixture processFixture, label string) *faceClient {
	t.Helper()
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig[label], label)
	face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID: "phase-d-capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureDelegations), string(protocol.FaceFeatureReports)},
	})
	awaitAccepted(t, face, "phase-d-capabilities", protocol.FaceOperationCapabilitiesGet)
	result := awaitResult(t, face, "phase-d-capabilities")
	requireSuccessfulResult(t, result, protocol.FaceOperationCapabilitiesGet)
	capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
	if err != nil || !containsFaceFeature(capabilities.Features, protocol.FaceFeatureDelegations) || !containsFaceFeature(capabilities.Features, protocol.FaceFeatureReports) {
		t.Fatalf("delegation capability negotiation = %+v, %v", capabilities, err)
	}
	return face
}

func stopDelegationProcesses(t *testing.T, mind *testProcess, hands []*testProcess) {
	t.Helper()
	for _, hand := range hands {
		if err := hand.interruptAndWait(); err != nil {
			t.Fatalf("stop Hand: %v\n%s", err, hand.diagnostics())
		}
	}
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop Mind: %v\n%s", err, mind.diagnostics())
	}
}
