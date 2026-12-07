//go:build !windows

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestDevicePathCompletionRealProcessWithoutModel(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	faceCredential, err := db.AddFaceToken("path-face", []protocol.FaceScope{
		protocol.FaceScopeSessionsRead, protocol.FaceScopeSessionsWrite, protocol.FaceScopeHandsRead, protocol.FaceScopePathsComplete,
	})
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("create completion credential: %v, close: %v", err, closeErr)
	}
	writeFile(t, filepath.Join(fixture.workDir, "report.md"), "report", 0600)
	mind, ready := startReportMind(t, binaries, fixture)
	writeHandConfig(t, fixture.handConfig, ready.HandURL, fixture.handCredential, fixture.workDir, filepath.Join(root, "tasks"))
	config, err := os.ReadFile(fixture.handConfig)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, fixture.handConfig, strings.Replace(string(config), `"write_file", "exec_command"`, `"list_files"`, 1), 0600)
	hand := startTestProcess(t, "path-hand", binaries.hand, fixture.workDir, fixture.home, "--config", fixture.handConfig)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	writeFaceConfig(t, fixture.faceConfig["face-a"], ready.FaceURL, faceCredential, "headless")
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "path-face")
	face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "path-capabilities",
		AcceptFeatures: []string{string(protocol.FaceFeatureHandSelection), string(protocol.FaceFeaturePathCompletion)},
	})
	awaitAccepted(t, face, "path-capabilities", protocol.FaceOperationCapabilitiesGet)
	requireSuccessfulResult(t, awaitResult(t, face, "path-capabilities"), protocol.FaceOperationCapabilitiesGet)
	conversationID := createConversation(t, face)
	face.send(t, protocol.TypeFaceHandSelect, protocol.FaceHandSelect{
		RequestID: "path-select", ConversationID: conversationID, HandID: handID,
	})
	awaitAccepted(t, face, "path-select", protocol.FaceOperationHandSelect)
	requireSuccessfulResult(t, awaitResult(t, face, "path-select"), protocol.FaceOperationHandSelect)
	face.send(t, protocol.TypeFacePathComplete, protocol.FacePathComplete{
		RequestID: "path-complete", ConversationID: conversationID, HandID: handID, Prefix: "rep",
	})
	awaitAccepted(t, face, "path-complete", protocol.FaceOperationPathComplete)
	completion := awaitResult(t, face, "path-complete")
	requireSuccessfulResult(t, completion, protocol.FaceOperationPathComplete)
	result, err := protocol.StrictDecode[protocol.PathCompleteResult](completion.Data)
	if err != nil || result.HandID != handID || len(result.Candidates) != 1 || result.Candidates[0].Path != "report.md" {
		t.Fatalf("completion = %+v, %v", result, err)
	}
	if calls := reportModelRequests(t, openReportTestDB(t, fixture.database), conversationID); calls != 0 {
		t.Fatalf("path completion ran %d model requests", calls)
	}
	face.stop(t)
	if err := hand.interruptAndWait(); err != nil {
		t.Fatal(err)
	}
	if err := mind.interruptAndWait(); err != nil {
		t.Fatal(err)
	}
}
