package facegateway

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func TestCompletionCommandsGateFeaturesScopesAndOfflineHands(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	conversationID := "conversation-v4"
	if err := fixture.store.CreateSessionNamed(fixture.conversations.GroupID(), conversationID, "V4"); err != nil {
		t.Fatal(err)
	}
	identity := protocol.FaceIdentity{
		ID: "1", Label: "operator", Profile: protocol.FaceProfileOperator,
		Scopes: []protocol.FaceScope{
			protocol.FaceScopeSessionsRead, protocol.FaceScopeSessionsWrite, protocol.FaceScopeHandsRead,
			protocol.FaceScopePathsComplete, protocol.FaceScopeSkillsUse, protocol.FaceScopeTasksRead,
		},
	}
	state := newGatewayTestConnection(16, identity)
	state.features = map[protocol.FaceFeature]struct{}{
		protocol.FaceFeatureHandSelection: {}, protocol.FaceFeaturePathCompletion: {},
		protocol.FaceFeatureSkillReferences: {}, protocol.FaceFeatureTaskResults: {},
	}

	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceHandSelect, protocol.FaceHandSelect{
		RequestID: "hand", ConversationID: conversationID, HandID: "offline",
	}))
	if faceErr := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); faceErr.Code != protocol.FaceErrorHandOffline {
		t.Fatalf("Hand select error = %+v", faceErr)
	}

	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFacePathComplete, protocol.FacePathComplete{
		RequestID: "path", ConversationID: conversationID, HandID: "offline",
	}))
	if faceErr := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); faceErr.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("path completion active-Hand error = %+v", faceErr)
	}

	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceSkillList, protocol.FaceSkillList{
		RequestID: "skills", ConversationID: conversationID,
	}))
	accepted := nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	if accepted.Operation != protocol.FaceOperationSkillList {
		t.Fatalf("Skill list accepted = %+v", accepted)
	}
	result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	listed, err := protocol.StrictDecode[protocol.SkillListResult](result.Data)
	if err != nil || listed.Skills == nil {
		t.Fatalf("Skill list = %+v, %v", listed, err)
	}
}

func TestTaskResultHonorsConnectionAndAdmissionDetailModes(t *testing.T) {
	fixture := newGatewayFixture(t, 16)
	conversationID := "conversation-task-result"
	if err := fixture.store.CreateSessionNamed(fixture.conversations.GroupID(), conversationID, "Task result"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := fixture.store.CreateRemoteTask(remoteexec.Task{
		TaskID: "task-summary", SessionID: conversationID, HandID: "hand", Tool: "exec_command",
		ArgsDigest: "sha256:args", DetailMode: protocol.FaceDetailModeSummary,
		Status: protocol.TaskSucceeded, CreatedAt: now, StartedAt: now, FinishedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	identity := protocol.FaceIdentity{
		ID: "1", Label: "operator", Profile: protocol.FaceProfileOperator,
		Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead},
	}
	state := newGatewayTestConnection(16, identity)
	state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureTaskResults: {}}
	state.filter.detailMode = protocol.FaceDetailModeSummary
	request := protocol.FaceTaskResult{RequestID: "summary-connection", ConversationID: conversationID, TaskID: "task-summary"}
	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceTaskResult, request))
	if faceErr := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); faceErr.Code != protocol.FaceErrorForbidden {
		t.Fatalf("summary connection error = %+v", faceErr)
	}

	state.filter.detailMode = protocol.FaceDetailModeTransparent
	request.RequestID = "summary-admission"
	fixture.gateway.handleCommand(state, identity, commandEnvelope(t, protocol.TypeFaceTaskResult, request))
	accepted := nextPayload[protocol.FaceAccepted](t, state, protocol.TypeFaceAccepted)
	if accepted.Operation != protocol.FaceOperationTaskResult {
		t.Fatalf("task result accepted = %+v", accepted)
	}
	result := nextPayload[protocol.FaceResult](t, state, protocol.TypeFaceResult)
	if result.Status != protocol.FaceResultFailed || result.ErrorCode != protocol.FaceErrorForbidden {
		t.Fatalf("summary admission result = %+v", result)
	}
}

func TestCompletionCandidatesRequireTypedFileListBlock(t *testing.T) {
	content, err := json.Marshal([]protocol.PathCandidate{{Path: "src", Name: "src", IsDir: true}})
	if err != nil {
		t.Fatal(err)
	}
	blocks := []executor.ResultBlock{{
		Kind: executor.ResultBlockFileList, Content: string(content), Warnings: []string{"file_list_truncated"},
	}}
	candidates, ok := completionCandidates(blocks)
	if !ok || len(candidates) != 1 || !candidates[0].IsDir || !resultBlockWarning(blocks, "file_list_truncated") {
		t.Fatalf("candidates = %+v, ok=%t", candidates, ok)
	}
	if _, ok := completionCandidates([]executor.ResultBlock{{Kind: executor.ResultBlockDiff, Content: "{}"}}); ok {
		t.Fatal("non-file-list block was accepted")
	}
}
