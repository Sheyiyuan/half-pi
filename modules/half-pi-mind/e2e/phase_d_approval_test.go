//go:build !windows

package e2e

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestDelegationApprovalRealProcessE2E(t *testing.T) {
	t.Parallel()
	const conversationID = "phase-d-approval-conversation"
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	builds, principalID := createDelegationBuildFixtures(t, fixture, root, conversationID)
	addDelegationApprover(t, root, &fixture)
	runDelegationBuilds(t, binaries, fixture, conversationID, builds)
	writeDelegationScripts(t, fixture, conversationID, principalID, builds, true)
	db := openReportTestDB(t, fixture.database)
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startDelegationHands(t, binaries, fixture, ready, builds)
	owner := startDelegationFace(t, binaries, fixture, "face-a")
	approver := startDelegationApprover(t, binaries, fixture)
	subscribe(t, approver, "d5-approval-subscribe", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	requestID := startApprovalDelegation(t, owner, conversationID, 0, builds[0])
	resultPrompt := awaitDelegationApproval(t, approver, requestID, "read_task_result")
	resultID := requireDelegationApprovalBinding(t, resultPrompt, builds[0].credential.Label, 2)
	if got := getApprovalDelegation(t, approver, conversationID, resultID, "d5-awaiting"); got.Status != protocol.FaceDelegationAwaitingApproval ||
		got.ApprovalID != resultPrompt.ApprovalID || got.ApprovalGranted {
		t.Fatalf("pending delegation is missing the bound approval: %+v", got)
	}
	if got := getApprovalDelegation(t, owner, conversationID, resultID, "d5-legacy-running"); got.Status != protocol.FaceDelegationRunning || got.ApprovalID != "" {
		t.Fatalf("D4 client received D5-only status or approval: %+v", got)
	}
	if n := delegationToolAudits(t, db, resultID, "read_task_result"); n != 0 {
		t.Fatalf("result tool was admitted before approval: %d", n)
	}
	approver.send(t, protocol.TypeFaceApprovalResolve, protocol.FaceApprovalResolve{
		RequestID: "d5-session-approval", ApprovalID: resultPrompt.ApprovalID, Decision: protocol.FaceApprovalAllowSession,
	})
	if got := awaitFaceError(t, approver, "d5-session-approval"); got.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("session decision error = %+v", got)
	}
	resolveApproval(t, approver, "d5-allow-result", resultPrompt.ApprovalID)
	logPrompt := awaitDelegationApproval(t, approver, requestID, "read_task_log")
	if got := requireDelegationApprovalBinding(t, logPrompt, builds[0].credential.Label, 3); got != resultID || logPrompt.ApprovalID == resultPrompt.ApprovalID {
		t.Fatalf("new frozen action did not receive its own approval: %+v", logPrompt)
	}
	resolveApproval(t, approver, "d5-allow-log", logPrompt.ApprovalID)
	awaitReportCondition(t, "approved worker completed", func() bool { return reportRows(t, db, conversationID) == 3 })
	if got := getApprovalDelegation(t, approver, conversationID, resultID, "d5-done"); got.Status != protocol.FaceDelegationSucceeded || got.Conclusion != builds[0].marker {
		t.Fatalf("approved delegation outcome = %+v", got)
	}
	for _, tool := range []string{"read_task_result", "read_task_log"} {
		if n := delegationToolAudits(t, db, resultID, tool); n != 1 {
			t.Fatalf("approved %s dispatch count = %d", tool, n)
		}
	}

	requestID = startApprovalDelegation(t, owner, conversationID, 1, builds[1])
	interrupted := awaitDelegationApproval(t, approver, requestID, "read_task_result")
	interruptedID := requireDelegationApprovalBinding(t, interrupted, builds[1].credential.Label, 2)
	owner.stop(t)
	approver.stop(t)
	mind.forceStop()
	for _, hand := range hands {
		if err := hand.interruptAndWait(); err != nil {
			t.Fatalf("stop Hand after Mind interruption: %v", err)
		}
	}
	mind, _ = startReportMind(t, binaries, fixture)
	approver = startDelegationApprover(t, binaries, fixture)
	if got := getApprovalDelegation(t, approver, conversationID, interruptedID, "d5-recovered"); got.Status != protocol.FaceDelegationInterrupted || got.ApprovalID != "" {
		t.Fatalf("interrupted delegation resumed or retained approval: %+v", got)
	}
	if n := delegationToolAudits(t, db, interruptedID, "read_task_result"); n != 0 {
		t.Fatalf("interrupted tool was admitted after restart: %d", n)
	}
	page := listProcessReports(t, approver, conversationID)
	for _, id := range []string{interruptedID, interrupted.ApprovalID} {
		if !slices.ContainsFunc(page.Reports, func(report protocol.FaceReport) bool {
			return report.SubjectID == id && report.Outcome == protocol.FaceReportOutcomeInterrupted
		}) {
			t.Fatalf("interrupted subject %s missing report: %+v", id, page)
		}
	}
	approver.stop(t)
	stopDelegationProcesses(t, mind, nil)
}

func addDelegationApprover(t *testing.T, root string, fixture *processFixture) {
	t.Helper()
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	credential, err := db.AddFaceToken("delegation-approver", []protocol.FaceScope{
		protocol.FaceScopeApprove, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.credentials[credential.Label] = credential
	fixture.faceConfig[credential.Label] = filepath.Join(root, "delegation-approver.toml")
}

func startDelegationApprover(t *testing.T, binaries testBinaries, fixture processFixture) *faceClient {
	t.Helper()
	const label, requestID = "delegation-approver", "d5-capabilities"
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig[label], label)
	face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: requestID, AcceptFeatures: []string{
		string(protocol.FaceFeatureDelegations), string(protocol.FaceFeatureDelegationApprovals), string(protocol.FaceFeatureReports),
		string(protocol.FaceFeatureDelegationApprovalState),
	}})
	awaitAccepted(t, face, requestID, protocol.FaceOperationCapabilitiesGet)
	result := awaitResult(t, face, requestID)
	requireSuccessfulResult(t, result, protocol.FaceOperationCapabilitiesGet)
	capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
	if err != nil || !containsFaceFeature(capabilities.Features, protocol.FaceFeatureDelegationApprovals) ||
		!containsFaceFeature(capabilities.Features, protocol.FaceFeatureDelegationApprovalState) {
		t.Fatalf("delegation approval capability = %+v, %v", capabilities, err)
	}
	return face
}

func startApprovalDelegation(t *testing.T, owner *faceClient, conversationID string, index int, build delegationBuildFixture) string {
	t.Helper()
	requestID, brief := delegationTestPrompt(index)
	owner.send(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: requestID, ConversationID: conversationID, Content: brief,
		Delegation: &protocol.FaceDelegationAuthorization{HandID: build.credential.Label, TaskIDs: []string{build.taskID}},
	})
	accepted := awaitAccepted(t, owner, requestID, protocol.FaceOperationChat)
	requireChatResult(t, awaitResult(t, owner, requestID), "Delegation accepted")
	if accepted.ChatID != "" {
		return accepted.ChatID
	}
	return requestID
}

func requireDelegationApprovalBinding(t *testing.T, request protocol.ApprovalRequest, handID string, step int) string {
	t.Helper()
	if request.Delegation == nil || request.Delegation.HandID != handID || request.Delegation.Step != step ||
		request.Delegation.DelegationID == "" || request.Delegation.PolicyVersion == "" || request.ArgsDigest == "" {
		t.Fatalf("approval missing frozen evidence binding: %+v", request)
	}
	return request.Delegation.DelegationID
}

func awaitDelegationApproval(t *testing.T, face *faceClient, parentChatID, tool string) protocol.ApprovalRequest {
	t.Helper()
	event := awaitEvent(t, face, protocol.FaceEventApprovalRequested, func(event protocol.FaceEvent) bool { return event.RequestID == parentChatID })
	request := decodeEventData[protocol.ApprovalRequestedEventData](t, event)
	if request.RequestID != parentChatID || request.Tool != tool || request.RunID != "" || request.Delegation == nil {
		t.Fatalf("unexpected delegation approval: %+v", request)
	}
	return request
}

func getApprovalDelegation(t *testing.T, face *faceClient, conversationID, delegationID, requestID string) protocol.FaceDelegation {
	t.Helper()
	face.send(t, protocol.TypeFaceDelegationGet, protocol.FaceDelegationGet{
		RequestID: requestID, ConversationID: conversationID, DelegationID: delegationID,
	})
	awaitAccepted(t, face, requestID, protocol.FaceOperationDelegationGet)
	result := awaitResult(t, face, requestID)
	requireSuccessfulResult(t, result, protocol.FaceOperationDelegationGet)
	view, err := protocol.StrictDecode[protocol.FaceDelegation](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func delegationToolAudits(t *testing.T, db *sql.DB, delegationID, tool string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE request_id = ? AND action_kind = 'tool'
		AND resource_name = ? AND decision = 'allow' AND approval_id <> ''`, delegationID, tool).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
