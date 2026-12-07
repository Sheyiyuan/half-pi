package headless

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestWorkControlResponseRequiresNegotiationAndCorrelation(t *testing.T) {
	request := protocol.FaceWorkControl{FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "takeover", ConversationID: "conversation"}, WorkID: "work", ExpectedVersion: 3}
	command := workEnvelope(t, protocol.TypeFaceWorkTakeover, request)
	requestID, detail, ok := pendingDetailQuery(command)
	if !ok || requestID != request.RequestID || detail.operation != protocol.FaceOperationWorkTakeover || detail.expectedWorkVersion != request.ExpectedVersion {
		t.Fatalf("pending control request = %+v", detail)
	}
	acceptance := protocol.FaceAccepted{RequestID: requestID, ConversationID: request.ConversationID, Operation: protocol.FaceOperationWorkTakeover}
	accepted := workEnvelope(t, protocol.TypeFaceAccepted, acceptance)
	item := testHeadlessWork()
	result := protocol.FaceResult{RequestID: requestID, ConversationID: request.ConversationID, Status: protocol.FaceResultSucceeded,
		Data: workJSON(t, item)}
	pending := map[string]detailQuery{requestID: detail}
	negotiated := negotiatedDetails{reports: true, work: true}
	if err := validateDetailResponse(accepted, pending, &negotiated); err == nil {
		t.Fatal("accepted an unnegotiated control command")
	}
	capabilities := detailQuery{operation: protocol.FaceOperationCapabilitiesGet, accept: []string{string(protocol.FaceFeatureWorkControl)}}
	if err := negotiated.validateResult(workJSON(t, protocol.FaceCapabilitiesResult{
		Features: []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureWork, protocol.FaceFeatureWorkControl},
	}), capabilities); err != nil || !negotiated.workControl {
		t.Fatalf("failed to negotiate control: %v", err)
	}
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err == nil {
		t.Fatal("accepted a Work control result before acceptance")
	}
	acceptance.Operation = protocol.FaceOperationWorkResume
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceAccepted, acceptance), pending, &negotiated); err == nil {
		t.Fatal("accepted a reply with the wrong operation")
	}
	if err := validateDetailResponse(accepted, pending, &negotiated); err != nil {
		t.Fatal(err)
	}
	failed := result
	failed.Status, failed.ErrorCode, failed.Error = protocol.FaceResultFailed, protocol.FaceErrorForbidden, "denied"
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, failed), pending, &negotiated); err == nil {
		t.Fatal("accepted Work data in a failed response")
	}
	item.Version = 2
	result.Data = workJSON(t, item)
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err == nil {
		t.Fatal("accepted a snapshot older than the requested version")
	}
	item.Version, item.WorkID = 4, "another-work"
	result.Data = workJSON(t, item)
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err == nil {
		t.Fatal("accepted a result for a different Work")
	}
	item.WorkID = request.WorkID
	result.Data = workJSON(t, item)
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err != nil || len(pending) != 0 {
		t.Fatalf("expected correlated result to clear pending request: %v", err)
	}
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err == nil {
		t.Fatal("accepted unsolicited Work data after the request was complete")
	}
}

func TestWorkControlFieldsAndListRespectNegotiation(t *testing.T) {
	item := testHeadlessWork()
	get := detailQuery{operation: protocol.FaceOperationWorkGet, workID: item.WorkID}
	legacy := negotiatedDetails{reports: true, work: true}
	if err := legacy.validateResult(workJSON(t, item), get); err == nil {
		t.Fatal("legacy Work connection accepted control state")
	}
	item.ControlState, item.ControlAllowed = "", false
	data := workJSON(t, item)
	if err := legacy.validateResult(data, get); err != nil {
		t.Fatal(err)
	}
	explicitFalse := `{"control_allowed":false,` + strings.TrimPrefix(string(data), "{")
	if err := legacy.validateResult(json.RawMessage(explicitFalse), get); err == nil {
		t.Fatal("legacy Work connection accepted an explicit control field")
	}
	page := protocol.FaceWorkListResult{Works: []protocol.FaceWork{item}, NextBefore: item.WorkID}
	list := detailQuery{operation: protocol.FaceOperationWorkList, workList: protocol.FaceWorkList{Limit: 1, Before: "newer"}}
	data = workJSON(t, page)
	if err := legacy.validateResult(data, list); err == nil {
		t.Fatal("legacy Work connection accepted an unnegotiated Work page")
	}
	if err := validateDetailResult(data, list); err != nil {
		t.Fatal(err)
	}
	list.workList.Before = item.WorkID
	if err := validateDetailResult(data, list); err == nil {
		t.Fatal("Work page was allowed to repeat its exclusive anchor")
	}
}

func TestWorkCancelRequiresNewCapabilityAndCommittedIntent(t *testing.T) {
	request := protocol.FaceWorkControl{FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "cancel", ConversationID: "conversation"},
		WorkID: "work", ExpectedVersion: 3}
	requestID, detail, ok := pendingDetailQuery(workEnvelope(t, protocol.TypeFaceWorkCancel, request))
	if !ok || requestID != request.RequestID || detail.operation != protocol.FaceOperationWorkCancel {
		t.Fatalf("pending cancellation request = %+v", detail)
	}
	pending := map[string]detailQuery{requestID: detail}
	accepted := workEnvelope(t, protocol.TypeFaceAccepted, protocol.FaceAccepted{RequestID: requestID, ConversationID: request.ConversationID,
		Operation: protocol.FaceOperationWorkCancel})
	negotiated := negotiatedDetails{reports: true, work: true, workControl: true}
	if err := validateDetailResponse(accepted, pending, &negotiated); err == nil {
		t.Fatal("accepted cancellation without negotiation")
	}
	negotiated.workCancel = true
	if err := validateDetailResponse(accepted, pending, &negotiated); err != nil {
		t.Fatal(err)
	}
	item := testHeadlessWork()
	result := protocol.FaceResult{RequestID: requestID, ConversationID: request.ConversationID, Status: protocol.FaceResultSucceeded,
		Data: workJSON(t, item)}
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err == nil {
		t.Fatal("accepted a cancel result without a committed intent")
	}
	item.ControlState, item.ControlAllowed = protocol.FaceWorkControlCancelling, false
	result.Data = workJSON(t, item)
	if err := validateDetailResponse(workEnvelope(t, protocol.TypeFaceResult, result), pending, &negotiated); err != nil {
		t.Fatalf("committed cancellation rejected: %v", err)
	}
	negotiated.workCancel = false
	get := detailQuery{operation: protocol.FaceOperationWorkGet, workID: item.WorkID}
	if err := negotiated.validateResult(result.Data, get); err == nil {
		t.Fatal("older work capability accepted cancelling state")
	}
}

func testHeadlessWork() protocol.FaceWork {
	return protocol.FaceWork{WorkID: "work", Version: 4, Status: "running", ControlState: "paused", ControlAllowed: true,
		Steps: []protocol.FaceWorkStep{{Ordinal: 1, HandID: "a", TaskID: "failed", Status: "succeeded"},
			{Ordinal: 2, HandID: "b", TaskID: "baseline", Status: "pending"}}}
}

func workEnvelope(t *testing.T, kind string, input any) protocol.Envelope {
	t.Helper()
	env, err := protocol.NewEnvelope("msg", kind, input)
	if err != nil {
		t.Fatal(err)
	}
	return *env
}

func workJSON(t *testing.T, input any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
