package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFaceChatArtifactIDs(t *testing.T) {
	chat := FaceChat{RequestID: "request", ConversationID: "conversation", Content: "Use the attachment"}
	assertFacePayloadValidity(t, TypeFaceChat, chat, true)
	for index := range MaxFaceChatArtifactIDs {
		chat.ArtifactIDs = append(chat.ArtifactIDs, fmt.Sprintf("art_%d", index))
	}
	assertFacePayloadValidity(t, TypeFaceChat, chat, true)
	chat.ArtifactIDs = append(chat.ArtifactIDs, "art_extra")
	assertFacePayloadValidity(t, TypeFaceChat, chat, false)
	for _, ids := range [][]string{
		{"art_1", "art_1"}, {"art_"}, {"art_../unsafe"}, {"art_" + strings.Repeat("x", MaxArtifactIDBytes)},
	} {
		chat.ArtifactIDs = ids
		assertFacePayloadValidity(t, TypeFaceChat, chat, false)
	}
	if err := ValidateFacePayload(TypeFaceChat, json.RawMessage(`{"request_id":"r","conversation_id":"c","content":"x","artifact_ids":[42]}`)); err == nil {
		t.Fatal("non-string attachment ID accepted")
	}
}

func TestFaceArtifactCommands(t *testing.T) {
	ref := testArtifactRef()
	query := FaceArtifactGet{RequestID: "request", ConversationID: ref.ConversationID, ArtifactID: ref.ArtifactID}
	list := FaceArtifactList{RequestID: query.RequestID, ConversationID: query.ConversationID, Cursor: "opaque", Limit: 10}
	for _, test := range []struct {
		typ       string
		command   any
		operation FaceOperation
		result    any
	}{
		{TypeFaceArtifactList, list, FaceOperationArtifactList, FaceArtifactListResult{Artifacts: []ArtifactRef{ref}, NextCursor: "next"}},
		{TypeFaceArtifactGet, query, FaceOperationArtifactGet, FaceArtifactGetResult{Artifact: ref, Status: ArtifactExpired}},
		{TypeFaceArtifactDelete, FaceArtifactDelete(query), FaceOperationArtifactDelete, FaceArtifactDeleteResult{ArtifactID: ref.ArtifactID, Status: ArtifactDeleted}},
	} {
		t.Run(test.typ, func(t *testing.T) {
			assertFacePayloadValidity(t, test.typ, test.command, true)
			assertFacePayloadValidity(t, TypeFaceAccepted, FaceAccepted{RequestID: query.RequestID, ConversationID: query.ConversationID, Operation: test.operation}, true)
			payload := marshalArtifactTestJSON(t, test.result)
			if err := ValidateFaceResultData(test.operation, payload); err != nil {
				t.Fatal(err)
			}
		})
	}
	assertFacePayloadValidity(t, TypeFaceError, FaceError{Code: FaceErrorArtifactNotFound, Message: "artifact unavailable"}, true)

	list.Limit = MaxFaceArtifactListLimit + 1
	assertFacePayloadValidity(t, TypeFaceArtifactList, list, false)
	query.ConversationID = ""
	assertFacePayloadValidity(t, TypeFaceArtifactDelete, FaceArtifactDelete(query), false)
	query.ConversationID = ref.ConversationID
	query.ArtifactID = "art_../../other"
	assertFacePayloadValidity(t, TypeFaceArtifactGet, query, false)
}

func TestFaceArtifactResultsRejectInvalidMetadata(t *testing.T) {
	ref := testArtifactRef()
	other := ref
	other.ArtifactID = "art_other"
	other.ConversationID = "different"
	invalidFilename := ref
	invalidFilename.Filename = `private\report.png`
	invalidPreview := ref
	invalidPreview.MediaType = "image/svg+xml"
	for _, test := range []struct {
		name      string
		operation FaceOperation
		result    any
	}{
		{"null list", FaceOperationArtifactList, FaceArtifactListResult{}},
		{"mixed conversations", FaceOperationArtifactList, FaceArtifactListResult{Artifacts: []ArtifactRef{ref, other}}},
		{"duplicate ID", FaceOperationArtifactList, FaceArtifactListResult{Artifacts: []ArtifactRef{ref, ref}}},
		{"path in filename", FaceOperationArtifactGet, FaceArtifactGetResult{Artifact: invalidFilename, Status: ArtifactReady}},
		{"unsafe preview", FaceOperationArtifactGet, FaceArtifactGetResult{Artifact: invalidPreview, Status: ArtifactReady}},
		{"uncommitted status", FaceOperationArtifactGet, FaceArtifactGetResult{Artifact: ref, Status: "uploading"}},
		{"delete still ready", FaceOperationArtifactDelete, FaceArtifactDeleteResult{ArtifactID: ref.ArtifactID, Status: ArtifactReady}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateFaceResultData(test.operation, marshalArtifactTestJSON(t, test.result)); err == nil {
				t.Fatal("invalid artifact result accepted")
			}
		})
	}
}

func TestFaceArtifactCapabilityNegotiation(t *testing.T) {
	assertFacePayloadValidity(t, TypeFaceCapabilitiesGet, FaceCapabilitiesGet{
		RequestID: "request", AcceptFeatures: []string{string(FaceFeatureArtifacts)},
	}, true)
	caps := FaceCapabilitiesResult{
		Revision: FaceProtocolRevision,
		Identity: FaceIdentity{ID: "face", Label: "reader", Scopes: []FaceScope{FaceScopeSessionsRead}, Profile: FaceProfileObserver},
		Features: []FaceFeature{FaceFeatureArtifacts},
		Limits: FaceProtocolLimits{
			MaxChatContentBytes: MaxFaceChatContentBytes, MaxChatDeltaBytes: MaxFaceChatDeltaBytes,
			MaxChatStreamBytes: MaxFaceChatStreamBytes, MaxChatStreamChunks: MaxFaceChatStreamChunks,
			MaxMessageListLimit: MaxFaceMessageListLimit, MaxToolArgsBytes: MaxFaceToolArgsBytes,
			MaxToolOutputBytes: MaxFaceToolOutputBytes, MaxArtifactBytes: 50 << 20,
		},
	}
	if err := ValidateFaceResultData(FaceOperationCapabilitiesGet, marshalArtifactTestJSON(t, caps)); err != nil {
		t.Fatal(err)
	}
	caps.Limits.MaxArtifactBytes = 0
	if err := ValidateFaceResultData(FaceOperationCapabilitiesGet, marshalArtifactTestJSON(t, caps)); err == nil {
		t.Fatal("artifact feature without negotiated limit accepted")
	}
	caps.Features = []FaceFeature{}
	payload := marshalArtifactTestJSON(t, caps)
	if strings.Contains(string(payload), "max_artifact_bytes") {
		t.Fatalf("unnegotiated capabilities include an artifact limit: %s", payload)
	}
	if err := ValidateFaceResultData(FaceOperationCapabilitiesGet, payload); err != nil {
		t.Fatal(err)
	}
}

func TestFaceArtifactReadyAndBlocks(t *testing.T) {
	ref := testArtifactRef()
	payload := marshalArtifactTestJSON(t, ref)
	event := FaceEvent{
		EventSeq: 1, ConversationID: ref.ConversationID, Type: FaceEventArtifactReady, Source: "artifact",
		Level: FaceEventLevelInfo, Message: "Artifact ready", Timestamp: time.Now(), Data: payload,
	}
	assertFacePayloadValidity(t, TypeFaceEvent, event, true)
	eventDataMissingSize := strings.Replace(string(payload), `"size_bytes":123,`, "", 1)
	event.Data = json.RawMessage(eventDataMissingSize)
	assertFacePayloadValidity(t, TypeFaceEvent, event, false)
	event.Data = payload
	event.ConversationID = "other"
	assertFacePayloadValidity(t, TypeFaceEvent, event, false)
	assertFacePayloadValidity(t, TypeFaceSubscribe, FaceSubscribe{RequestID: "request", EventTypes: []FaceEventType{FaceEventArtifactReady}}, true)

	faceBlock := ToolResultBlock{Kind: ToolResultBlockArtifact, Content: string(payload), Bytes: len(payload)}
	if err := validateToolResultBlocks([]ToolResultBlock{faceBlock}); err != nil {
		t.Fatalf("Face artifact block: %v", err)
	}
	receipt := ArtifactPublication{ArtifactID: ref.ArtifactID, Filename: ref.Filename, MediaType: ref.MediaType, SizeBytes: ref.SizeBytes, SHA256: ref.SHA256}
	payload = marshalArtifactTestJSON(t, receipt)
	handBlock := ToolResultBlock{Kind: ToolResultBlockArtifact, Content: string(payload), Bytes: len(payload)}
	if err := validateToolResultBlocks([]ToolResultBlock{handBlock}); err == nil {
		t.Fatal("Hand receipt accepted as a Face artifact reference")
	}
	rpcResult := RPCResult{RunID: ref.RunID, Success: true, Blocks: []ToolResultBlock{handBlock}}
	if err := ValidateRPCResult(rpcResult); err != nil {
		t.Fatalf("Hand artifact receipt: %v", err)
	}
	missingSize := handBlock
	missingSize.Content = strings.Replace(missingSize.Content, `"size_bytes":123,`, "", 1)
	missingSize.Bytes = len(missingSize.Content)
	rpcResult.Blocks = []ToolResultBlock{missingSize}
	if err := ValidateRPCResult(rpcResult); err == nil {
		t.Fatal("Hand artifact receipt without a size accepted")
	}
	rpcResult.Blocks = []ToolResultBlock{faceBlock}
	if err := ValidateRPCResult(rpcResult); err == nil {
		t.Fatal("Hand could assert authoritative artifact metadata")
	}
	handBlock.Truncated = true
	rpcResult.Blocks = []ToolResultBlock{handBlock}
	if err := ValidateRPCResult(rpcResult); err == nil {
		t.Fatal("truncated artifact receipt accepted")
	}
}

func testArtifactRef() ArtifactRef {
	return ArtifactRef{
		ArtifactID: "art_0123456789abcdef0123456789abcdef", ConversationID: "conv-1", Direction: ArtifactHandToFace,
		Filename: "图表.png", Title: "Chart", MediaType: "image/png", SizeBytes: 123, SHA256: strings.Repeat("a", 64),
		HandID: "hand-1", RunID: "run-1", Previewable: true, CreatedAt: "2026-12-01T00:00:00Z", ExpiresAt: "2026-12-08T00:00:00Z",
	}
}

func marshalArtifactTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
