package facegateway

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestFaceArtifactsCommandsAndChatProjection(t *testing.T) {
	ctx := context.Background()
	provider := llm.NewScriptedProvider(
		llm.ScriptedStep{Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{{
			ID: "publish-tool", Name: "publish_file", Args: `{"path":"results.csv","title":"Simulation","hand_id":"local"}`,
		}}}},
		llm.ScriptedStep{Response: llm.LLMResponse{Content: "Done."}, Check: func(request *llm.LLMRequest) error {
			result := request.Messages[len(request.Messages)-1]
			if result.Role != llm.RoleTool || !strings.Contains(result.Content, "artifact_id=art_") {
				t.Errorf("tool output to model = %q", result.Content)
			}
			return nil
		}},
	)
	fixture := newGatewayFixtureWithProvider(t, 32, provider)
	g := fixture.gateway
	artifacts, err := artifact.New(ctx, fixture.store, t.TempDir(), artifact.Options{
		GCInterval: -1, MaxFileBytes: 2048, OnReady: g.PublishArtifactReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(artifacts.Close)
	g.artifacts = artifacts
	const conversationID = "artifacts-conversation"
	const differentConversationID = "other-conversation"
	createConversation(t, fixture, conversationID)
	createConversation(t, fixture, differentConversationID)
	if err := fixture.store.SetSessionMode(conversationID, "yolo"); err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "results.csv"), []byte("x,y\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	actor, err := fixture.conversations.Get(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	actor.Core().SetArtifactService(artifacts, workDir)
	actor.Core().SetAllowLocalTools(true)

	newFace := func(label string, scopes ...protocol.FaceScope) *connection {
		t.Helper()
		if _, err := fixture.store.AddFaceToken(label, scopes); err != nil {
			t.Fatal(err)
		}
		identity, err := fixture.store.FaceIdentityByLabel(label)
		if err != nil || identity == nil {
			t.Fatalf("load Face %s: %+v, %v", label, identity, err)
		}
		return newGatewayTestConnection(32, *identity)
	}
	owner := newFace("artifact-owner", protocol.FaceScopeSessionsRead, protocol.FaceScopeChat)
	other := newFace("artifact-other", protocol.FaceScopeSessionsRead, protocol.FaceScopeChat)
	noScope := newFace("artifact-no-scope", protocol.FaceScopeChat)
	legacy := newGatewayTestConnection(32, owner.identity)
	otherConversation := newGatewayTestConnection(32, owner.identity)
	for _, state := range []*connection{owner, other, noScope, legacy, otherConversation} {
		g.connections[state.peer] = state
		t.Cleanup(state.cancel)
	}
	negotiate := func(state *connection, acceptsArtifacts bool) {
		t.Helper()
		features := []string{string(protocol.FaceFeatureHistoryPaging), string(protocol.FaceFeatureToolResultBlocks)}
		if acceptsArtifacts {
			features = append(features, string(protocol.FaceFeatureArtifacts))
		}
		g.HandleFaceMessage(state.peer, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceCapabilitiesGet{RequestID: "artifact-capabilities", AcceptFeatures: features}))
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
		capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
		if err != nil || slices.Contains(capabilities.Features, protocol.FaceFeatureArtifacts) != acceptsArtifacts ||
			(acceptsArtifacts && capabilities.Limits.MaxArtifactBytes != 2048) || (!acceptsArtifacts && capabilities.Limits.MaxArtifactBytes != 0) {
			t.Fatalf("artifact capabilities = %+v, %v", capabilities, err)
		}
	}
	negotiate(owner, true)
	negotiate(other, true)
	negotiate(noScope, true)
	negotiate(legacy, false)
	negotiate(otherConversation, true)
	subscribe := func(state *connection, conv string, events ...protocol.FaceEventType) {
		t.Helper()
		g.HandleFaceMessage(state.peer, commandEnvelope(t, protocol.TypeFaceSubscribe,
			protocol.FaceSubscribe{RequestID: "artifact-subscribe", ConversationIDs: []string{conv}, EventTypes: events, DetailMode: protocol.FaceDetailModeSummary}))
	}
	subscribe(noScope, conversationID, protocol.FaceEventArtifactReady)
	if failure := nextPayload[protocol.FaceError](t, noScope, protocol.TypeFaceError); failure.Code != protocol.FaceErrorForbidden {
		t.Fatalf("unscoped subscription = %+v", failure)
	}
	subscribe(legacy, conversationID, protocol.FaceEventArtifactReady)
	if failure := nextPayload[protocol.FaceError](t, legacy, protocol.TypeFaceError); failure.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("unnegotiated subscription = %+v", failure)
	}
	subscribe(legacy, conversationID, protocol.FaceEventChatToolCompleted)
	_ = nextPayload[protocol.FaceAccepted](t, legacy, protocol.TypeFaceAccepted)
	for _, state := range []*connection{owner, other, otherConversation} {
		conv := conversationID
		if state == otherConversation {
			conv = differentConversationID
		}
		subscribe(state, conv, protocol.FaceEventArtifactReady, protocol.FaceEventChatToolCompleted)
		_ = nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	}

	g.HandleFaceMessage(owner.peer, commandEnvelope(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "publish-chat", ConversationID: conversationID, Content: "Share the results.",
	}))
	_ = nextPayload[protocol.FaceAccepted](t, owner, protocol.TypeFaceAccepted)
	ready := nextPayload[protocol.FaceEvent](t, owner, protocol.TypeFaceEvent)
	ref, err := protocol.StrictDecode[protocol.ArtifactRef](ready.Data)
	if err != nil || ready.Type != protocol.FaceEventArtifactReady || ref.Filename != "results.csv" ||
		ref.ConversationID != conversationID || ref.Title != "Simulation" || ref.Previewable {
		_ = nextPayload[protocol.FaceResult](t, owner, protocol.TypeFaceResult)
		t.Fatalf("artifact.ready = %s %s, %+v, %v", ready.Type, ready.Data, ref, err)
	}
	for _, state := range []*connection{owner, other, legacy} {
		completed := nextPayload[protocol.FaceEvent](t, state, protocol.TypeFaceEvent)
		data, err := protocol.StrictDecode[protocol.ChatToolCompletedEventData](completed.Data)
		if err != nil || completed.Type != protocol.FaceEventChatToolCompleted || !data.Success {
			t.Fatalf("tool completion for %s = %+v, %+v, %v", state.identity.Label, completed, data, err)
		}
		assertArtifactToolResult(t, data.Result, state == owner, ref)
	}
	if done := nextPayload[protocol.FaceResult](t, owner, protocol.TypeFaceResult); done.Status != protocol.FaceResultSucceeded {
		t.Fatalf("chat completion = %+v", done)
	}
	assertNoQueuedMessage(t, otherConversation)
	assertNoQueuedMessage(t, noScope)

	command := func(state *connection, typ string, operation protocol.FaceOperation, payload any) protocol.FaceResult {
		t.Helper()
		g.HandleFaceMessage(state.peer, commandEnvelope(t, typ, payload))
		accepted := nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
		if accepted.Operation != operation {
			t.Fatalf("accepted = %+v, want %s", accepted, operation)
		}
		return nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	}
	for _, state := range []*connection{owner, other, legacy} {
		history := command(state, protocol.TypeFaceConversationToolHistory, protocol.FaceOperationConversationToolHistory, protocol.FaceConversationToolHistory{
			RequestID: "read-history", ConversationID: conversationID,
		})
		page, err := protocol.StrictDecode[protocol.ConversationToolHistoryResult](history.Data)
		if err != nil || len(page.ToolHistory) != 1 || page.ToolHistory[0].Args != nil {
			t.Fatalf("summary history for %s = %+v, %v", state.identity.Label, page, err)
		}
		assertArtifactToolResult(t, page.ToolHistory[0].Result, state == owner, ref)
	}

	second, err := artifacts.PublishLocal(ctx, artifact.Binding{
		ConversationID: conversationID, PrincipalID: owner.identity.ID, Path: "results.csv", DisplayName: "second.csv",
	}, workDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = nextPayload[protocol.FaceEvent](t, owner, protocol.TypeFaceEvent)
	list := func(state *connection, cursor string) protocol.FaceArtifactListResult {
		t.Helper()
		result := command(state, protocol.TypeFaceArtifactList, protocol.FaceOperationArtifactList, protocol.FaceArtifactList{
			RequestID: "list-artifacts", ConversationID: conversationID, Cursor: cursor, Limit: 1,
		})
		page, err := protocol.StrictDecode[protocol.FaceArtifactListResult](result.Data)
		if result.Status != protocol.FaceResultSucceeded || err != nil {
			t.Fatalf("artifact list = %+v, %v", result, err)
		}
		return page
	}
	page := list(owner, "")
	if len(page.Artifacts) != 1 || page.Artifacts[0].ArtifactID != second.ArtifactID || page.NextCursor == "" {
		t.Fatalf("first artifact page = %+v", page)
	}
	if next := list(owner, page.NextCursor); len(next.Artifacts) != 1 || next.Artifacts[0] != ref || next.NextCursor != "" {
		t.Fatalf("second artifact page = %+v", next)
	}
	if page := list(other, ""); len(page.Artifacts) != 0 || page.Artifacts == nil {
		t.Fatalf("other principal artifact list = %+v", page)
	}
	g.HandleFaceMessage(noScope.peer, commandEnvelope(t, protocol.TypeFaceArtifactList,
		protocol.FaceArtifactList{RequestID: "unscoped-list", ConversationID: conversationID}))
	if failure := nextPayload[protocol.FaceError](t, noScope, protocol.TypeFaceError); failure.Code != protocol.FaceErrorForbidden {
		t.Fatalf("unscoped artifact list = %+v", failure)
	}
	failed := command(other, protocol.TypeFaceArtifactList, protocol.FaceOperationArtifactList, protocol.FaceArtifactList{
		RequestID: "foreign-cursor", ConversationID: conversationID, Cursor: page.NextCursor,
	})
	if failed.ErrorCode != protocol.FaceErrorInvalidRequest {
		t.Fatalf("foreign cursor result = %+v", failed)
	}
	get := protocol.FaceArtifactGet{RequestID: "get-artifact", ConversationID: conversationID, ArtifactID: ref.ArtifactID}
	if got := command(other, protocol.TypeFaceArtifactGet, protocol.FaceOperationArtifactGet, get); got.ErrorCode != protocol.FaceErrorArtifactNotFound {
		t.Fatalf("foreign artifact result = %+v", got)
	}
	get.ConversationID = differentConversationID
	if got := command(owner, protocol.TypeFaceArtifactGet, protocol.FaceOperationArtifactGet, get); got.ErrorCode != protocol.FaceErrorArtifactNotFound {
		t.Fatalf("cross-conversation artifact result = %+v", got)
	}
	get.ConversationID = conversationID
	if got := command(other, protocol.TypeFaceArtifactDelete, protocol.FaceOperationArtifactDelete, protocol.FaceArtifactDelete(get)); got.ErrorCode != protocol.FaceErrorArtifactNotFound {
		t.Fatalf("foreign artifact delete = %+v", got)
	}
	if got := command(owner, protocol.TypeFaceArtifactDelete, protocol.FaceOperationArtifactDelete, protocol.FaceArtifactDelete(get)); got.Status != protocol.FaceResultSucceeded {
		t.Fatalf("owner artifact delete = %+v", got)
	}
	got := command(owner, protocol.TypeFaceArtifactGet, protocol.FaceOperationArtifactGet, get)
	deleted, err := protocol.StrictDecode[protocol.FaceArtifactGetResult](got.Data)
	if err != nil || deleted.Status != protocol.ArtifactDeleted || deleted.Artifact != ref {
		t.Fatalf("deleted artifact result = %+v, %v", deleted, err)
	}
	ownerID, err := strconv.ParseInt(owner.identity.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.RemoveFaceToken(ownerID); err != nil {
		t.Fatal(err)
	}
	g.PublishArtifactReady(page.Artifacts[0])
	assertNoQueuedMessage(t, owner)
}

func assertArtifactToolResult(t *testing.T, result *protocol.ToolOutputView, present bool, want protocol.ArtifactRef) {
	t.Helper()
	if !present {
		if result != nil {
			t.Fatalf("unexpected summary result = %+v", result)
		}
		return
	}
	if result == nil || result.Stdout != "" || result.Stderr != "" || len(result.Blocks) != 1 || result.Blocks[0].Kind != protocol.ToolResultBlockArtifact {
		t.Fatalf("artifact-only result = %+v", result)
	}
	ref, err := protocol.StrictDecode[protocol.ArtifactRef]([]byte(result.Blocks[0].Content))
	if err != nil || ref != want {
		t.Fatalf("tool artifact reference = %+v, want %+v, %v", ref, want, err)
	}
}
