package facegateway

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestEncryptedFaceDelegationGrantRecoveryCancellationAndReports(t *testing.T) {
	const (
		conversationID = "delegation-conversation"
		handID         = "build-hand"
		taskID         = "123456789abcdef0"
		conclusion     = "The diagnostic found a recoverable compilation error."
	)
	delegate := llm.ScriptedStep{
		Check: func(request *llm.LLMRequest) error {
			if !slices.ContainsFunc(request.Tools, func(tool llm.ToolDef) bool { return tool.Name == delegation.ToolName }) {
				return fmt.Errorf("delegate was absent from the explicitly authorized Chat")
			}
			return nil
		},
		Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "delegate-call", Name: delegation.ToolName,
			Args: `{"brief":"inspect the build"}`}}},
	}
	complete := llm.ScriptedStep{Response: llm.LLMResponse{Content: "The request was queued."}}
	fixture := newGatewayFixtureWithProvider(t, 32, llm.NewScriptedProvider(delegate, complete, delegate, complete))
	createConversation(t, fixture, conversationID)
	createConversation(t, fixture, "other-conversation")
	workspace := lifecycle.HashString("/build")
	now := time.Now().UTC()
	task := remoteexec.Task{TaskID: taskID, SessionID: conversationID, HandID: handID, Tool: "build",
		WorkspaceDigest: workspace, ContractDigest: lifecycle.HashString("build"), DetailMode: protocol.FaceDetailModeTransparent,
		Status: protocol.TaskSucceeded, CreatedAt: now, UpdatedAt: now, FinishedAt: now}
	if err := fixture.store.CreateRemoteTask(task); err != nil {
		t.Fatal(err)
	}
	var pilotEnabled atomic.Bool
	fixture.gateway.delegations = delegation.NewService(fixture.store)
	fixture.gateway.delegationAllowed = func(_ context.Context, conversation, principal string) bool {
		return pilotEnabled.Load() && conversation == conversationID && principal != ""
	}
	fixture.gateway.delegationGrant = func(_ context.Context, conversation, hand string, tasks []string) (delegation.Grant, error) {
		if conversation != conversationID || hand != handID || !slices.Equal(tasks, []string{taskID}) {
			return delegation.Grant{}, delegation.ErrForbidden
		}
		return delegation.Grant{HandID: hand, WorkspaceDigest: workspace, TaskIDs: tasks}, nil
	}

	url := startGatewayWireServer(t, fixture)
	readScopes := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}
	connect := func(label string, scopes []protocol.FaceScope, features ...protocol.FaceFeature) *wss.SessionConn {
		t.Helper()
		credential, err := fixture.store.AddFaceToken(label, scopes)
		if err != nil {
			t.Fatal(err)
		}
		peer := connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)
		caps := protocol.FaceCapabilitiesGet{RequestID: "delegation-capabilities"}
		for _, feature := range features {
			caps.AcceptFeatures = append(caps.AcceptFeatures, string(feature))
		}
		got := historyCommand[protocol.FaceCapabilitiesResult](t, peer, protocol.TypeFaceCapabilitiesGet, protocol.FaceOperationCapabilitiesGet, caps)
		for _, feature := range features {
			if !slices.Contains(got.Features, feature) {
				t.Fatalf("missing feature %s in %v", feature, got.Features)
			}
		}
		return peer
	}
	parent := connect("delegation-parent", append(slices.Clone(readScopes), protocol.FaceScopeChat),
		protocol.FaceFeatureDelegations, protocol.FaceFeatureReports, protocol.FaceFeatureChatCorrelation)
	reader := connect("delegation-reader", append(slices.Clone(readScopes), protocol.FaceScopeTasksCancel),
		protocol.FaceFeatureDelegations, protocol.FaceFeatureReports)
	legacy := connect("delegation-legacy", append(slices.Clone(readScopes), protocol.FaceScopeChat), protocol.FaceFeatureReports)

	explicit := protocol.FaceChat{RequestID: "do-delegation", ConversationID: conversationID, Content: "Review the last build",
		Delegation: &protocol.FaceDelegationAuthorization{HandID: handID, TaskIDs: []string{taskID}}}
	assertReportWireError(t, parent, protocol.TypeFaceChat, explicit, protocol.FaceErrorForbidden)
	pilotEnabled.Store(true)
	assertReportWireError(t, legacy, protocol.TypeFaceChat, explicit, protocol.FaceErrorInvalidRequest)
	startChat := func(requestID string) string {
		t.Helper()
		explicit.RequestID = requestID
		if err := parent.SendPayload("delegate-chat", protocol.TypeFaceChat, explicit); err != nil {
			t.Fatal(err)
		}
		env, accepted, err := wss.ReadPayload[protocol.FaceAccepted](parent)
		if err != nil || env.Type != protocol.TypeFaceAccepted || accepted.RequestID != requestID {
			t.Fatalf("parent Chat accepted = %+v, %v", accepted, err)
		}
		env, result, err := wss.ReadPayload[protocol.FaceResult](parent)
		if err != nil || env.Type != protocol.TypeFaceResult || result.Status != protocol.FaceResultSucceeded {
			t.Fatalf("parent Chat terminal = %+v, %v", result, err)
		}
		if accepted.ChatID != "" {
			return accepted.ChatID
		}
		return accepted.RequestID
	}
	firstParent := startChat("first-delegation")
	secondParent := startChat("second-delegation")
	list := func(parentChat, cursor string) protocol.FaceDelegationListResult {
		t.Helper()
		return historyCommand[protocol.FaceDelegationListResult](t, reader, protocol.TypeFaceDelegationList, protocol.FaceOperationDelegationList,
			protocol.FaceDelegationList{RequestID: "list-delegations", ConversationID: conversationID, ParentChatID: parentChat,
				Cursor: cursor, Limit: 1})
	}
	latest := list("", "")
	if len(latest.Delegations) != 1 || latest.Delegations[0].ParentChatID != secondParent || latest.NextCursor == "" {
		t.Fatalf("latest delegation page = %+v", latest)
	}
	secondID := latest.Delegations[0].DelegationID
	older := list("", latest.NextCursor)
	if len(older.Delegations) != 1 || older.Delegations[0].ParentChatID != firstParent || older.NextCursor != "" {
		t.Fatalf("older delegation page = %+v", older)
	}
	first := older.Delegations[0]
	if filtered := list(firstParent, ""); len(filtered.Delegations) != 1 || filtered.Delegations[0].DelegationID != first.DelegationID {
		t.Fatalf("parent correlation recovery = %+v", filtered)
	}
	assertReportWireError(t, reader, protocol.TypeFaceDelegationList, protocol.FaceDelegationList{
		RequestID: "wrong-filter", ConversationID: conversationID, ParentChatID: firstParent, Cursor: latest.NextCursor,
	}, protocol.FaceErrorInvalidRequest)
	assertReportWireError(t, reader, protocol.TypeFaceDelegationGet, protocol.FaceDelegationGet{
		RequestID: "wrong-conversation", ConversationID: "other-conversation", DelegationID: first.DelegationID,
	}, protocol.FaceErrorDelegationNotFound)

	groupID := fixture.conversations.GroupID()
	started, err := fixture.store.ClaimDelegation(t.Context(), first.DelegationID, first.Version, time.Now())
	if err != nil || started.Status != delegation.StatusRunning {
		t.Fatalf("fixture claim = %+v, %v", started, err)
	}
	status := delegation.EvidenceRef{TaskID: taskID, Kind: delegation.EvidenceStatus}
	readLog := delegation.EvidenceRef{TaskID: taskID, Kind: delegation.EvidenceLog, Limit: 32}
	_, err = fixture.store.FinishDelegation(t.Context(), started.ID, delegation.StatusRunning,
		delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted, Result: &delegation.Result{
			Summary: conclusion, NeedsUser: true, Evidence: []delegation.EvidenceRef{status}, ReadEvidence: []delegation.EvidenceRef{status, readLog},
		}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	historyAccept(t, reader, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, protocol.FaceSubscribe{
		RequestID: "reader-summary", ConversationIDs: []string{conversationID}, DetailMode: protocol.FaceDetailModeSummary,
		EventTypes: []protocol.FaceEventType{protocol.FaceEventTaskChanged},
	})
	get := func(face *wss.SessionConn, id string) protocol.FaceDelegation {
		t.Helper()
		return historyCommand[protocol.FaceDelegation](t, face, protocol.TypeFaceDelegationGet, protocol.FaceOperationDelegationGet,
			protocol.FaceDelegationGet{RequestID: "get-delegation", ConversationID: conversationID, DelegationID: id})
	}
	if got := get(parent, started.ID); got.Conclusion != conclusion || len(got.Evidence) != 1 ||
		got.Evidence[0].Kind != protocol.FaceReportEvidenceTaskStatus || !got.NeedsAction {
		t.Fatalf("authorized detail = %+v", got)
	}
	if got := get(reader, started.ID); got.Conclusion != "" || len(got.Evidence) != 1 ||
		got.Evidence[0].Kind != protocol.FaceReportEvidenceTaskStatus || got.NeedsAction {
		t.Fatalf("summary Face read a conclusion derived from a log it cannot access: %+v", got)
	}

	historyAccept(t, parent, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, protocol.FaceSubscribe{
		RequestID: "parent-subscribe", ConversationIDs: []string{conversationID},
		EventTypes: []protocol.FaceEventType{protocol.FaceEventDelegationChanged, protocol.FaceEventReportChanged},
	})
	cancel := protocol.FaceDelegationCancel{RequestID: "cancel-from-another-face", ConversationID: conversationID, DelegationID: secondID}
	cancelled := historyCommand[protocol.FaceDelegation](t, reader, protocol.TypeFaceDelegationCancel, protocol.FaceOperationDelegationCancel, cancel)
	if cancelled.Status != protocol.FaceDelegationCancelled || cancelled.ReportID == "" || cancelled.CancelRequestedAt == nil {
		t.Fatalf("cancelled state = %+v", cancelled)
	}
	if replay := historyCommand[protocol.FaceDelegation](t, reader, protocol.TypeFaceDelegationCancel, protocol.FaceOperationDelegationCancel, cancel); replay.Version != cancelled.Version || replay.ReportID != cancelled.ReportID {
		t.Fatalf("duplicate cancellation changed state: %+v", replay)
	}
	cancel.DelegationID = first.DelegationID
	assertReportWireError(t, reader, protocol.TypeFaceDelegationCancel, cancel, protocol.FaceErrorRequestConflict)
	assertDelegationHints(t, parent, conversationID, cancelled)
	byReport := func(face *wss.SessionConn) protocol.FaceReportListResult {
		t.Helper()
		return historyCommand[protocol.FaceReportListResult](t, face, protocol.TypeFaceReportList, protocol.FaceOperationReportList,
			protocol.FaceReportList{RequestID: "list-delegation-reports", ConversationID: conversationID})
	}
	if visible := byReport(reader); len(visible.Reports) != 2 || visible.Reports[0].NeedsAction ||
		visible.Reports[1].ReportID != cancelled.ReportID || visible.Reports[1].SubjectKind != protocol.FaceReportSubjectDelegation {
		t.Fatalf("dual feature reports = %+v", visible)
	}
	if hidden := byReport(legacy); len(hidden.Reports) != 0 || hidden.HasMore {
		t.Fatalf("reports-only Face observed delegation reports: %+v", hidden)
	}
	if persisted, err := fixture.store.GetFaceDelegation(t.Context(), conversationID, groupID, secondID); err != nil || persisted.ReportID != cancelled.ReportID {
		t.Fatalf("Face result differs from persisted cancellation: %+v, %v", persisted, err)
	}
	_, err = fixture.store.UpdateFaceTokenAudited("label", "delegation-reader", readScopes, store.ManagementAudit{
		RequestID: "revoke-delegation-cancel", Source: "ipc", Actor: "tester", Operation: "face.update", TargetType: "face", CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel.DelegationID = secondID
	assertReportWireError(t, reader, protocol.TypeFaceDelegationCancel, cancel, protocol.FaceErrorForbidden)

	previous, err := fixture.store.FaceIdentityByLabel("delegation-reader")
	if err != nil || previous == nil {
		t.Fatalf("capture authenticated reader = %+v, %v", previous, err)
	}
	_, err = fixture.store.UpdateFaceTokenAudited("label", "delegation-reader", []protocol.FaceScope{protocol.FaceScopeSessionsRead}, store.ManagementAudit{
		RequestID: "revoke-delegation-read", Source: "ipc", Actor: "tester", Operation: "face.update", TargetType: "face", CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟已经完成命令入口鉴权、随后在详情交付前撤销 read 权限。
	stale := newGatewayTestConnection(2, *previous)
	defer stale.cancel()
	stale.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureDelegations: {}}
	fixture.gateway.handleDelegationGet(stale, *previous, commandEnvelope(t, protocol.TypeFaceDelegationGet, protocol.FaceDelegationGet{
		RequestID: "get-after-revocation", ConversationID: conversationID, DelegationID: first.DelegationID,
	}))
	if response := nextPayload[protocol.FaceError](t, stale, protocol.TypeFaceError); response.Code != protocol.FaceErrorForbidden {
		t.Fatalf("earlier authorization survived revocation: %+v", response)
	}
}

func assertDelegationHints(t *testing.T, face *wss.SessionConn, conversationID string, terminal protocol.FaceDelegation) {
	t.Helper()
	var changed, reported bool
	for !changed || !reported {
		env, event, err := wss.ReadPayload[protocol.FaceEvent](face)
		if err != nil || env.Type != protocol.TypeFaceEvent || event.ConversationID != conversationID {
			t.Fatalf("delegation hint = %+v, %v", event, err)
		}
		switch event.Type {
		case protocol.FaceEventDelegationChanged:
			hint, err := protocol.StrictDecode[protocol.FaceDelegationChangedEventData](event.Data)
			if err != nil {
				t.Fatal(err)
			}
			changed = changed || hint.DelegationID == terminal.DelegationID && hint.Version == terminal.Version
		case protocol.FaceEventReportChanged:
			hint, err := protocol.StrictDecode[protocol.FaceReportChangedEventData](event.Data)
			if err != nil {
				t.Fatal(err)
			}
			reported = reported || hint.ReportID == terminal.ReportID && hint.SubjectKind == protocol.FaceReportSubjectDelegation
		}
	}
}
