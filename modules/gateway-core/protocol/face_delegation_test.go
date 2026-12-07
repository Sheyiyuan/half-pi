package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFaceDelegationWireValidation(t *testing.T) {
	t.Run("authorization is explicit and bounded", func(t *testing.T) {
		for _, test := range []struct {
			grant string
			valid bool
		}{
			{`{}`, false},
			{`{"hand_id":"hand","task_ids":["task"]}`, true},
			{`{"hand_id":"hand","task_ids":["task","task"]}`, false},
			{`{"hand_id":"hand","task_ids":["task"],"raw_log":true}`, false},
		} {
			wire := json.RawMessage(`{"request_id":"r","conversation_id":"c","content":"brief","delegation":` + test.grant + `}`)
			if err := ValidateFacePayload(TypeFaceChat, wire); (err == nil) != test.valid {
				t.Errorf("grant %s validation = %v", test.grant, err)
			}
		}
	})
	stamp := time.Unix(1, 0).UTC()
	record := FaceDelegation{DelegationID: "d", HandID: "hand", ParentChatID: "parent", Version: 3,
		Status: FaceDelegationSucceeded, Reason: "completed", CreatedAt: stamp, StartedAt: &stamp, FinishedAt: &stamp,
		ReportID: "report", Conclusion: "Tasks finished successfully.", Evidence: []FaceReportEvidenceRef{{Kind: FaceReportEvidenceTaskStatus, ID: "task"}},
	}
	check := func(operation FaceOperation, data any, valid bool) {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateFaceResultData(operation, raw); (err == nil) != valid {
			t.Fatalf("validation for %s = %v", raw, err)
		}
	}
	check(FaceOperationDelegationGet, record, true)
	check(FaceOperationDelegationList, FaceDelegationListResult{Delegations: []FaceDelegation{record, record}}, false)
	record.Conclusion = strings.Repeat("x", MaxFaceDelegationConclusionBytes+1)
	check(FaceOperationDelegationGet, record, false)
	record.Conclusion = ""
	record.Status, record.ReportID, record.Reason, record.FinishedAt, record.Evidence = FaceDelegationRunning, "", "", nil, nil
	check(FaceOperationDelegationCancel, record, false)
	record.CancelRequestedAt = &stamp
	check(FaceOperationDelegationCancel, record, true)

	event := FaceEvent{ConversationID: "c", EventSeq: 1, Type: FaceEventDelegationChanged, Source: "delegation",
		Level: FaceEventLevelInfo, Message: "updated", Timestamp: stamp, Data: json.RawMessage(`{"delegation_id":"d","version":3}`)}
	raw, _ := json.Marshal(event)
	if err := ValidateFacePayload(TypeFaceEvent, raw); err != nil {
		t.Fatal(err)
	}
	event.Data = json.RawMessage(`{"delegation_id":"d","version":3,"conclusion":"hidden"}`)
	raw, _ = json.Marshal(event)
	if err := ValidateFacePayload(TypeFaceEvent, raw); err == nil {
		t.Fatal("event included delegation detail")
	}
}

func TestDelegationApprovalWireValidation(t *testing.T) {
	now := time.Now().UTC()
	binding := &DelegationApprovalBinding{DelegationID: "delegation", HandID: "hand", Step: 1, PolicyVersion: "worker-v1"}
	request := ApprovalRequest{ApprovalID: "approval", ConversationID: "conversation", RequestID: "chat",
		Tool: "read_task_log", Reason: "read diagnostics", ArgsDigest: "sha256:" + strings.Repeat("a", 64),
		ExpiresAt: now.Add(time.Minute), Delegation: binding}
	if err := validateApprovalRequest(request); err != nil {
		t.Fatal(err)
	}
	request.ArgsDigest = "arbitrary digest"
	if err := validateApprovalRequest(request); err == nil {
		t.Fatal("delegation approval accepted an invalid argument digest")
	}

	item := FaceDelegation{DelegationID: "delegation", ParentChatID: "chat", HandID: "hand", Version: 2,
		Status: FaceDelegationAwaitingApproval, ApprovalID: "approval", CreatedAt: now, StartedAt: &now}
	if err := validateFaceDelegation(item); err != nil {
		t.Fatal(err)
	}
	item.Status = FaceDelegationRunning
	if err := validateFaceDelegation(item); err == nil {
		t.Fatal("running delegation exposed a pending approval")
	}
	item.Status, item.ApprovalGranted = FaceDelegationAwaitingApproval, true
	if err := validateFaceDelegation(item); err == nil {
		t.Fatal("approved delegation exposed a pending approval")
	}
	item.ApprovalID = ""
	if err := validateFaceDelegation(item); err != nil {
		t.Fatalf("approved delegation waiting for execution did not decode: %v", err)
	}
	item.CancelRequestedAt = &now
	if err := validateFaceDelegation(item); err == nil {
		t.Fatal("cancelling delegation advertised an active approval grant")
	}

	check := func(decision FaceApprovalDecision) error {
		t.Helper()
		data, err := json.Marshal(ApprovalResolvedEventData{ApprovalID: "approval", Actor: "actor", Decision: decision, Delegation: binding})
		if err != nil {
			t.Fatal(err)
		}
		message, err := NewEnvelope("event", TypeFaceEvent, FaceEvent{EventSeq: 1, Type: FaceEventApprovalResolved,
			RequestID: "chat", ConversationID: "conversation", Source: "approval", Level: FaceEventLevelInfo,
			Message: "approval resolved", Timestamp: now, Data: data})
		if err != nil {
			t.Fatal(err)
		}
		return ValidateFacePayload(message.Type, message.Payload)
	}
	if err := check(FaceApprovalAllowSession); err == nil {
		t.Fatal("delegation approval accepted a session decision")
	}
	if err := check(FaceApprovalAllowOnce); err != nil {
		t.Fatal(err)
	}
}
