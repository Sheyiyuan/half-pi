package facegateway

import (
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestEncryptedFaceToolOutputListsOnlyCommittedMetadataAndReadsAuthorizedPage(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	const conversation = "tool-output-conversation"
	const other = "other-tool-output-conversation"
	createConversation(t, fixture, conversation)
	createConversation(t, fixture, other)
	output, err := store.NewToolOutput("abc汉def", protocol.FaceDetailModeTransparent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	const taskID = "tool-output-task"
	taskOutput, err := store.NewToolOutput("任务证据", protocol.FaceDetailModeTransparent, now)
	if err != nil {
		t.Fatal(err)
	}
	taskOutput.TaskID = taskID
	if err := fixture.store.CreateRemoteTask(remoteexec.Task{
		TaskID: taskID, SessionID: conversation, HandID: "hand", Tool: "exec_command",
		DetailMode: protocol.FaceDetailModeTransparent, Status: protocol.TaskSucceeded, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.AppendMessages(conversation, 0, []store.Message{
		{Role: "tool", ToolID: "call", Content: "result summary", Seq: 1, ToolOutput: output},
		{Role: "tool", ToolID: "task-call", Content: "task result summary", Seq: 2, ToolOutput: taskOutput},
	}); err != nil {
		t.Fatal(err)
	}
	url := startGatewayWireServer(t, fixture)
	scopes := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeRunsOutput}
	connect := func(label string, scopes []protocol.FaceScope) *wss.SessionConn {
		t.Helper()
		credential, err := fixture.store.AddFaceToken(label, scopes)
		if err != nil {
			t.Fatal(err)
		}
		return connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)
	}
	operator := connect("tool-output-operator", scopes)
	taskReader := connect("tool-output-task-reader", append(slices.Clone(scopes), protocol.FaceScopeTasksRead))
	summary := connect("tool-output-summary", scopes)
	readOnly := connect("tool-output-read-only", []protocol.FaceScope{protocol.FaceScopeSessionsRead})
	legacy := connect("tool-output-legacy", scopes)
	for _, face := range []*wss.SessionConn{operator, taskReader, summary, readOnly} {
		capabilities := historyCommand[protocol.FaceCapabilitiesResult](t, face, protocol.TypeFaceCapabilitiesGet,
			protocol.FaceOperationCapabilitiesGet, protocol.FaceCapabilitiesGet{
				RequestID:      "tool-output-capabilities",
				AcceptFeatures: []string{string(protocol.FaceFeatureToolOutput), string(protocol.FaceFeatureToolVisibility)},
			})
		if !slices.Contains(capabilities.Features, protocol.FaceFeatureToolOutput) {
			t.Fatalf("tool output feature unavailable: %+v", capabilities.Features)
		}
	}
	historyAccept(t, summary, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, protocol.FaceSubscribe{
		RequestID: "summary-visibility", ConversationIDs: []string{conversation}, DetailMode: protocol.FaceDetailModeSummary,
	})
	query := protocol.FaceToolOutputList{RequestID: "list", ConversationID: conversation}
	for _, face := range []*wss.SessionConn{summary, readOnly} {
		assertReportWireError(t, face, protocol.TypeFaceToolOutputList, query, protocol.FaceErrorForbidden)
	}
	assertReportWireError(t, legacy, protocol.TypeFaceToolOutputList, query, protocol.FaceErrorInvalidRequest)
	for _, face := range []*wss.SessionConn{operator, taskReader} {
		historyAccept(t, face, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, protocol.FaceSubscribe{
			RequestID: "visibility", ConversationIDs: []string{conversation}, DetailMode: protocol.FaceDetailModeTransparent,
		})
	}
	query.Limit = 1
	list := historyCommand[protocol.FaceToolOutputListResult](t, operator, protocol.TypeFaceToolOutputList,
		protocol.FaceOperationToolOutputList, query)
	if len(list.Outputs) != 1 || list.Outputs[0].OutputID != output.ID || list.Outputs[0].MessageSeq != 1 || list.NextBeforeSeq != 0 {
		t.Fatalf("authorized list = %+v", list)
	}
	taskList := historyCommand[protocol.FaceToolOutputListResult](t, taskReader, protocol.TypeFaceToolOutputList,
		protocol.FaceOperationToolOutputList, query)
	if len(taskList.Outputs) != 1 || taskList.Outputs[0].OutputID != taskOutput.ID || taskList.NextBeforeSeq != 2 {
		t.Fatalf("authorized task list = %+v", taskList)
	}
	taskRead := protocol.FaceToolOutputRead{RequestID: "read-task", ConversationID: conversation, OutputID: taskOutput.ID, Limit: 3}
	taskPage := historyCommand[protocol.ToolOutputPage](t, taskReader, protocol.TypeFaceToolOutputRead,
		protocol.FaceOperationToolOutputRead, taskRead)
	if taskPage.Details != "任" || taskPage.NextOffset != 3 || taskPage.EOF {
		t.Fatalf("authorized task page = %+v", taskPage)
	}
	if _, err := fixture.store.UpdateFaceTokenAudited("label", "tool-output-task-reader", scopes, store.ManagementAudit{
		RequestID: "revoke-task-read", Source: "ipc", Actor: "tester", Operation: "face.update", TargetType: "face", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	taskRead.Offset = taskPage.NextOffset
	for _, face := range []*wss.SessionConn{operator, taskReader} {
		historyAccept(t, face, protocol.TypeFaceToolOutputRead, protocol.FaceOperationToolOutputRead, taskRead)
		env, result, err := wss.ReadPayload[protocol.FaceResult](face)
		if err != nil || env.Type != protocol.TypeFaceResult || result.ErrorCode != protocol.FaceErrorToolOutputNotFound || len(result.Data) != 0 {
			t.Fatalf("task evidence without current permission = %+v, %v", result, err)
		}
	}
	revokedList := historyCommand[protocol.FaceToolOutputListResult](t, taskReader, protocol.TypeFaceToolOutputList,
		protocol.FaceOperationToolOutputList, query)
	if len(revokedList.Outputs) != 1 || revokedList.Outputs[0].OutputID != output.ID || revokedList.NextBeforeSeq != 0 {
		t.Fatalf("task evidence survived scope removal: %+v", revokedList)
	}
	read := protocol.FaceToolOutputRead{RequestID: "read", ConversationID: conversation, OutputID: list.Outputs[0].OutputID,
		Offset: 3, Limit: 3}
	page := historyCommand[protocol.ToolOutputPage](t, operator, protocol.TypeFaceToolOutputRead,
		protocol.FaceOperationToolOutputRead, read)
	if page.Details != "汉" || page.NextOffset != 6 || page.EOF {
		t.Fatalf("authorized page = %+v", page)
	}
	read.ConversationID = other
	historyAccept(t, operator, protocol.TypeFaceToolOutputRead, protocol.FaceOperationToolOutputRead, read)
	env, result, err := wss.ReadPayload[protocol.FaceResult](operator)
	if err != nil || env.Type != protocol.TypeFaceResult || result.ErrorCode != protocol.FaceErrorToolOutputNotFound ||
		len(result.Data) != 0 {
		t.Fatalf("cross-conversation read = %+v, %v", result, err)
	}
	if err := fixture.store.RemoveFaceTokenByLabel("tool-output-operator"); err != nil {
		t.Fatal(err)
	}
	read.ConversationID = conversation
	assertReportWireError(t, operator, protocol.TypeFaceToolOutputRead, read, protocol.FaceErrorUnauthorized)
}
