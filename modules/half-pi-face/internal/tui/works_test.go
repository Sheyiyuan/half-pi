package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestWorkCreationRequiresNegotiationAndBindsSources(t *testing.T) {
	m, conn := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	m.features[protocol.FaceFeatureReports] = struct{}{}
	m.features[protocol.FaceFeatureWork] = struct{}{}
	if !m.mayReadReport(protocol.FaceReportSubjectWork) {
		t.Fatal("Work reports require only the base Work capability")
	}
	m.composer.SetValue("/work-create primary-task baseline-task")
	if _, err := m.submitComposer(); err == nil || m.activityTabAvailable(tabWorks) {
		t.Fatal("an older Mind exposed Work management")
	}
	m.features[protocol.FaceFeatureWorkControl] = struct{}{}
	m.idSource = sequenceIDSource(t, "create")
	cmd, err := m.submitComposer()
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, cmd)
	query, err := protocol.DecodePayload[protocol.FaceWorkCreate](&conn.sent[0])
	if err != nil || query.ConversationID != m.activeID || query.FailedTaskID != "primary-task" || query.BaselineTaskID != "baseline-task" {
		t.Fatalf("Work creation = %+v, %v", query, err)
	}
	work := workTestRecord()
	work.Steps[1].TaskID = "unrelated-task"
	m.applyResult(successfulWorkResult(t, m.activeID, "create", work))
	if m.conn != nil || !strings.Contains(m.status, "unrelated tasks") {
		t.Fatalf("unrelated Work result accepted: %q", m.status)
	}
}

func TestWorkControlRecoversOnASecondConnection(t *testing.T) {
	m, conn := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	for _, feature := range []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureWork, protocol.FaceFeatureWorkControl} {
		m.features[feature] = struct{}{}
	}
	m.idSource = sequenceIDSource(t, "page", "details", "evidence", "takeover", "restored-page", "restored-detail", "resume", "conflict-refresh")
	m.showWorks()
	runCommand(t, m.syncWorks(m.activeID))
	work := workTestRecord()
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "page", workPage(work))))
	if len(conn.sent) != 1 || conn.sent[0].Type != protocol.TypeFaceWorkList {
		t.Fatalf("persisted Work page sent %+v", conn.sent)
	}
	if cmd, _ := m.requestWorkControl(protocol.FaceOperationWorkTakeover); cmd != nil {
		t.Fatal("non-owner could take over from a summary page")
	}
	_, cmd, handled := m.handleOverlayKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !handled {
		t.Fatal("Work detail did not consume Enter")
	}
	runCommand(t, cmd)
	work.ControlAllowed = true
	work.Steps[0].Conclusion = "operator-visible evidence"
	work.Steps[0].Evidence = []protocol.FaceReportEvidenceRef{{Kind: protocol.FaceReportEvidenceTaskLog, ID: "primary-task"}}
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "details", work)))
	if got := m.renderActivityDetail(work.WorkID); !strings.Contains(got, "operator-visible evidence") || !strings.Contains(got, "Attempt attempt-a") {
		t.Fatalf("opened Work detail %q", got)
	}
	runWorkKey(t, m, "e")
	logQuery, err := protocol.DecodePayload[protocol.FaceTaskLog](&conn.sent[2])
	if err != nil || conn.sent[2].Type != protocol.TypeFaceTaskLog || logQuery.TaskID != "primary-task" {
		t.Fatalf("Work evidence did not reuse the task log endpoint: %+v, %v", logQuery, err)
	}
	runWorkKey(t, m, "t")
	control, err := protocol.DecodePayload[protocol.FaceWorkControl](&conn.sent[3])
	if err != nil || conn.sent[3].Type != protocol.TypeFaceWorkTakeover || control.WorkID != work.WorkID || control.ExpectedVersion != 1 {
		t.Fatalf("takeover request = %+v, %v", control, err)
	}
	if cmd, _ := m.requestWorkControl(protocol.FaceOperationWorkResume); cmd != nil {
		t.Fatal("resume was available before takeover confirmed stop")
	}
	oldGeneration := m.generation
	m.Update(sendDoneMsg{generation: oldGeneration, requestID: "takeover"})
	m.disconnect(nil)
	if detail := m.activeConversation().Works.detail; detail != nil {
		t.Fatal("private Work details survived a disconnect")
	}
	other := newFakeConnection(t)
	m.conn, m.state = other, stateReady
	m.generation++
	m.installCapabilities(protocol.FaceCapabilitiesResult{
		Features: []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureWork, protocol.FaceFeatureWorkControl},
		Identity: protocol.FaceIdentity{Scopes: []protocol.FaceScope{
			protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
		}},
	})
	if _, cmd := m.Update(envelopeMsg{generation: oldGeneration}); cmd != nil || m.conn != other {
		t.Fatal("obsolete connection generation changed the Work view")
	}
	runCommand(t, m.syncWorks(m.activeID))
	if len(other.sent) != 2 || other.sent[0].Type != protocol.TypeFaceWorkList || other.sent[1].Type != protocol.TypeFaceWorkGet {
		t.Fatalf("reconnect must rediscover views without replaying a mutation: %+v", other.sent)
	}
	work.Version, work.ControlState = 3, "paused"
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "restored-page", workPage(work))))
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "restored-detail", work)))
	if got := m.renderActivityDetail(work.WorkID); !strings.Contains(got, "taken over") {
		t.Fatalf("restored Work detail %q", got)
	}
	runWorkKey(t, m, "r")
	control, err = protocol.DecodePayload[protocol.FaceWorkControl](&other.sent[2])
	if err != nil || other.sent[2].Type != protocol.TypeFaceWorkResume || control.WorkID != work.WorkID || control.ExpectedVersion != 3 {
		t.Fatalf("resume request = %+v, %v", control, err)
	}
	runCommand(t, m.applyError(protocol.FaceError{RequestID: "resume", ConversationID: m.activeID, Code: protocol.FaceErrorRequestConflict}))
	if len(other.sent) != 4 || other.sent[3].Type != protocol.TypeFaceWorkGet {
		t.Fatalf("stale Work control did not re-read the latest view: %+v", other.sent)
	}
	if cmd, err := m.requestWorkControl(protocol.FaceOperationWorkResume); cmd != nil || err == nil {
		t.Fatal("stale controls remained available while refreshing")
	}
	work.Version++
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "conflict-refresh", work)))
	if current, _ := m.currentWork(); !m.workControlAllowed(current, protocol.FaceOperationWorkResume) || current.Version != work.Version {
		t.Fatalf("fresh paused state did not restore resume: %+v", current)
	}
}

func TestWorkCancelAvailableWithoutTakeoverPermission(t *testing.T) {
	m, conn := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	for _, feature := range []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureWork, protocol.FaceFeatureWorkControl,
		protocol.FaceFeatureWorkCancel} {
		m.features[feature] = struct{}{}
	}
	m.idSource = sequenceIDSource(t, "page", "cancel")
	m.showWorks()
	runCommand(t, m.syncWorks(m.activeID))
	work := workTestRecord()
	work.ControlState, work.ControlAllowed, work.CancelAllowed = "paused", false, true
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "page", workPage(work))))
	if actions := m.workActions(m.activeConversation()); !strings.Contains(actions, "c cancel work") || strings.Contains(actions, "resume") {
		t.Fatalf("paused work actions = %q", actions)
	}
	runWorkKey(t, m, "c")
	request, err := protocol.DecodePayload[protocol.FaceWorkControl](&conn.sent[1])
	if err != nil || conn.sent[1].Type != protocol.TypeFaceWorkCancel || request.WorkID != work.WorkID || request.ExpectedVersion != work.Version {
		t.Fatalf("unexpected cancel request %+v, %v", request, err)
	}
	m.applyAccepted(protocol.FaceAccepted{RequestID: request.RequestID, ConversationID: m.activeID, Operation: protocol.FaceOperationWorkCancel})
	work.Version++
	work.ControlState, work.CancelAllowed = protocol.FaceWorkControlCancelling, false
	m.applyResult(successfulWorkResult(t, m.activeID, "cancel", work))
	if current, _ := m.currentWork(); current.ControlState != protocol.FaceWorkControlCancelling || m.status != "Work cancellation requested" {
		t.Fatalf("unconfirmed cancellation shown as %+v, %q", current, m.status)
	}
	if cmd, err := m.cancelActivitySelection(); cmd != nil || err == nil {
		t.Fatal("cancelling work still offered a fresh cancel")
	}
}

func TestWorkCreateExplicitRetryReusesUnconfirmedRequest(t *testing.T) {
	m, conn := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	features := []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureWork, protocol.FaceFeatureWorkControl}
	for _, feature := range features {
		m.features[feature] = struct{}{}
	}
	m.idSource = sequenceIDSource(t, "create", "page-after-create", "get-after-create")
	input := ParsedCommand{Args: []string{"primary-task", "baseline-task"}}
	first, err := m.createWork(input)
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, first)
	if dup, err := m.createWork(input); dup != nil || err != nil || len(conn.sent) != 1 {
		t.Fatalf("pending Work was submitted twice: %d sends, %v", len(conn.sent), err)
	}
	m.applyAccepted(protocol.FaceAccepted{RequestID: "create", ConversationID: m.activeID, Operation: protocol.FaceOperationWorkCreate})
	m.disconnect(nil)
	if !strings.Contains(m.activeConversation().Notice, "may have completed") {
		t.Fatal("accepted creation with a lost result was treated as unsubmitted")
	}
	reconnected := newFakeConnection(t)
	m.conn, m.state = reconnected, stateReady
	m.generation++
	m.installCapabilities(protocol.FaceCapabilitiesResult{
		Features: features,
		Identity: protocol.FaceIdentity{Scopes: []protocol.FaceScope{
			protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
		}},
	})
	if len(reconnected.sent) != 0 || len(m.pending) != 0 {
		t.Fatal("creation was resent without explicit user input")
	}
	resend, err := m.createWork(input)
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, resend)
	query, err := protocol.DecodePayload[protocol.FaceWorkCreate](&reconnected.sent[0])
	if err != nil || query.RequestID != "create" || query.FailedTaskID != "primary-task" || query.BaselineTaskID != "baseline-task" {
		t.Fatalf("creation retry did not preserve the original intent: %+v, %v", query, err)
	}
	runCommand(t, m.applyResult(successfulWorkResult(t, m.activeID, "create", workTestRecord())))
	if len(m.activeConversation().Works.creates) != 0 {
		t.Fatal("completed create intent was retained")
	}
}

func TestWorkSummaryRevocationClearsCachedPrivateDetail(t *testing.T) {
	m, _ := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	for _, feature := range []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureWork, protocol.FaceFeatureWorkControl} {
		m.features[feature] = struct{}{}
	}
	m.showWorks()
	work := workTestRecord()
	work.ControlAllowed = true
	work.Steps[0].Conclusion = "private conclusion"
	timeline := &m.activeConversation().Works
	timeline.inspected, timeline.detail = work.WorkID, &work
	m.selection = &textSelection{Panel: selectionActivity, Lines: []string{"private conclusion"}}
	revoked := workPage(work)
	revoked.Works[0].ControlAllowed = false
	m.installWorkPage(pendingRequest{ConversationID: m.activeID}, revoked)
	if got := m.renderActivityDetail(work.WorkID); strings.Contains(got, "private conclusion") || timeline.detail != nil || m.selection != nil {
		t.Fatalf("revoked details remain visible: %q", got)
	}
}

func workTestRecord() protocol.FaceWork {
	return protocol.FaceWork{
		WorkID: "work-1", Version: 1, Status: "running",
		Steps: []protocol.FaceWorkStep{
			{Ordinal: 1, HandID: "primary", TaskID: "primary-task", Status: "succeeded", AttemptID: "attempt-a"},
			{Ordinal: 2, HandID: "baseline", TaskID: "baseline-task", Status: "queued", AttemptID: "attempt-b"},
		},
	}
}

func workPage(work protocol.FaceWork) protocol.FaceWorkListResult {
	steps := append([]protocol.FaceWorkStep(nil), work.Steps...)
	for i := range steps {
		steps[i].Conclusion, steps[i].Evidence = "", nil
	}
	work.Steps = steps
	return protocol.FaceWorkListResult{Works: []protocol.FaceWork{work}}
}

func successfulWorkResult(t *testing.T, conversationID, requestID string, value any) protocol.FaceResult {
	t.Helper()
	return protocol.FaceResult{RequestID: requestID, ConversationID: conversationID, Status: protocol.FaceResultSucceeded, Data: resultData(t, value)}
}

func runWorkKey(t *testing.T, m *Model, key string) {
	t.Helper()
	_, cmd, handled := m.handleOverlayKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	if !handled {
		t.Fatalf("Work activity did not handle %q", key)
	}
	runCommand(t, cmd)
}
