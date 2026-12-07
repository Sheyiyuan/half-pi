package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestDelegationCommandBindsOnlyTheExplicitChat(t *testing.T) {
	m, conn := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	m.composer.SetValue("/delegate hand task-a,task-b Inspect known build results")
	if _, err := m.submitComposer(); err == nil {
		t.Fatal("unnegotiated delegation command accepted")
	}
	m.features[protocol.FaceFeatureDelegations] = struct{}{}
	m.activeConversation().Tasks["task-a"] = protocol.TaskSummary{HandID: "different"}
	if _, err := m.submitComposer(); err == nil {
		t.Fatal("task from a different Hand accepted")
	}
	m.activeConversation().Tasks["task-a"] = protocol.TaskSummary{HandID: "hand"}
	m.idSource = sequenceIDSource(t, "chat")
	cmd, err := m.submitComposer()
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, cmd)
	chat, err := protocol.DecodePayload[protocol.FaceChat](&conn.sent[0])
	if err != nil || chat.Delegation == nil || chat.Delegation.HandID != "hand" ||
		!slices.Equal(chat.Delegation.TaskIDs, []string{"task-a", "task-b"}) || chat.Content != "Inspect known build results" {
		t.Fatalf("outbound Chat = %+v, %v", chat, err)
	}
}

func TestDelegationActivityReloadsPersistentStateAndClearsRevokedDetails(t *testing.T) {
	m, conn := readyModel(t)
	m.activeID = "conversation"
	m.installSnapshot(validSnapshot(m.activeID))
	m.features[protocol.FaceFeatureDelegations] = struct{}{}
	m.idSource = sequenceIDSource(t, "page", "catch-up", "cancel", "reconnect")
	m.showDelegations()
	runCommand(t, m.syncDelegations(m.activeID))
	hint := protocol.FaceDelegationChangedEventData{DelegationID: "d", Version: 2}
	if cmd := m.applyDelegationChanged(m.activeID, hint); cmd != nil {
		t.Fatal("change hint issued a parallel page query")
	}
	stamp := time.Now().UTC()
	record := protocol.FaceDelegation{DelegationID: "d", HandID: "hand", ParentChatID: "parent",
		Version: 1, Status: protocol.FaceDelegationQueued, CreatedAt: stamp}
	page := func(request string, next string) protocol.FaceResult {
		return protocol.FaceResult{RequestID: request, ConversationID: m.activeID, Status: protocol.FaceResultSucceeded,
			Data: resultData(t, protocol.FaceDelegationListResult{Delegations: []protocol.FaceDelegation{record}, NextCursor: next})}
	}
	runCommand(t, m.applyResult(page("page", "previous")))
	if len(conn.sent) != 2 || conn.sent[1].Type != protocol.TypeFaceDelegationList {
		t.Fatalf("outbound delegation pages = %+v", conn.sent)
	}
	record.Version, record.Status, record.StartedAt = 2, protocol.FaceDelegationRunning, &stamp
	runCommand(t, m.applyResult(page("catch-up", "previous")))
	cmd, err := m.cancelActivitySelection()
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, cmd)
	query, err := protocol.DecodePayload[protocol.FaceDelegationCancel](&conn.sent[2])
	if err != nil || query.DelegationID != "d" {
		t.Fatalf("cancellation = %+v, %v", query, err)
	}
	record.Version, record.CancelRequestedAt = 3, &stamp
	if cmd := m.applyResult(protocol.FaceResult{RequestID: "cancel", ConversationID: m.activeID, Status: protocol.FaceResultSucceeded,
		Data: resultData(t, record)}); cmd != nil {
		t.Fatal("cancellation acknowledgement unexpectedly initiated a command")
	}
	if got := m.renderActivityDetail("d"); !strings.Contains(got, "cancellation requested") {
		t.Fatalf("unconfirmed cancellation detail = %q", got)
	}
	m.resetDelegations()
	runCommand(t, m.syncDelegations(m.activeID))
	record.Version, record.Status, record.Reason, record.FinishedAt, record.ReportID = 4, protocol.FaceDelegationCancelled, "cancelled", &stamp, "report"
	runCommand(t, m.applyResult(page("reconnect", "")))
	m.features[protocol.FaceFeatureReports] = struct{}{}
	if !m.mayReadReport(protocol.FaceReportSubjectDelegation) || m.activeConversation().Delegations.byID["d"].Status != protocol.FaceDelegationCancelled {
		t.Fatal("persisted cancellation or report was not recovered")
	}
	m.installCapabilities(protocol.FaceCapabilitiesResult{
		Identity: protocol.FaceIdentity{Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead}},
		Features: []protocol.FaceFeature{protocol.FaceFeatureReports},
	})
	if len(m.activeConversation().Delegations.byID) != 0 || m.mayReadReport(protocol.FaceReportSubjectDelegation) {
		t.Fatal("delegation access survived credential scope change")
	}
}
