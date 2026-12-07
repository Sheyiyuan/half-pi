package protocol

import (
	"encoding/json"
	"testing"
)

func TestFaceWorkControlCommands(t *testing.T) {
	for _, test := range []struct {
		name, kind, payload string
		valid               bool
	}{
		{"takeover", TypeFaceWorkTakeover, `{"request_id":"r","conversation_id":"c","work_id":"w","expected_version":3}`, true},
		{"resume", TypeFaceWorkResume, `{"request_id":"r","conversation_id":"c","work_id":"w","expected_version":4}`, true},
		{"cancel", TypeFaceWorkCancel, `{"request_id":"r","conversation_id":"c","work_id":"w","expected_version":4}`, true},
		{"cancel without version", TypeFaceWorkCancel, `{"request_id":"r","conversation_id":"c","work_id":"w"}`, false},
		{"missing version", TypeFaceWorkTakeover, `{"request_id":"r","conversation_id":"c","work_id":"w"}`, false},
		{"unknown field", TypeFaceWorkResume, `{"request_id":"r","conversation_id":"c","work_id":"w","expected_version":4,"force":true}`, false},
		{"list", TypeFaceWorkList, `{"request_id":"r","conversation_id":"c","before":"w","limit":20}`, true},
		{"oversized list", TypeFaceWorkList, `{"request_id":"r","conversation_id":"c","limit":21}`, false},
		{"missing conversation", TypeFaceWorkList, `{"request_id":"r"}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !IsFaceCommandType(test.kind) {
				t.Fatalf("unrecognized Face command %s", test.kind)
			}
			if err := ValidateFacePayload(test.kind, json.RawMessage(test.payload)); (err == nil) != test.valid {
				t.Fatalf("command validation = %v", err)
			}
		})
	}
}

func TestFaceWorkControlResultValidation(t *testing.T) {
	work := FaceWork{WorkID: "work", Version: 3, Status: "running", ControlState: "paused", ControlAllowed: true,
		Steps: []FaceWorkStep{{Ordinal: 1, HandID: "primary", TaskID: "failed", Status: "succeeded"},
			{Ordinal: 2, HandID: "baseline", TaskID: "succeeded", Status: "pending"}}}
	for _, operation := range []FaceOperation{FaceOperationWorkGet, FaceOperationWorkTakeover, FaceOperationWorkResume} {
		if err := ValidateFaceResultData(operation, workControlWireJSON(t, work)); err != nil {
			t.Fatalf("%s rejected valid controlled work: %v", operation, err)
		}
	}
	terminal := work
	terminal.Status, terminal.ReportID = "failed", "report"
	if err := ValidateFaceResultData(FaceOperationWorkTakeover, workControlWireJSON(t, terminal)); err == nil {
		t.Fatal("terminal work included live control state")
	}
	unknown := work
	unknown.ControlState = "other"
	if err := ValidateFaceResultData(FaceOperationWorkGet, workControlWireJSON(t, unknown)); err == nil {
		t.Fatal("accepted unknown control state")
	}
	if err := ValidateFaceResultData(FaceOperationWorkCancel, workControlWireJSON(t, work)); err == nil {
		t.Fatal("accepted a cancel result without committed intent")
	}
	cancelling := work
	cancelling.ControlState, cancelling.ControlAllowed = FaceWorkControlCancelling, false
	if err := ValidateFaceResultData(FaceOperationWorkCancel, workControlWireJSON(t, cancelling)); err != nil {
		t.Fatalf("committed cancel intent rejected: %v", err)
	}
	cancelled := cancelling
	cancelled.Status, cancelled.ControlState, cancelled.ReportID = FaceWorkStatusCancelled, "", "cancel-report"
	if err := ValidateFaceResultData(FaceOperationWorkCancel, workControlWireJSON(t, cancelled)); err != nil {
		t.Fatalf("terminal cancellation rejected: %v", err)
	}
	cancelling.CancelAllowed = true
	if err := ValidateFaceResultData(FaceOperationWorkGet, workControlWireJSON(t, cancelling)); err == nil {
		t.Fatal("cancelling work allowed further cancellation")
	}

	withEvidence := work
	withEvidence.Steps = append([]FaceWorkStep(nil), work.Steps...)
	withEvidence.Steps[0].Evidence = []FaceReportEvidenceRef{{Kind: FaceReportEvidenceTaskLog, ID: "failed"}}
	for _, test := range []struct {
		name  string
		page  FaceWorkListResult
		valid bool
	}{
		{"summary page", FaceWorkListResult{Works: []FaceWork{work}, NextBefore: "work"}, true},
		{"empty array", FaceWorkListResult{Works: []FaceWork{}}, true},
		{"missing array", FaceWorkListResult{}, false},
		{"mismatched anchor", FaceWorkListResult{Works: []FaceWork{work}, NextBefore: "elsewhere"}, false},
		{"duplicate identity", FaceWorkListResult{Works: []FaceWork{work, work}}, false},
		{"detail in summary", FaceWorkListResult{Works: []FaceWork{withEvidence}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateFaceResultData(FaceOperationWorkList, workControlWireJSON(t, test.page)); (err == nil) != test.valid {
				t.Fatalf("list validation = %v", err)
			}
		})
	}
}

func TestFaceWorkControlFeatureRequiresWorkAndReports(t *testing.T) {
	caps := FaceCapabilitiesResult{Revision: FaceProtocolRevision,
		Identity: FaceIdentity{ID: "face", Label: "face", Scopes: []FaceScope{FaceScopeSessionsRead}, Profile: FaceProfileOperator},
		Limits: FaceProtocolLimits{
			MaxChatContentBytes: MaxFaceChatContentBytes, MaxChatDeltaBytes: MaxFaceChatDeltaBytes,
			MaxChatStreamBytes: MaxFaceChatStreamBytes, MaxChatStreamChunks: MaxFaceChatStreamChunks,
			MaxMessageListLimit: MaxFaceMessageListLimit, MaxToolArgsBytes: MaxFaceToolArgsBytes, MaxToolOutputBytes: MaxFaceToolOutputBytes,
		},
	}
	caps.Features = []FaceFeature{FaceFeatureReports, FaceFeatureWork, FaceFeatureWorkControl, FaceFeatureWorkCancel}
	if err := ValidateFaceResultData(FaceOperationCapabilitiesGet, workControlWireJSON(t, caps)); err != nil {
		t.Fatalf("valid work control features were rejected: %v", err)
	}
	for _, features := range [][]FaceFeature{
		{FaceFeatureWorkControl}, {FaceFeatureReports, FaceFeatureWorkControl}, {FaceFeatureWork, FaceFeatureWorkControl},
		{FaceFeatureWorkCancel}, {FaceFeatureReports, FaceFeatureWork, FaceFeatureWorkCancel},
	} {
		caps.Features = features
		if err := ValidateFaceResultData(FaceOperationCapabilitiesGet, workControlWireJSON(t, caps)); err == nil {
			t.Fatalf("accepted missing capability dependency: %v", features)
		}
	}
}

func workControlWireJSON(t *testing.T, input any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
