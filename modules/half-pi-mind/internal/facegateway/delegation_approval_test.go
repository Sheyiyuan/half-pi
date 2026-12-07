package facegateway

import (
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
)

// projectionApprovalAuditor isolates the Face projection from delegation storage transitions.
type projectionApprovalAuditor struct{}

func (projectionApprovalAuditor) CreateApproval(approval.AuditRecord) error { return nil }
func (projectionApprovalAuditor) FinishApproval(string, approval.Status, approval.Resolution) error {
	return nil
}
func (projectionApprovalAuditor) LookupApproval(string) (approval.AuditRecord, bool, error) {
	return approval.AuditRecord{}, false, nil
}

func TestDelegationApprovalNegotiationAndProjection(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	const conversationID = "delegation-approval-conversation"
	createConversation(t, fixture, conversationID)
	broker, err := approval.New(approval.Config{Auditor: projectionApprovalAuditor{}})
	if err != nil {
		t.Fatal(err)
	}
	fixture.gateway.approvals = broker
	t.Cleanup(func() { _ = broker.Close() })
	unsubscribe := broker.Subscribe(fixture.gateway.PublishApprovalRequested, fixture.gateway.PublishApprovalFinished)
	t.Cleanup(unsubscribe)
	negotiate := func(state *connection, features ...string) protocol.FaceCapabilitiesResult {
		t.Helper()
		fixture.gateway.handleCapabilitiesGet(state, state.identity, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceCapabilitiesGet{RequestID: "features", AcceptFeatures: features}))
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
		caps, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
		if err != nil {
			t.Fatal(err)
		}
		return caps
	}
	connect := func(label string) *connection {
		t.Helper()
		if _, err := fixture.store.AddFaceToken(label, []protocol.FaceScope{
			protocol.FaceScopeApprove, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
		}); err != nil {
			t.Fatal(err)
		}
		identity, err := fixture.store.FaceIdentityByLabel(label)
		if err != nil || identity == nil {
			t.Fatalf("approver identity = %+v, %v", identity, err)
		}
		state := newGatewayTestConnection(16, *identity)
		t.Cleanup(state.cancel)
		fixture.gateway.mu.Lock()
		fixture.gateway.connections[state.peer] = state
		fixture.gateway.mu.Unlock()
		return state
	}
	old, earlierD5, modern := connect("approve-d4"), connect("approve-d5"), connect("approve-with-state")
	d4, d5 := string(protocol.FaceFeatureDelegations), string(protocol.FaceFeatureDelegationApprovals)
	approvalState := string(protocol.FaceFeatureDelegationApprovalState)
	_ = negotiate(old, d4)
	_ = negotiate(earlierD5, d5, d4)
	if caps := negotiate(modern, d5, approvalState); slices.Contains(caps.Features, protocol.FaceFeatureDelegationApprovals) ||
		slices.Contains(caps.Features, protocol.FaceFeatureDelegationApprovalState) {
		t.Fatal("accepted either delegation approval feature without the delegation feature")
	}
	if caps := negotiate(modern, d5, d4, approvalState); !slices.Contains(caps.Features, protocol.FaceFeatureDelegationApprovals) ||
		!slices.Contains(caps.Features, protocol.FaceFeatureDelegationApprovalState) {
		t.Fatal("did not accept the delegation approval features with their dependencies")
	}
	for _, state := range []*connection{old, modern} {
		fixture.gateway.handleSubscribe(state, state.identity, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
			RequestID: "subscribe", ConversationIDs: []string{conversationID},
			EventTypes: []protocol.FaceEventType{protocol.FaceEventApprovalRequested, protocol.FaceEventApprovalResolved},
		}))
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	}

	resolution := make(chan approval.Resolution, 1)
	go func() {
		resolution <- broker.Confirm(t.Context(), approval.Request{
			Meta:           lifecycle.NewMeta(lifecycle.SourceMind).WithPrincipal("initiator").WithGroup(fixture.conversations.GroupID()),
			ConversationID: conversationID, RequestID: "parent-chat", Tool: "read_task_log", Reason: "read build diagnostics",
			ArgsDigest: lifecycle.HashString("frozen arguments"), Delegation: approval.DelegationBinding{
				ID: "delegation", HandID: "hand", Step: 1, PolicyVersion: "worker-v1",
			},
		})
	}()
	event := nextPayload[protocol.FaceEvent](t, modern, protocol.TypeFaceEvent)
	requested, err := protocol.StrictDecode[protocol.ApprovalRequestedEventData](event.Data)
	if err != nil || requested.Delegation == nil || requested.Delegation.HandID != "hand" || event.Type != protocol.FaceEventApprovalRequested {
		t.Fatalf("D5 approval event = %+v, %v", requested, err)
	}
	for _, state := range []*connection{old, modern} {
		fixture.gateway.handleConversationSnapshot(state, state.identity, commandEnvelope(t, protocol.TypeFaceConversationSnapshot,
			protocol.FaceConversationSnapshot{RequestID: "snapshot", ConversationID: conversationID}))
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		snapshot := nextPayload[protocol.FaceSnapshot](t, state, protocol.TypeFaceSnapshot)
		want := 0
		if state == modern {
			want = 1
		}
		if got := len(snapshot.Snapshot.PendingApprovals); got != want {
			t.Fatalf("snapshot pending approvals for %s = %d, want %d", state.identity.Label, got, want)
		}
	}
	record := delegation.Record{Status: delegation.StatusAwaitingApproval, ApprovalID: requested.ApprovalID,
		ApprovalExpiresAt: requested.ExpiresAt, ApprovalState: delegation.ApprovalPending}
	if result := fixture.gateway.projectDelegationApproval(old, old.identity, record, projectDelegation(record)); result.Status != protocol.FaceDelegationRunning || result.ApprovalID != "" {
		t.Fatalf("D4 status leaked D5 approval metadata: %+v", result)
	}
	if result := fixture.gateway.projectDelegationApproval(modern, modern.identity, record, projectDelegation(record)); result.Status != protocol.FaceDelegationAwaitingApproval || result.ApprovalID != requested.ApprovalID {
		t.Fatalf("D5 status lost approval metadata: %+v", result)
	}
	resolve := func(state *connection, decision protocol.FaceApprovalDecision) {
		t.Helper()
		fixture.gateway.handleApprovalResolve(state, state.identity, commandEnvelope(t, protocol.TypeFaceApprovalResolve,
			protocol.FaceApprovalResolve{RequestID: "resolve", ApprovalID: requested.ApprovalID, Decision: decision}))
	}
	resolve(old, protocol.FaceApprovalAllowOnce)
	if failure := nextPayload[protocol.FaceError](t, old, protocol.TypeFaceError); failure.Code != protocol.FaceErrorApprovalNotFound {
		t.Fatalf("D4 peer could discover or resolve a D5 approval: %+v", failure)
	}
	resolve(modern, protocol.FaceApprovalAllowSession)
	if failure := nextPayload[protocol.FaceError](t, modern, protocol.TypeFaceError); failure.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("D5 peer could give session-wide approval: %+v", failure)
	}
	resolve(modern, protocol.FaceApprovalAllowOnce)
	_ = nextPayload[protocol.FaceAccepted](t, modern, protocol.TypeFaceAccepted)
	event = nextPayload[protocol.FaceEvent](t, modern, protocol.TypeFaceEvent)
	resolved, err := protocol.StrictDecode[protocol.ApprovalResolvedEventData](event.Data)
	if err != nil || resolved.Delegation == nil || resolved.Delegation.DelegationID != "delegation" || event.Type != protocol.FaceEventApprovalResolved {
		t.Fatalf("D5 resolved event = %+v, %v", resolved, err)
	}
	_ = nextPayload[protocol.FaceResult](t, modern, protocol.TypeFaceResult)
	select {
	case got := <-resolution:
		if got.Decision != protocol.FaceApprovalAllowOnce {
			t.Fatalf("resolution = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("approval did not return to the caller")
	}
	record.ApprovalState = delegation.ApprovalGranted
	if result := fixture.gateway.projectDelegationApproval(old, old.identity, record, projectDelegation(record)); result.Status != protocol.FaceDelegationRunning || result.ApprovalID != "" || result.ApprovalGranted {
		t.Fatalf("D4 view for a grant awaiting execution = %+v", result)
	}
	if result := fixture.gateway.projectDelegationApproval(earlierD5, earlierD5.identity, record, projectDelegation(record)); result.Status != protocol.FaceDelegationAwaitingApproval || result.ApprovalID != "" || result.ApprovalGranted {
		t.Fatalf("earlier D5 view leaked unnegotiated state or an already resolved approval: %+v", result)
	}
	if result := fixture.gateway.projectDelegationApproval(modern, modern.identity, record, projectDelegation(record)); result.Status != protocol.FaceDelegationAwaitingApproval || result.ApprovalID != "" || !result.ApprovalGranted {
		t.Fatalf("D5 view did not distinguish a grant awaiting an execution slot: %+v", result)
	}
	record.CancelRequestedAt = time.Now()
	if result := fixture.gateway.projectDelegationApproval(modern, modern.identity, record, projectDelegation(record)); result.ApprovalID != "" || result.ApprovalGranted {
		t.Fatalf("cancelled approval state was still presented: %+v", result)
	}
	record.CancelRequestedAt = time.Time{}
	record.ApprovalExpiresAt = time.Now().Add(-time.Second)
	for _, status := range []delegation.ApprovalState{delegation.ApprovalPending, delegation.ApprovalGranted} {
		record.ApprovalState = status
		if result := fixture.gateway.projectDelegationApproval(modern, modern.identity, record, projectDelegation(record)); result.ApprovalID != "" || result.ApprovalGranted {
			t.Fatalf("expired approval state was still presented: %+v", result)
		}
	}
	select {
	case early := <-old.queue:
		t.Fatalf("D4 peer received an unnegotiated event: %+v", early)
	default:
	}
	ordinary := requested
	ordinary.Delegation = nil
	fixture.gateway.PublishApprovalRequested(ordinary)
	for _, state := range []*connection{old, modern} {
		event := nextPayload[protocol.FaceEvent](t, state, protocol.TypeFaceEvent)
		data, err := protocol.StrictDecode[protocol.ApprovalRequestedEventData](event.Data)
		if err != nil || event.Type != protocol.FaceEventApprovalRequested || data.Delegation != nil {
			t.Fatalf("ordinary approval was not preserved for %s: %+v, %v", state.identity.Label, data, err)
		}
	}
}
