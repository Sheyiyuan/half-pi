package facegateway

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/dispatcher"
)

func TestProjectStaticHandPropagatesSandboxInfo(t *testing.T) {
	peer := &hub.Peer{
		ID:   "hand-sb",
		Type: hub.PeerHand,
		Info: &protocol.HandInfo{
			OS:       "linux",
			Arch:     "amd64",
			Hostname: "devbox",
			Sandbox: &protocol.SandboxInfo{
				Mode:         "workspace-write",
				Backend:      "bwrap",
				AllowNetwork: true,
				Available:    true,
			},
		},
	}
	if summary := projectStaticHand(peer, false); summary.Sandbox != nil {
		t.Fatalf("unnegotiated sandbox leaked: %+v", summary)
	}
	summary := projectStaticHand(peer, true)
	if summary.Sandbox == nil {
		t.Fatal("expected HandSummary.Sandbox to be propagated")
	}
	if summary.Sandbox.Mode != "workspace-write" || summary.Sandbox.Backend != "bwrap" || !summary.Sandbox.AllowNetwork || !summary.Sandbox.Available {
		t.Fatalf("unexpected HandSummary.Sandbox: %+v", summary.Sandbox)
	}
	// Verify defensive value copy so mutating summary doesn't mutate peer.Info.
	summary.Sandbox.Mode = "read-only"
	if peer.Info.Sandbox.Mode != "workspace-write" {
		t.Fatal("mutating HandSummary.Sandbox should not mutate peer.Info.Sandbox")
	}
}

func TestHandSandboxMetadataAndBoundConversationNegotiation(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	identity := registerTestChatIdentity(t, fixture, "operator",
		protocol.FaceScopeSessionsRead, protocol.FaceScopeSessionsWrite, protocol.FaceScopeHandsRead)
	face := newGatewayTestConnection(32, identity)
	dispatch := func(kind string, payload any) {
		t.Helper()
		env := commandEnvelope(t, kind, payload)
		if err := protocol.ValidateFacePayload(kind, env.Payload); err != nil {
			t.Fatal(err)
		}
		fixture.gateway.handleCommand(face, identity, env)
	}

	credential, err := fixture.store.AddHandCredential("hand-sandbox")
	if err != nil {
		t.Fatal(err)
	}
	dispatcher.Install(fixture.hub, fixture.store, fixture.authority, fixture.gateway)
	connected := make(chan struct{})
	fixture.hub.OnConnect(func(*hub.Peer) { close(connected) })
	transport := &handQueryTransport{mockHandTransport: newMockHandTransport(), replies: make(chan protocol.Envelope, 1)}
	sandbox := protocol.SandboxInfo{Mode: "workspace-write", Backend: "bwrap", AllowNetwork: true, Available: true}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- fixture.hub.ServeTransport(t.Context(), hub.PeerKey{Type: hub.PeerHand, Label: credential.Label},
			credential.Token, credential.ApplicationKey,
			&protocol.HandInfo{Hostname: "dev", OS: "linux", Arch: "amd64", Sandbox: &sandbox}, transport)
	}()
	t.Cleanup(func() {
		_ = transport.Close()
		<-serveDone
	})
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("mock Hand did not connect")
	}

	checkHandQueries := func(suffix string, negotiated bool) {
		t.Helper()
		check := func(op protocol.FaceOperation) []byte {
			t.Helper()
			if accepted := nextPayload[protocol.FaceAccepted](t, face, protocol.TypeFaceAccepted); accepted.Operation != op {
				t.Fatalf("unexpected acceptance: %+v", accepted)
			}
			result := nextPayload[protocol.FaceResult](t, face, protocol.TypeFaceResult)
			if result.Status != protocol.FaceResultSucceeded {
				t.Fatalf("%s failed: %+v", op, result)
			}
			if err := protocol.ValidateFaceResultData(op, result.Data); err != nil {
				t.Fatal(err)
			}
			if hasSandbox := strings.Contains(string(result.Data), `"sandbox"`); hasSandbox != negotiated {
				t.Fatalf("%s sandbox metadata (negotiated=%t): %s", op, negotiated, result.Data)
			}
			return result.Data
		}

		dispatch(protocol.TypeFaceHandList, protocol.FaceHandList{RequestID: "list-" + suffix})
		list, err := protocol.StrictDecode[protocol.HandListResult](check(protocol.FaceOperationHandList))
		if err != nil || len(list.Hands) != 1 || list.Hands[0].HandID != credential.Label {
			t.Fatalf("Hand list = %+v, %v", list, err)
		}
		dispatch(protocol.TypeFaceHandGet, protocol.FaceHandGet{RequestID: "get-" + suffix, HandID: credential.Label})
		detail, err := protocol.StrictDecode[protocol.HandGetResult](check(protocol.FaceOperationHandGet))
		if err != nil || detail.Hand.HandID != credential.Label || detail.Hand.Hostname != "queried-host" {
			t.Fatalf("Hand detail = %+v, %v", detail, err)
		}
	}
	checkHandQueries("legacy", false)
	dispatch(protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID: "cap", AcceptFeatures: []string{string(protocol.FaceFeatureHandSandbox), string(protocol.FaceFeatureHandSelection)},
	})
	caps := modelCommandResult[protocol.FaceCapabilitiesResult](t, face, protocol.FaceOperationCapabilitiesGet, "")
	if !slices.Contains(caps.Features, protocol.FaceFeatureHandSandbox) {
		t.Fatalf("sandbox feature missing from negotiated capabilities: %v", caps.Features)
	}
	checkHandQueries("negotiated", true)

	dispatch(protocol.TypeFaceConversationCreate, protocol.FaceConversationCreate{RequestID: "bound", ActiveHandID: credential.Label})
	created := modelCommandResult[protocol.ConversationCreateResult](t, face, protocol.FaceOperationConversationCreate, "")
	session, err := fixture.store.GetSession(created.Conversation.ConversationID)
	if err != nil || session == nil || session.ActiveHand != credential.Label || created.Conversation.ActiveHand != credential.Label {
		t.Fatalf("bound conversation = %+v, session = %+v, %v", created, session, err)
	}
	dispatch(protocol.TypeFaceConversationCreate, protocol.FaceConversationCreate{RequestID: "offline", ActiveHandID: "offline-hand"})
	if offline := nextPayload[protocol.FaceError](t, face, protocol.TypeFaceError); offline.Code != protocol.FaceErrorHandOffline {
		t.Fatalf("offline Hand binding = %+v", offline)
	}
	dispatch(protocol.TypeFaceConversationList, protocol.FaceConversationList{RequestID: "after-offline"})
	if list := modelCommandResult[protocol.ConversationListResult](t, face, protocol.FaceOperationConversationList, ""); len(list.Conversations) != 1 {
		t.Fatalf("offline Hand binding created a conversation: %+v", list)
	}
}

type handQueryTransport struct {
	*mockHandTransport
	replies chan protocol.Envelope
}

func (m *handQueryTransport) Read() (protocol.Envelope, error) {
	select {
	case reply := <-m.replies:
		return reply, nil
	case <-m.closed:
		return protocol.Envelope{}, io.EOF
	}
}

func (m *handQueryTransport) SendContext(ctx context.Context, env protocol.Envelope) error {
	request, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
	if err != nil {
		return err
	}
	reply, err := protocol.NewEnvelope("", protocol.TypeHandInfoResp, protocol.HandInfoResp{
		ID: request.ID, Host: "queried-host", OS: "linux", Tools: []protocol.ToolInfo{},
	})
	if err != nil {
		return err
	}
	select {
	case m.replies <- *reply:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
