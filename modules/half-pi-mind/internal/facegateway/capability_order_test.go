package facegateway

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

func TestDelegationApprovalCapabilityResultPrecedesEvents(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	const conversation = "capability-order-conversation"
	createConversation(t, fixture, conversation)
	credential, err := fixture.store.AddFaceToken("capability-order-face", []protocol.FaceScope{
		protocol.FaceScopeApprove, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := fixture.store.FaceIdentityByLabel(credential.Label)
	if err != nil || identity == nil {
		t.Fatalf("approver identity = %+v, %v", identity, err)
	}
	state := newGatewayTestConnection(16, *identity)
	state.outbound = newOutboundScheduler(16)
	t.Cleanup(state.cancel)
	fixture.gateway.connections[state.peer] = state
	fixture.gateway.handleCapabilitiesGet(state, *identity, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet,
		protocol.FaceCapabilitiesGet{RequestID: "initial", AcceptFeatures: []string{
			string(protocol.FaceFeatureDelegations), string(protocol.FaceFeatureDelegationApprovalState),
		}}))
	_ = nextCapabilityEnvelope(t, state, protocol.TypeFaceAccepted)
	initial := decodeCapabilitiesEnvelope(t, nextCapabilityEnvelope(t, state, protocol.TypeFaceResult))
	if !slices.Contains(initial.Features, protocol.FaceFeatureDelegations) || slices.Contains(initial.Features, protocol.FaceFeatureDelegationApprovalState) {
		t.Fatalf("unexpected negotiation of delegation features: %v", initial.Features)
	}
	fixture.gateway.handleSubscribe(state, *identity, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
		RequestID: "subscribe", ConversationIDs: []string{conversation}, EventTypes: []protocol.FaceEventType{protocol.FaceEventApprovalRequested},
	}))
	_ = nextCapabilityEnvelope(t, state, protocol.TypeFaceAccepted)

	request := commandEnvelope(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: "upgrade", AcceptFeatures: []string{
		string(protocol.FaceFeatureDelegationApprovals), string(protocol.FaceFeatureDelegationApprovalState),
	}})
	publishApproval := func(id string) {
		fixture.gateway.PublishApprovalRequested(protocol.ApprovalRequest{
			ApprovalID: id, ConversationID: conversation, RequestID: "parent-chat", Tool: "read_task_log",
			Reason: "read build report", ArgsDigest: lifecycle.HashString("read build report"), ExpiresAt: time.Now().Add(time.Minute),
			Delegation: &protocol.DelegationApprovalBinding{DelegationID: "delegation", HandID: "hand", Step: 1, PolicyVersion: "worker-v1"},
		})
	}
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Go(func() {
		<-start
		fixture.gateway.handleCapabilitiesGet(state, *identity, request)
	})
	workers.Go(func() {
		<-start
		publishApproval("concurrent-approval")
	})
	close(start)
	workers.Wait()
	publishApproval("post-upgrade-approval")

	_ = nextCapabilityEnvelope(t, state, protocol.TypeFaceAccepted)
	upgraded := decodeCapabilitiesEnvelope(t, nextCapabilityEnvelope(t, state, protocol.TypeFaceResult))
	for _, feature := range []protocol.FaceFeature{
		protocol.FaceFeatureDelegations, protocol.FaceFeatureDelegationApprovals, protocol.FaceFeatureDelegationApprovalState,
	} {
		if !slices.Contains(upgraded.Features, feature) {
			t.Fatalf("negotiated features %v do not include %s", upgraded.Features, feature)
		}
	}
	for sequence := int64(1); sequence <= 2; sequence++ {
		env := nextCapabilityEnvelope(t, state, protocol.TypeFaceEvent)
		event, err := protocol.DecodePayload[protocol.FaceEvent](&env)
		if err != nil || event.Type != protocol.FaceEventApprovalRequested || event.EventSeq != sequence {
			t.Fatalf("unexpected approval event %+v, %v", event, err)
		}
		data, err := protocol.StrictDecode[protocol.ApprovalRequestedEventData](event.Data)
		if err != nil || data.Delegation == nil {
			t.Fatalf("unexpected approval event data %+v, %v", data, err)
		}
		if data.ApprovalID == "post-upgrade-approval" {
			return
		}
		if data.ApprovalID != "concurrent-approval" {
			t.Fatalf("unexpected approval ID %s", data.ApprovalID)
		}
	}
	t.Fatal("approval published after upgrading was not received")
}

func TestCapabilityResultBackpressurePreservesExistingFeatures(t *testing.T) {
	fixture := newGatewayFixture(t, 1)
	identity := protocol.FaceIdentity{ID: "1", Label: "capability-backpressure", Profile: protocol.FaceProfileOperator,
		Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead}}
	state := newGatewayTestConnection(1, identity)
	state.outbound = newOutboundScheduler(1)
	t.Cleanup(state.cancel)
	state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureDelegations: {}}
	fixture.gateway.handleCapabilitiesGet(state, identity, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet,
		protocol.FaceCapabilitiesGet{RequestID: "upgrade", AcceptFeatures: []string{
			string(protocol.FaceFeatureDelegationApprovals), string(protocol.FaceFeatureDelegationApprovalState),
		}}))

	_ = nextCapabilityEnvelope(t, state, protocol.TypeFaceAccepted)
	if !state.slow {
		t.Fatal("reliable capability result did not hit backpressure after accepted filled the queue")
	}
	if !fixture.gateway.connectionHasFeature(state, protocol.FaceFeatureDelegations) ||
		fixture.gateway.connectionHasFeature(state, protocol.FaceFeatureDelegationApprovals) ||
		fixture.gateway.connectionHasFeature(state, protocol.FaceFeatureDelegationApprovalState) {
		t.Fatalf("features changed even though negotiation result was not queued: %+v", state.features)
	}
}

func nextCapabilityEnvelope(t *testing.T, state *connection, want string) protocol.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	env, ok := state.outbound.pop(ctx)
	if !ok || env.Type != want {
		t.Fatalf("next message type = %q, want %q (present: %t)", env.Type, want, ok)
	}
	return env
}

func decodeCapabilitiesEnvelope(t *testing.T, env protocol.Envelope) protocol.FaceCapabilitiesResult {
	t.Helper()
	result, err := protocol.DecodePayload[protocol.FaceResult](&env)
	if err != nil || result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("invalid capabilities result %+v, %v", result, err)
	}
	caps, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return caps
}
