package tui

import (
	"strings"
	"testing"
	"time"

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
