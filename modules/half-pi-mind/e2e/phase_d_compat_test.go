//go:build !windows

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestDelegationHistoryAcrossGatewayMigration(t *testing.T) {
	legacyDir := os.Getenv("HALF_PI_E2E_LEGACY_DIR")
	if legacyDir == "" {
		t.Skip("旧版 Mind 和 Face 由迁移验收环境提供")
	}
	legacy := testBinaries{mind: filepath.Join(legacyDir, "mind"), face: filepath.Join(legacyDir, "face")}
	root := t.TempDir()
	current := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	config := filepath.Join(fixture.home, ".half-pi", "config.toml")
	writeFile(t, config, strings.Replace(mindConfig(), "hand_grpc_port = 0\n", "", 1), 0600)

	mind, _ := startLegacyReportMind(t, legacy, fixture)
	face := startHeadlessFace(t, legacy.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "legacy")
	conversation := createConversation(t, face)
	face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: "legacy-chat", ConversationID: conversation, Content: simplePrompt})
	awaitAccepted(t, face, "legacy-chat", protocol.FaceOperationChat)
	requireChatResult(t, awaitResult(t, face, "legacy-chat"), simpleAnswer)
	face.stop(t)
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop legacy Mind: %v\n%s", err, mind.diagnostics())
	}

	writeFile(t, config, mindConfig(), 0600)
	mind, _ = startReportMind(t, current, fixture)
	face = startReportFace(t, current, fixture, "face-a")
	snapshot := requestSnapshot(t, face, "migrated-chat-history", conversation)
	requireSnapshotContents(t, snapshot, simplePrompt, simpleAnswer)
	face.stop(t)
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop migrated Mind: %v\n%s", err, mind.diagnostics())
	}
}
