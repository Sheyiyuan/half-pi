package facegateway

import (
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestEncryptedFaceReportsPagingAndHintAuthorization(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	const conversation = "report-conversation"
	const otherConversation = "other-report-conversation"
	createConversation(t, fixture, conversation)
	createConversation(t, fixture, otherConversation)
	commitReportTestTask(t, fixture.store, conversation, "initial-task")
	commitReportTestApproval(t, fixture.store, conversation, "initial-approval")

	taskScopes := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}
	allScopes := append(slices.Clone(taskScopes), protocol.FaceScopeApprove)
	url := startGatewayWireServer(t, fixture)
	connect := func(label string, scopes []protocol.FaceScope) *wss.SessionConn {
		t.Helper()
		credential, err := fixture.store.AddFaceToken(label, scopes)
		if err != nil {
			t.Fatal(err)
		}
		return connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)
	}
	operator := connect("reports-operator", allScopes)
	taskOnly := connect("reports-task-only", taskScopes)
	legacy := connect("reports-legacy", allScopes)
	sessionOnly := connect("reports-session-only", []protocol.FaceScope{protocol.FaceScopeSessionsRead})
	for _, face := range []*wss.SessionConn{operator, taskOnly, sessionOnly} {
		capabilities := historyCommand[protocol.FaceCapabilitiesResult](t, face, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesGet{
				RequestID: "reports-capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureReports)},
			})
		if !slices.Contains(capabilities.Features, protocol.FaceFeatureReports) {
			t.Fatalf("reports capability was not negotiated: %+v", capabilities.Features)
		}
	}

	list := func(face *wss.SessionConn, before, after string, limit int) protocol.FaceReportListResult {
		t.Helper()
		return historyCommand[protocol.FaceReportListResult](t, face, protocol.TypeFaceReportList, protocol.FaceOperationReportList,
			protocol.FaceReportList{RequestID: "reports-list", ConversationID: conversation, Before: before, After: after, Limit: limit})
	}
	latest := list(operator, "", "", 1)
	if len(latest.Reports) != 1 || latest.Reports[0].SubjectID != "initial-approval" ||
		latest.Reports[0].Outcome != protocol.FaceReportOutcomeExpired || !latest.Reports[0].NeedsAction || !latest.HasMore {
		t.Fatalf("latest report page = %+v", latest)
	}
	approvalID := latest.Reports[0].ReportID
	older := list(operator, latest.OlderCursor, "", 1)
	if len(older.Reports) != 1 || older.Reports[0].SubjectID != "initial-task" ||
		older.Reports[0].Outcome != protocol.FaceReportOutcomeSucceeded || older.Reports[0].NeedsAction || older.HasMore {
		t.Fatalf("older report page = %+v", older)
	}
	taskID := older.Reports[0].ReportID
	if visible := list(taskOnly, "", "", 1); len(visible.Reports) != 1 || visible.Reports[0].ReportID != taskID || visible.HasMore {
		t.Fatalf("hidden approvals affected the task-only page: %+v", visible)
	}
	for _, attempt := range []struct {
		face         *wss.SessionConn
		conversation string
		anchor       string
	}{
		{taskOnly, conversation, approvalID},
		{operator, otherConversation, taskID},
	} {
		historyAccept(t, attempt.face, protocol.TypeFaceReportList, protocol.FaceOperationReportList, protocol.FaceReportList{
			RequestID: "reports-invalid-cursor", ConversationID: attempt.conversation, After: attempt.anchor,
		})
		env, result, err := wss.ReadPayload[protocol.FaceResult](attempt.face)
		if err != nil || env.Type != protocol.TypeFaceResult || result.Status != protocol.FaceResultFailed ||
			result.ErrorCode != protocol.FaceErrorInvalidRequest || len(result.Data) != 0 {
			t.Fatalf("invalid report anchor = %+v, %v", result, err)
		}
	}
	assertReportWireError(t, sessionOnly, protocol.TypeFaceReportList, protocol.FaceReportList{
		RequestID: "reports-forbidden", ConversationID: conversation,
	}, protocol.FaceErrorForbidden)
	assertReportWireError(t, legacy, protocol.TypeFaceReportList, protocol.FaceReportList{
		RequestID: "reports-no-feature", ConversationID: conversation,
	}, protocol.FaceErrorInvalidRequest)
	subscribe := protocol.FaceSubscribe{RequestID: "reports-subscribe", ConversationIDs: []string{conversation},
		EventTypes: []protocol.FaceEventType{protocol.FaceEventReportChanged}}
	assertReportWireError(t, legacy, protocol.TypeFaceSubscribe, subscribe, protocol.FaceErrorInvalidRequest)
	assertReportWireError(t, sessionOnly, protocol.TypeFaceSubscribe, subscribe, protocol.FaceErrorForbidden)
	for _, face := range []*wss.SessionConn{operator, taskOnly} {
		historyAccept(t, face, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, subscribe)
	}
	subscribe.EventTypes = nil
	historyAccept(t, legacy, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, subscribe)

	commitReportTestApproval(t, fixture.store, conversation, "live-approval")
	liveApproval := readReportTestHint(t, operator, conversation, protocol.FaceReportSubjectApproval)
	commitReportTestTask(t, fixture.store, conversation, "live-task")
	liveTask := readReportTestHint(t, operator, conversation, protocol.FaceReportSubjectTask)
	if got := readReportTestHint(t, taskOnly, conversation, protocol.FaceReportSubjectTask); got != liveTask {
		t.Fatalf("faces received different IDs for the same report: %s, %s", got, liveTask)
	}
	// The preceding reports must not enter a legacy connection's event queue.
	historyAccept(t, legacy, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, subscribe)
	forward := list(operator, "", taskID, 2)
	if len(forward.Reports) != 2 || forward.Reports[0].ReportID != approvalID || forward.Reports[1].ReportID != liveApproval ||
		!forward.HasMore || forward.OlderCursor != "" || forward.NewerCursor != liveApproval {
		t.Fatalf("forward report page after new inserts = %+v", forward)
	}
	if last := list(operator, "", forward.NewerCursor, 2); len(last.Reports) != 1 || last.Reports[0].ReportID != liveTask || last.HasMore {
		t.Fatalf("forward continuation = %+v", last)
	}

	// Keep the wire connection authenticated with its original scopes and exercise the actual enqueue check.
	if _, err := fixture.store.UpdateFaceTokenAudited("label", "reports-operator", taskScopes, store.ManagementAudit{
		RequestID: "change-scope", Source: "ipc", Actor: "tester", Operation: "face.update", TargetType: "face", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	commitReportTestApproval(t, fixture.store, conversation, "approval-after-revocation")
	commitReportTestTask(t, fixture.store, conversation, "task-after-revocation")
	revokedHint := readReportTestHint(t, operator, conversation, protocol.FaceReportSubjectTask)
	if next := list(operator, "", liveTask, 1); len(next.Reports) != 1 || next.Reports[0].ReportID != revokedHint || next.HasMore {
		t.Fatalf("revoked report scope changed the page boundary: %+v", next)
	}
}

func assertReportWireError(t *testing.T, face *wss.SessionConn, messageType string, request any, code protocol.FaceErrorCode) {
	t.Helper()
	if err := face.SendPayload("reports-error", messageType, request); err != nil {
		t.Fatal(err)
	}
	env, payload, err := wss.ReadPayload[protocol.FaceError](face)
	if err != nil || env.Type != protocol.TypeFaceError || payload.Code != code {
		t.Fatalf("%s error = %+v, %v", messageType, payload, err)
	}
}

func readReportTestHint(t *testing.T, face *wss.SessionConn, conversation string, kind protocol.FaceReportSubjectKind) string {
	t.Helper()
	if err := face.Conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	env, event, err := wss.ReadPayload[protocol.FaceEvent](face)
	if err != nil || env.Type != protocol.TypeFaceEvent || event.Type != protocol.FaceEventReportChanged ||
		event.ConversationID != conversation || event.RequestID != "" {
		t.Fatalf("report hint = %+v, %v", event, err)
	}
	if err := protocol.ValidateFacePayload(env.Type, env.Payload); err != nil {
		t.Fatal(err)
	}
	data, err := protocol.StrictDecode[protocol.FaceReportChangedEventData](event.Data)
	if err != nil || data.SubjectKind != kind || data.ReportID == "" {
		t.Fatalf("report hint data = %+v, %v", data, err)
	}
	return data.ReportID
}

func commitReportTestTask(t *testing.T, db *store.Store, conversation, id string) {
	t.Helper()
	now := time.Now().UTC()
	task := remoteexec.Task{TaskID: id, SessionID: conversation, HandID: "hand-test", Tool: "exec_command",
		DetailMode: protocol.FaceDetailModeTransparent, Status: protocol.TaskRunning,
		CreatedAt: now.Add(-time.Second), StartedAt: now.Add(-time.Second), UpdatedAt: now.Add(-time.Second)}
	if err := db.CreateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	task.Status, task.FinishedAt, task.UpdatedAt = protocol.TaskSucceeded, now, now
	if _, err := db.CommitRemoteTask(t.Context(), task, remoteexec.TaskObservationHand); err != nil {
		t.Fatal(err)
	}
}

func commitReportTestApproval(t *testing.T, db *store.Store, conversation, id string) {
	t.Helper()
	now := time.Now().UTC()
	if err := db.CreateApproval(approval.AuditRecord{
		Request: protocol.ApprovalRequest{
			ApprovalID: id, ConversationID: conversation, RequestID: "source-chat", Tool: "write_file",
			Reason: "test approval", ArgsDigest: "test-args-digest", ExpiresAt: now,
		},
		Status: approval.StatusPending, CreatedAt: now.Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishApproval(id, approval.StatusExpired, approval.Resolution{ResolvedAt: now}); err != nil {
		t.Fatal(err)
	}
}
