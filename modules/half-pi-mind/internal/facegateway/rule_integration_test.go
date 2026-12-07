package facegateway

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/testhand"
)

func TestEncryptedRuleReportNegotiationAndAnalysisGrant(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	fixture.gateway.ruleAnalysisEnabled = true
	const conversation, handID, taskID, ruleID = "rule-conversation", "rule-hand", "rule-task", "task-failed-rule"
	createConversation(t, fixture, conversation)
	readerScopes := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeChat}
	ownerScopes := append(slices.Clone(readerScopes), protocol.FaceScopeRulesManage, protocol.FaceScopeTasksCancel)
	owner, err := fixture.store.AddFaceToken("rule-owner", ownerScopes)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := fixture.store.AddFaceToken("rule-reader", readerScopes)
	if err != nil {
		t.Fatal(err)
	}
	legacyOwner, err := fixture.store.AddFaceToken("legacy-rule-owner", ownerScopes)
	if err != nil {
		t.Fatal(err)
	}
	handCredential, err := fixture.store.AddHandCredential(handID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	task := remoteexec.Task{
		TaskID: taskID, SessionID: conversation, HandID: handID, Tool: "exec_command", Status: protocol.TaskRunning,
		CreatedAt: now.Add(-time.Minute), StartedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	}
	if err := fixture.store.CreateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.ConfigureRule(t.Context(), rules.Rule{
		ID: ruleID, Revision: 1, ConversationID: conversation, GroupID: fixture.conversations.GroupID(),
		HandID: handID, PrincipalID: strconv.FormatInt(owner.ID, 10), TaskIDs: []string{taskID}, ExpiresAt: now.Add(time.Hour),
	}, now); err != nil {
		t.Fatal(err)
	}
	url := startGatewayWireServer(t, fixture)
	hand, err := wss.NewClient(url).ConnectAndRegister(wss.Credentials{
		Label: handCredential.Label, Type: protocol.PeerHand, Token: handCredential.Token, ApplicationKey: handCredential.ApplicationKey,
		Info: &protocol.HandInfo{Hostname: "dev", OS: "linux", Arch: "amd64", WorkDir: testhand.Workspace},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hand.Conn.Close() })
	modern := connectWireFace(t, url, owner.Label, owner.Token, owner.ApplicationKey)
	legacy := connectWireFace(t, url, legacyOwner.Label, legacyOwner.Token, legacyOwner.ApplicationKey)
	statusOnly := connectWireFace(t, url, reader.Label, reader.Token, reader.ApplicationKey)
	capabilities := func(face *wss.SessionConn, feature ...protocol.FaceFeature) protocol.FaceCapabilitiesResult {
		t.Helper()
		accept := make([]string, 0, len(feature))
		for _, value := range feature {
			accept = append(accept, string(value))
		}
		return historyCommand[protocol.FaceCapabilitiesResult](t, face, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: "caps", AcceptFeatures: accept})
	}
	initial := capabilities(legacy, protocol.FaceFeatureReports, protocol.FaceFeatureDelegations, protocol.FaceFeatureRuleAnalysis)
	if slices.Contains(initial.Features, protocol.FaceFeatureRuleAnalysis) || slices.Contains(initial.Identity.Scopes, protocol.FaceScopeRulesManage) {
		t.Fatalf("legacy capability projection = %+v", initial)
	}
	initial = capabilities(modern, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis)
	if slices.Contains(initial.Features, protocol.FaceFeatureRuleReports) || slices.Contains(initial.Features, protocol.FaceFeatureRuleAnalysis) {
		t.Fatalf("accepted features without their prerequisites: %+v", initial.Features)
	}
	initial = capabilities(modern, protocol.FaceFeatureReports, protocol.FaceFeatureDelegations)
	if slices.Contains(initial.Features, protocol.FaceFeatureRuleReports) {
		t.Fatalf("enabled an earlier rejected request: %+v", initial.Features)
	}
	upgraded := capabilities(modern, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis)
	if !slices.Contains(upgraded.Features, protocol.FaceFeatureRuleAnalysis) || !slices.Contains(upgraded.Identity.Scopes, protocol.FaceScopeRulesManage) {
		t.Fatalf("rule capability upgrade = %+v", upgraded)
	}
	capabilities(statusOnly, protocol.FaceFeatureReports, protocol.FaceFeatureDelegations, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis)
	expires := now.Add(30*time.Minute + time.Microsecond)
	grantRequest := protocol.FaceRuleAnalysisSet{
		RequestID: "grant", ConversationID: conversation, RuleID: ruleID, Enabled: true, ExpiresAt: &expires,
	}
	assertReportWireError(t, statusOnly, protocol.TypeFaceRuleAnalysisSet, grantRequest, protocol.FaceErrorForbidden)
	assertReportWireError(t, legacy, protocol.TypeFaceRuleAnalysisSet, grantRequest, protocol.FaceErrorInvalidRequest)
	setGrant := func(request protocol.FaceRuleAnalysisSet) protocol.FaceRuleAnalysisSetResult {
		t.Helper()
		return historyCommand[protocol.FaceRuleAnalysisSetResult](t, modern, protocol.TypeFaceRuleAnalysisSet,
			protocol.FaceOperationRuleAnalysisSet, request)
	}
	grant := setGrant(grantRequest)
	if !grant.Enabled || grant.RuleID != ruleID || grant.Revision != 1 || grant.AllowResult || grant.ExpiresAt.UnixMilli() != expires.UnixMilli() {
		t.Fatalf("rule authorization = %+v", grant)
	}
	fixture.hub.RemoveByType(hub.PeerHand, handID)
	if replay := setGrant(grantRequest); replay.Revision != grant.Revision || !replay.Enabled {
		t.Fatalf("enable replay = %+v", replay)
	}
	conflict := grantRequest
	conflict.AllowResult = true
	assertReportWireError(t, modern, protocol.TypeFaceRuleAnalysisSet, conflict, protocol.FaceErrorRequestConflict)

	subscribe := protocol.FaceSubscribe{RequestID: "subscribe", ConversationIDs: []string{conversation},
		EventTypes: []protocol.FaceEventType{protocol.FaceEventReportChanged}}
	for _, face := range []*wss.SessionConn{modern, legacy} {
		historyAccept(t, face, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, subscribe)
	}
	task.Status, task.FinishedAt, task.UpdatedAt = protocol.TaskFailed, now, now
	if _, err := fixture.store.CommitRemoteTask(t.Context(), task, remoteexec.TaskObservationHand); err != nil {
		t.Fatal(err)
	}
	if n, err := fixture.store.EvaluateRule(t.Context(), now, rules.EvaluationBatch); err != nil || n != 1 {
		t.Fatalf("evaluate rule = %d, %v", n, err)
	}
	sourceReportID := readReportTestHint(t, modern, conversation, protocol.FaceReportSubjectTask)
	readReportTestHint(t, legacy, conversation, protocol.FaceReportSubjectTask)
	ruleReportID := readReportTestHint(t, modern, conversation, protocol.FaceReportSubjectRuleTrigger)
	list := func(face *wss.SessionConn) protocol.FaceReportListResult {
		t.Helper()
		return historyCommand[protocol.FaceReportListResult](t, face, protocol.TypeFaceReportList, protocol.FaceOperationReportList,
			protocol.FaceReportList{RequestID: "latest", ConversationID: conversation, Limit: 1})
	}
	if page := list(legacy); len(page.Reports) != 1 || page.Reports[0].SubjectKind != protocol.FaceReportSubjectTask || page.HasMore {
		t.Fatalf("new event or report reached legacy Face: %+v", page)
	}
	page := list(modern)
	if len(page.Reports) != 1 || page.Reports[0].ReportID != ruleReportID || !page.HasMore ||
		!slices.Equal(page.Reports[0].Evidence, []protocol.FaceReportEvidenceRef{{Kind: protocol.FaceReportEvidenceTaskStatus, ID: taskID}}) {
		t.Fatalf("rule report page = %+v", page)
	}
	historyAccept(t, legacy, protocol.TypeFaceReportList, protocol.FaceOperationReportList,
		protocol.FaceReportList{RequestID: "rule-anchor", ConversationID: conversation, After: ruleReportID})
	if _, result, err := wss.ReadPayload[protocol.FaceResult](legacy); err != nil || result.ErrorCode != protocol.FaceErrorInvalidRequest {
		t.Fatalf("legacy rule cursor = %+v, %v", result, err)
	}

	subscribe.EventTypes = append(subscribe.EventTypes, protocol.FaceEventDelegationChanged)
	for _, face := range []*wss.SessionConn{modern, legacy} {
		historyAccept(t, face, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, subscribe)
	}
	if processed, err := fixture.store.EvaluateRuleAnalysis(t.Context(), time.Now(), rules.EvaluationBatch); err != nil || processed != 1 {
		t.Fatalf("evaluate rule analysis = %d, %v", processed, err)
	}
	readDelegationHint := func() protocol.FaceDelegationChangedEventData {
		t.Helper()
		_, event, err := wss.ReadPayload[protocol.FaceEvent](modern)
		if err != nil || event.Type != protocol.FaceEventDelegationChanged {
			t.Fatalf("delegation hint = %+v, %v", event, err)
		}
		data, err := protocol.StrictDecode[protocol.FaceDelegationChangedEventData](event.Data)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	analysis := readDelegationHint()
	listDelegations := func(face *wss.SessionConn, parent string) []protocol.FaceDelegation {
		t.Helper()
		return historyCommand[protocol.FaceDelegationListResult](t, face, protocol.TypeFaceDelegationList, protocol.FaceOperationDelegationList,
			protocol.FaceDelegationList{RequestID: "delegations", ConversationID: conversation, ParentChatID: parent}).Delegations
	}
	if records := listDelegations(legacy, ""); len(records) != 0 {
		t.Fatalf("legacy Face received rule delegations: %+v", records)
	}
	if records := listDelegations(modern, "parent-chat"); len(records) != 0 {
		t.Fatalf("parent Chat query received rule delegations: %+v", records)
	}
	view := historyCommand[protocol.FaceDelegation](t, modern, protocol.TypeFaceDelegationGet, protocol.FaceOperationDelegationGet,
		protocol.FaceDelegationGet{RequestID: "analysis", ConversationID: conversation, DelegationID: analysis.DelegationID})
	if view.ParentChatID != "" || view.Origin != protocol.FaceDelegationOriginRuleTrigger || view.TriggerID != page.Reports[0].SubjectID || view.SourceReportID != sourceReportID {
		t.Fatalf("rule delegation origin = %+v", view)
	}
	assertReportWireError(t, legacy, protocol.TypeFaceDelegationCancel, protocol.FaceDelegationCancel{
		RequestID: "legacy-cancel", ConversationID: conversation, DelegationID: analysis.DelegationID,
	}, protocol.FaceErrorDelegationNotFound)
	terminal, err := fixture.store.CancelFaceDelegation(t.Context(), strconv.FormatInt(owner.ID, 10), "cancel-rule-analysis",
		conversation, fixture.conversations.GroupID(), analysis.DelegationID, time.Now(), true)
	if err != nil || terminal.ReportID == "" {
		t.Fatalf("cancel rule delegation = %+v, %v", terminal, err)
	}
	readDelegationHint()
	if got := readReportTestHint(t, modern, conversation, protocol.FaceReportSubjectDelegation); got != terminal.ReportID {
		t.Fatalf("terminal rule delegation report hint = %q, want %q", got, terminal.ReportID)
	}
	if page := list(legacy); len(page.Reports) != 1 || page.Reports[0].SubjectKind != protocol.FaceReportSubjectTask || page.HasMore {
		t.Fatalf("legacy Face received rule delegation report: %+v", page)
	}
	if withdrawn := setGrant(protocol.FaceRuleAnalysisSet{
		RequestID: "revoke", ConversationID: conversation, RuleID: ruleID, ExpectedRevision: grant.Revision,
	}); withdrawn.Enabled || withdrawn.Revision != 2 || withdrawn.ExpiresAt != nil {
		t.Fatalf("withdraw rule grant = %+v", withdrawn)
	}
}
