package facegateway

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestFaceChatAttachmentsAndLocalFetch(t *testing.T) {
	const conversationID, otherConversationID = "attachments", "other"
	const input, filename, body = "Use this attachment.", `a & "b".csv`, "private file bytes\nx,y\n1,2\n"
	const destination = "attachment.csv"
	workDir := t.TempDir()
	var ref protocol.ArtifactRef
	var calls int
	provider := attachmentProvider(func(req *llm.LLMRequest) (*llm.LLMResponse, error) {
		calls++
		user := req.Messages[0].Content
		if calls <= 2 {
			for _, required := range []string{input, "<attached_artifacts>", ref.ArtifactID, "a &amp; &#34;b&#34;.csv", ref.SHA256} {
				if !strings.Contains(user, required) {
					t.Errorf("model request lacks %q: %q", required, user)
				}
			}
		} else if strings.Contains(user, ref.ArtifactID) || strings.Contains(user, "<attached_artifacts>") {
			t.Errorf("later turn received old attachment metadata: %q", user)
		}
		for _, message := range req.Messages {
			if strings.Contains(message.Content, body) {
				t.Error("attachment bytes reached a model message")
			}
		}
		if calls == 1 {
			return &llm.LLMResponse{ToolCalls: []llm.ToolCall{{ID: "fetch", Name: "fetch_artifact",
				Args: fmt.Sprintf(`{"artifact_id":%q,"path":%q,"hand_id":"local"}`, ref.ArtifactID, destination)}}}, nil
		}
		return &llm.LLMResponse{Content: "Done."}, nil
	})
	var g *Gateway
	fixture := newGatewayFixtureWithArtifacts(t, 32, provider, &artifact.Options{GCInterval: -1,
		OnReady: func(ref protocol.ArtifactRef) { g.PublishArtifactReady(ref) }})
	g = fixture.gateway
	createConversation(t, fixture, conversationID)
	createConversation(t, fixture, otherConversationID)
	actor, err := fixture.conversations.Get(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	actor.Core().SetArtifactService(g.artifacts, workDir)
	actor.Core().SetAllowLocalTools(true)
	if err := actor.Core().SetMode("yolo"); err != nil {
		t.Fatal(err)
	}
	face := func(label string) *connection {
		t.Helper()
		state := newGatewayTestConnection(32, registerTestChatIdentity(t, fixture, label))
		g.mu.Lock()
		g.connections[state.peer] = state
		g.mu.Unlock()
		t.Cleanup(state.cancel)
		g.HandleFaceMessage(state.peer, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceCapabilitiesGet{RequestID: "capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureArtifacts)}}))
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		_ = nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
		return state
	}
	owner, other := face("attachment-owner"), face("attachment-other")
	for _, state := range []*connection{owner, other} {
		g.HandleFaceMessage(state.peer, commandEnvelope(t, protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
			RequestID: "subscribe", ConversationIDs: []string{conversationID}, EventTypes: []protocol.FaceEventType{protocol.FaceEventArtifactReady},
		}))
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	}
	ref, err = g.artifacts.UploadFromFace(t.Context(), conversationID, owner.identity.ID, filename, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	ready := nextPayload[protocol.FaceEvent](t, owner, protocol.TypeFaceEvent)
	if ready.Type != protocol.FaceEventArtifactReady || !strings.Contains(string(ready.Data), ref.ArtifactID) {
		t.Fatalf("upload event = %+v", ready)
	}
	assertNoQueuedMessage(t, other)

	sendChat := func(state *connection, id, conv string, ids ...string) {
		t.Helper()
		g.HandleFaceMessage(state.peer, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
			RequestID: id, ConversationID: conv, Content: input, ArtifactIDs: ids,
		}))
	}
	for _, tc := range []struct {
		state                 *connection
		request, conversation string
	}{
		{other, "foreign-principal", conversationID},
		{owner, "foreign-conversation", otherConversationID},
	} {
		sendChat(tc.state, tc.request, tc.conversation, ref.ArtifactID)
		if failure := nextPayload[protocol.FaceError](t, tc.state, protocol.TypeFaceError); failure.Code != protocol.FaceErrorArtifactNotFound {
			t.Fatalf("%s = %+v", tc.request, failure)
		}
	}
	sendChat(owner, "fetch-attachment", conversationID, ref.ArtifactID)
	_ = nextPayload[protocol.FaceAccepted](t, owner, protocol.TypeFaceAccepted)
	if result := nextPayload[protocol.FaceResult](t, owner, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("attachment chat = %+v", result)
	}
	if got, err := os.ReadFile(filepath.Join(workDir, destination)); err != nil || string(got) != body {
		t.Fatalf("fetched attachment = %q, %v", got, err)
	}
	messages, err := fixture.store.GetMessages(conversationID)
	if err != nil || len(messages) == 0 || messages[0].Content != input || strings.Contains(messages[0].ContextBlocks, "<attached_artifacts>") {
		t.Fatalf("persisted message = %+v, %v", messages, err)
	}
	if err := g.artifacts.Delete(t.Context(), ref.ArtifactID); err != nil {
		t.Fatal(err)
	}
	sendChat(owner, "deleted-attachment", conversationID, ref.ArtifactID)
	if failure := nextPayload[protocol.FaceError](t, owner, protocol.TypeFaceError); failure.Code != protocol.FaceErrorArtifactNotFound {
		t.Fatalf("deleted attachment = %+v", failure)
	}
	sendChat(other, "next-chat", conversationID)
	_ = nextPayload[protocol.FaceAccepted](t, other, protocol.TypeFaceAccepted)
	if result := nextPayload[protocol.FaceResult](t, other, protocol.TypeFaceResult); result.Status != protocol.FaceResultSucceeded || calls != 3 {
		t.Fatalf("later chat = %+v, provider calls = %d", result, calls)
	}
}

type attachmentProvider func(*llm.LLMRequest) (*llm.LLMResponse, error)

func (p attachmentProvider) Chat(_ context.Context, request *llm.LLMRequest) (*llm.LLMResponse, error) {
	return p(request)
}
