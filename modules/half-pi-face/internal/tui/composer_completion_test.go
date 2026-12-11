package tui

import (
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestReferenceTokenAtCursorSupportsWhitespaceQuotesAndEscapes(t *testing.T) {
	tests := []struct {
		value   string
		cursor  int
		trigger byte
		token   string
		ok      bool
	}{
		{value: "@src", cursor: 4, trigger: '@', token: "src", ok: true},
		{value: "a@src", cursor: 5},
		{value: "use @src now", cursor: 8, trigger: '@', token: "src", ok: true},
		{value: "use @\"path with space\" now", cursor: len("use @\"path with space\""), trigger: '@', token: "\"path with space\"", ok: true},
		{value: "line\n$review", cursor: len("line\n$review"), trigger: '$', token: "review", ok: true},
	}
	for _, test := range tests {
		trigger, _, _, token, ok := referenceTokenAt(test.value, test.cursor)
		if ok != test.ok || trigger != test.trigger || token != test.token {
			t.Errorf("referenceTokenAt(%q, %d) = %q %q %t", test.value, test.cursor, trigger, token, ok)
		}
	}
	decoded, ok := decodeReferenceToken(`"目录\\name\"quoted"`)
	if !ok || decoded != "目录\\name\"quoted" {
		t.Fatalf("decoded quoted reference = %q, %t", decoded, ok)
	}
	if _, ok := decodeReferenceToken(`"unfinished`); ok {
		t.Fatal("unfinished quoted reference was accepted as a complete token")
	}
	if decoded, ok := decodeReferencePrefix(`"path with`); !ok || decoded != "path with" {
		t.Fatalf("quoted prefix = %q, %t", decoded, ok)
	}
}

func TestDirectoryCompletionPreservesCursorAndRejectsStaleResults(t *testing.T) {
	model, _ := readyModel(t)
	model.activeID = "conversation-1"
	model.localDraft = nil
	conversation := newConversation(model.activeID)
	conversation.Summary.ActiveHand = "hand-1"
	model.conversations[model.activeID] = conversation
	model.hands["hand-1"] = protocol.HandSummary{HandID: "hand-1", Connected: true}
	model.composer.SetValue("read @sr now")
	model.completionQuery = completionQuery{Kind: completionPath, Serial: 2, HandID: "hand-1", ConversationID: model.activeID}
	candidate := protocol.PathCandidate{Path: "src", Name: "src", IsDir: true}
	model.completion = []Completion{{Kind: completionPath, TokenStart: 5, TokenEnd: 8, Path: &candidate}}
	if command := model.acceptCompletion(); command == nil {
		t.Fatal("directory acceptance did not keep completion active")
	}
	if model.composer.Value() != "read @src/ now" {
		t.Fatalf("accepted value = %q", model.composer.Value())
	}
	cursor := composerCursorByteOffset(model.composer.Value(), model.composer.Line(), model.composer.LineInfo().CharOffset)
	if cursor != len("read @src/") {
		t.Fatalf("cursor offset = %d", cursor)
	}
	if reference := conversation.PathReferences["@src/"]; reference.HandID != "hand-1" || reference.Path != "src" {
		t.Fatalf("bound path reference = %+v", reference)
	}
	model.installPathCompletions(pendingRequest{Serial: model.completionQuery.Serial - 1, ConversationID: model.activeID}, protocol.PathCompleteResult{
		HandID: "hand-1", Candidates: []protocol.PathCandidate{{Path: "stale"}},
	})
	for _, completion := range model.completion {
		if completion.Path != nil && completion.Path.Path == "stale" {
			t.Fatal("stale completion response was installed")
		}
	}
}

func TestSubmitComposerSendsStructuredPathAndSkillReferences(t *testing.T) {
	model, connection := readyModel(t)
	model.activeID = "conversation-1"
	model.localDraft = nil
	conversation := newConversation(model.activeID)
	conversation.Summary.ActiveHand = "hand-1"
	conversation.PathReferences["@src/app.go"] = protocol.FacePathReference{Token: "@src/app.go", HandID: "hand-1", Path: "src/app.go"}
	digest := "sha256:" + strings.Repeat("0", 64)
	conversation.SkillReferences["go review"] = protocol.FaceSkillReference{Name: "go review", Revision: 3, Digest: digest}
	model.conversations[model.activeID] = conversation
	model.idSource = sequenceIDSource(t, "chat-request")
	model.composer.SetValue(`check @src/app.go with $"go review"`)
	command, err := model.submitComposer()
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, command)
	if len(connection.sent) != 1 || connection.sent[0].Type != protocol.TypeFaceChat {
		t.Fatalf("sent envelopes = %#v", connection.sent)
	}
	request, err := protocol.DecodePayload[protocol.FaceChat](&connection.sent[0])
	if err != nil || len(request.PathReferences) != 1 || len(request.SkillReferences) != 1 {
		t.Fatalf("Chat references = %+v, %v", request, err)
	}
	if request.PathReferences[0].HandID != "hand-1" || request.SkillReferences[0].Digest != digest {
		t.Fatalf("Chat references = %+v %+v", request.PathReferences, request.SkillReferences)
	}
}

func TestCapabilitiesRequestAdvertisesRevisionFourOptions(t *testing.T) {
	model, connection := readyModel(t)
	model.idSource = sequenceIDSource(t, "capabilities")
	command, err := model.requestCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, command)
	request, err := protocol.DecodePayload[protocol.FaceCapabilitiesGet](&connection.sent[0])
	if err != nil {
		t.Fatal(err)
	}
	want := []protocol.FaceFeature{
		protocol.FaceFeatureChatStream, protocol.FaceFeatureChatStreamResume,
		protocol.FaceFeatureRunProgress, protocol.FaceFeatureMessagePaging,
		protocol.FaceFeatureContextCompaction, protocol.FaceFeatureToolVisibility,
		protocol.FaceFeatureHandSelection, protocol.FaceFeaturePathCompletion,
		protocol.FaceFeatureChatAbortRetention, protocol.FaceFeatureHandSandbox,
		protocol.FaceFeatureSkillReferences, protocol.FaceFeatureToolResultBlocks,
		protocol.FaceFeatureTaskResults,
	}
	for _, feature := range want {
		if !containsString(request.AcceptFeatures, string(feature)) {
			t.Errorf("capabilities request omitted %s: %#v", feature, request.AcceptFeatures)
		}
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
