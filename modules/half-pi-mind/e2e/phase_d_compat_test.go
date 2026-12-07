//go:build !windows

package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestDelegationProtocolWithLegacyPeers(t *testing.T) {
	legacy := os.Getenv("HALF_PI_E2E_LEGACY_DIR")
	if legacy == "" {
		t.Skip("旧版 Mind 和 Face 由兼容性验收环境提供")
	}
	current := buildTestBinaries(t, filepath.Join(t.TempDir(), "bin"))
	for _, scenario := range []struct {
		name string
		mind string
		face string
		ask  []string
	}{
		{name: "legacy-face", mind: current.mind, face: filepath.Join(legacy, "face")},
		{name: "legacy-mind", mind: filepath.Join(legacy, "mind"), face: current.face,
			ask: []string{string(protocol.FaceFeatureDelegations), string(protocol.FaceFeatureReports)}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := prepareProcessFixture(t, t.TempDir())
			mind, _ := startReportMind(t, testBinaries{mind: scenario.mind}, fixture)
			face := startHeadlessFace(t, scenario.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], scenario.name)
			face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: "legacy-capabilities", AcceptFeatures: scenario.ask})
			awaitAccepted(t, face, "legacy-capabilities", protocol.FaceOperationCapabilitiesGet)
			capabilityResult := awaitResult(t, face, "legacy-capabilities")
			requireSuccessfulResult(t, capabilityResult, protocol.FaceOperationCapabilitiesGet)
			capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](capabilityResult.Data)
			if err != nil || containsFaceFeature(capabilities.Features, protocol.FaceFeatureDelegations) {
				t.Fatalf("unexpected delegation capability: %+v, %v", capabilities, err)
			}
			conversationID := createConversation(t, face)
			face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: "legacy-chat", ConversationID: conversationID, Content: simplePrompt})
			awaitAccepted(t, face, "legacy-chat", protocol.FaceOperationChat)
			requireChatResult(t, awaitResult(t, face, "legacy-chat"), simpleAnswer)
			face.stop(t)
			if err := mind.interruptAndWait(); err != nil {
				t.Fatalf("stop Mind: %v\n%s", err, mind.diagnostics())
			}
		})
	}
}
