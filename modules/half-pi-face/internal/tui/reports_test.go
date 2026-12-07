package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestReportsCatchUpCoalescesHintsAndKeepsHistoryIndependent(t *testing.T) {
	m, conn := readyModel(t)
	const conversationID = "report-conversation"
	m.activeID = conversationID
	m.features[protocol.FaceFeatureReports] = struct{}{}
	m.installSnapshot(validSnapshot(conversationID))
	m.reportPollGeneration = m.generation
	m.idSource = sequenceIDSource(t, "latest", "newer", "older", "task-log", "task-result", "reset-latest")
	conversation := m.conversations[conversationID]
	runCommand(t, m.syncReports(conversationID))
	if len(conn.sent) != 1 || conn.sent[0].Type != protocol.TypeFaceReportList {
		t.Fatalf("initial report sends = %+v", conn.sent)
	}
	hint := protocol.FaceReportChangedEventData{ReportID: "second", SubjectKind: protocol.FaceReportSubjectTask}
	for range 3 {
		if cmd := m.applyReportChanged(conversationID, hint); cmd != nil {
			t.Fatal("report hint started another fetch while one was pending")
		}
	}
	stamp := time.Unix(2, 0).UTC()
	first := protocol.FaceReport{
		ReportID: "first", SubjectKind: protocol.FaceReportSubjectTask, SubjectID: "durable-task", ReportKind: protocol.FaceReportKindTaskTerminal,
		Outcome: protocol.FaceReportOutcomeSucceeded, CreatedAt: stamp, FinishedAt: stamp,
		Evidence: []protocol.FaceReportEvidenceRef{
			{Kind: protocol.FaceReportEvidenceTaskLog, ID: "durable-task"},
			{Kind: protocol.FaceReportEvidenceTaskResult, ID: "durable-task"},
		},
	}
	runCommand(t, m.applyResult(protocol.FaceResult{
		RequestID: "latest", ConversationID: conversationID, Status: protocol.FaceResultSucceeded,
		Data: resultData(t, protocol.FaceReportListResult{Reports: []protocol.FaceReport{first}, OlderCursor: "first", NewerCursor: "first", HasMore: true}),
	}))
	if len(conn.sent) != 2 {
		t.Fatalf("coalesced catch-up sends = %d", len(conn.sent))
	}
	newer, err := protocol.DecodePayload[protocol.FaceReportList](&conn.sent[1])
	if err != nil || newer.After != "first" || newer.Before != "" {
		t.Fatalf("catch-up cursor = %+v, %v", newer, err)
	}
	second := first
	second.ReportID = "second"
	if cmd := m.applyReportChanged(conversationID, hint); cmd != nil {
		t.Fatal("repeat hint was not coalesced")
	}
	if cmd := m.applyResult(protocol.FaceResult{
		RequestID: "newer", ConversationID: conversationID, Status: protocol.FaceResultSucceeded,
		Data: resultData(t, protocol.FaceReportListResult{Reports: []protocol.FaceReport{second}, NewerCursor: "second"}),
	}); cmd != nil {
		t.Fatal("hint for a report returned by the pending query triggered a redundant fetch")
	}
	if cmd := m.applyReportChanged(conversationID, hint); cmd != nil {
		t.Fatal("hint for a known report triggered another fetch")
	}
	if got := m.renderChatContent(conversation, 100); strings.Count(got, "Task succeeded") != 2 {
		t.Fatalf("report timeline = %s", got)
	}
	cmd, err := m.requestReports(conversation, reportPageOlder)
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, cmd)
	older, err := protocol.DecodePayload[protocol.FaceReportList](&conn.sent[2])
	if err != nil || older.Before != "first" || older.After != "" {
		t.Fatalf("backward cursor = %+v, %v", older, err)
	}
	m.activityTab = tabReports
	cmd, err = m.activateActivitySelection()
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, cmd)
	if len(conn.sent) != 5 || conn.sent[3].Type != protocol.TypeFaceTaskLog || conn.sent[4].Type != protocol.TypeFaceTaskResult {
		t.Fatalf("evidence did not use existing commands: %+v", conn.sent)
	}
	runCommand(t, m.applyResult(protocol.FaceResult{
		RequestID: "older", ConversationID: conversationID, Status: protocol.FaceResultFailed,
		ErrorCode: protocol.FaceErrorInvalidRequest, Error: "invalid report cursor",
	}))
	if len(conn.sent) != 6 || len(conversation.Reports.byID) != 0 || len(conversation.TaskLogs) != 0 || len(conversation.TaskResults) != 0 {
		t.Fatal("unusable report anchor did not clear cached reports and evidence before refetching")
	}
	restarted, err := protocol.DecodePayload[protocol.FaceReportList](&conn.sent[5])
	if err != nil || restarted.Before != "" || restarted.After != "" {
		t.Fatalf("replacement report query = %+v, %v", restarted, err)
	}
}

func TestReportRevocationRemovesCachedReportAndEvidence(t *testing.T) {
	m, _ := readyModel(t)
	m.activeID = "conversation"
	m.features[protocol.FaceFeatureReports] = struct{}{}
	m.installSnapshot(validSnapshot(m.activeID))
	conversation := m.conversations[m.activeID]
	conversation.TaskLogs["task"] = &taskLog{Data: "private log"}
	conversation.Reports.byID = map[string]protocol.FaceReport{"r": {
		ReportID: "r", SubjectID: "task", SubjectKind: protocol.FaceReportSubjectTask,
		Outcome: protocol.FaceReportOutcomeSucceeded,
	}}
	conversation.Reports.order = []string{"r"}
	m.activityTab = tabReports
	m.activityViewport.SetContent("private log")
	m.installCapabilities(protocol.FaceCapabilitiesResult{
		Identity: protocol.FaceIdentity{Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeApprove}},
		Features: []protocol.FaceFeature{protocol.FaceFeatureReports},
	})
	if len(conversation.Reports.byID) != 0 || len(conversation.TaskLogs) != 0 || strings.Contains(m.activityViewport.View(), "private log") {
		t.Fatal("report or evidence cache survived credential scope change")
	}
}

func TestRuleAnalysisReportReferenceUsesExplicitChatAndConversationDraft(t *testing.T) {
	m, conn, report, delegation := reportReferenceModel(t)
	conversationID := m.activeID
	m.conversations["other"] = newConversation("other")
	m.conversations["other"].Draft = "other draft"
	m.composer.SetValue("What caused this?")
	// 报告可以先于委派列表更新到达，详情要读取对应的最新终态。
	prior := protocol.FaceDelegation{
		DelegationID: delegation.DelegationID, Version: 1, Origin: protocol.FaceDelegationOriginRuleTrigger,
		Status: protocol.FaceDelegationRunning,
	}
	m.activeConversation().Delegations.byID = map[string]protocol.FaceDelegation{prior.DelegationID: prior}
	m.idSource = sequenceIDSource(t, "detail", "other-subscribe", "original-subscribe", "chat")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	runCommand(t, cmd)
	if len(conn.sent) != 1 || conn.sent[0].Type != protocol.TypeFaceDelegationGet {
		t.Fatalf("report detail should query its delegation: %+v", conn.sent)
	}
	if got := m.renderActivityDetail(report.ReportID); strings.Contains(got, "r add to composer") {
		t.Fatalf("unverified report offered a reference: %q", got)
	}
	m.applyResult(protocol.FaceResult{RequestID: "detail", ConversationID: conversationID, Status: protocol.FaceResultSucceeded, Data: resultData(t, delegation)})
	if got := m.renderActivityDetail(report.ReportID); !strings.Contains(got, "r add to composer") || !strings.Contains(got, report.ReportID) {
		t.Fatalf("verified report detail = %q", got)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	want := "What caused this?\nRule analysis report: " + report.ReportID + "\n"
	if cmd != nil || len(conn.sent) != 1 || m.overlay != overlayNone || m.focus != focusComposer || m.composer.Value() != want {
		t.Fatalf("reference must only change the draft: focus=%v, value=%q, sends=%d", m.focus, m.composer.Value(), len(conn.sent))
	}
	m.overlay, m.activityDetail = overlayActivity, true
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if m.composer.Value() != want {
		t.Fatalf("repeated reference changed the draft: %q", m.composer.Value())
	}
	if _, err := m.openConversation("other"); err != nil || m.composer.Value() != "other draft" {
		t.Fatalf("reference crossed conversations: draft=%q, error=%v", m.composer.Value(), err)
	}
	if _, err := m.openConversation(conversationID); err != nil || m.composer.Value() != want {
		t.Fatalf("reference lost from original draft: draft=%q, error=%v", m.composer.Value(), err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if m.composer.Value() != "" {
		t.Fatal("clear retained a report reference")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlZ})
	if m.composer.Value() != want {
		t.Fatalf("undo did not restore the draft reference: %q", m.composer.Value())
	}
	m.state = stateOffline
	if cmd, err := m.submitComposer(); cmd != nil || err == nil || m.composer.Value() != want {
		t.Fatal("offline send failed to preserve the draft")
	}
	m.state = stateReady
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	runCommand(t, cmd)
	if len(conn.sent) != 2 || conn.sent[1].Type != protocol.TypeFaceChat {
		t.Fatalf("explicit Enter should send one ordinary Chat: %+v", conn.sent)
	}
	chat, err := protocol.DecodePayload[protocol.FaceChat](&conn.sent[1])
	if err != nil || chat.Content != want || chat.ConversationID != conversationID || chat.Delegation != nil || m.composer.Value() != "" {
		t.Fatalf("outgoing report reference = %+v, %v", chat, err)
	}
}

func TestRuleAnalysisReportReferenceRequiresOriginAndCurrentAccess(t *testing.T) {
	m, conn, report, delegation := reportReferenceModel(t)
	conversation := m.activeConversation()
	m.activityDetail = true
	m.composer.SetValue("unchanged")
	conversation.Delegations.byID = make(map[string]protocol.FaceDelegation)
	ordinary := delegation
	ordinary.Origin, ordinary.ParentChatID = "", "parent-chat"
	conversation.Delegations.byID[delegation.DelegationID] = ordinary
	if got := m.renderActivityDetail(report.ReportID); strings.Contains(got, "r add to composer") || m.referenceSelectedRuleAnalysisReport() == nil {
		t.Fatal("ordinary delegation qualified as a rule analysis report")
	}
	conversation.Delegations.byID[delegation.DelegationID] = delegation
	delete(m.scopes, protocol.FaceScopeChat)
	if got := m.renderActivityDetail(report.ReportID); strings.Contains(got, "r add to composer") || m.referenceSelectedRuleAnalysisReport() == nil {
		t.Fatal("read access allowed adding a report to Chat")
	}
	m.scopes[protocol.FaceScopeChat] = struct{}{}
	delete(m.features, protocol.FaceFeatureRuleAnalysis)
	if got := m.renderActivityDetail(report.ReportID); strings.Contains(got, "r add to composer") || m.referenceSelectedRuleAnalysisReport() == nil {
		t.Fatal("unnegotiated rule analysis report qualified as a reference")
	}
	if got := m.composer.Value(); got != "unchanged" || len(conn.sent) != 0 {
		t.Fatalf("rejected report changed the draft or sent a command: %q, %d sends", got, len(conn.sent))
	}
}

func reportReferenceModel(t *testing.T) (*Model, *fakeConnection, protocol.FaceReport, protocol.FaceDelegation) {
	t.Helper()
	m, conn := readyModel(t)
	m.activeID = "rule-conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	for _, feature := range []protocol.FaceFeature{
		protocol.FaceFeatureReports, protocol.FaceFeatureDelegations, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis,
	} {
		m.features[feature] = struct{}{}
	}
	stamp := time.Now().UTC()
	report := protocol.FaceReport{
		ReportID: "1234567890abcdef", SubjectID: "rule-delegation", SubjectKind: protocol.FaceReportSubjectDelegation,
		ReportKind: protocol.FaceReportKindDelegationTerminal, Outcome: protocol.FaceReportOutcomeSucceeded,
		CreatedAt: stamp, FinishedAt: stamp,
	}
	delegation := protocol.FaceDelegation{
		DelegationID: report.SubjectID, HandID: "hand", Version: 2, Origin: protocol.FaceDelegationOriginRuleTrigger,
		TriggerID: "trigger", SourceReportID: "source-report", CreatedAt: stamp, FinishedAt: &stamp,
		Status: protocol.FaceDelegationSucceeded, Reason: "completed", ReportID: report.ReportID,
	}
	m.activeConversation().Reports.byID = map[string]protocol.FaceReport{report.ReportID: report}
	m.activeConversation().Reports.order = []string{report.ReportID}
	m.overlay, m.focus, m.activityTab = overlayActivity, focusOverlay, tabReports
	return m, conn, report, delegation
}
