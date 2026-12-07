package protocol

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRuleAnalysisWireAuthorization(t *testing.T) {
	for _, test := range []struct {
		name, body string
		wantValid  bool
	}{
		{"enable", `"expected_revision":0,"enabled":true,"expires_at":"2030-01-01T00:00:00Z","allow_result":true`, true},
		{"revoke", `"expected_revision":1,"enabled":false`, true},
		{"missing explicit revocation", `"expected_revision":1`, false},
		{"missing revision", `"enabled":false`, false},
		{"missing expiry", `"expected_revision":0,"enabled":true`, false},
		{"result on revoke", `"expected_revision":1,"enabled":false,"allow_result":true`, false},
		{"unrecognized field", `"expected_revision":1,"enabled":false,"hand_id":"other"`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := json.RawMessage(`{"request_id":"request","conversation_id":"conversation","rule_id":"rule",` + test.body + `}`)
			if err := ValidateFacePayload(TypeFaceRuleAnalysisSet, payload); (err == nil) != test.wantValid {
				t.Fatalf("validate request = %v, want valid %t", err, test.wantValid)
			}
		})
	}
}

func TestRuleAnalysisReportAndDelegationProjection(t *testing.T) {
	now := time.Now()
	item := FaceDelegation{
		DelegationID: "delegation", HandID: "hand", Version: 1, Status: FaceDelegationQueued, CreatedAt: now,
		Origin: FaceDelegationOriginRuleTrigger, TriggerID: "trigger", SourceReportID: "source",
	}
	if err := validateFaceDelegation(item); err != nil {
		t.Fatal(err)
	}
	item.ParentChatID = "unrelated-chat"
	if err := validateFaceDelegation(item); err == nil {
		t.Fatal("rule delegation accepted a parent Chat")
	}
	report := FaceReport{
		ReportID: "report", SubjectID: "trigger", SubjectKind: FaceReportSubjectRuleTrigger,
		ReportKind: FaceReportKindRuleMatch, Outcome: FaceReportOutcomeFailed, CreatedAt: now, FinishedAt: now,
		Evidence: []FaceReportEvidenceRef{{Kind: FaceReportEvidenceTaskStatus, ID: "task"}},
	}
	if err := validateFaceReport(report); err != nil {
		t.Fatal(err)
	}
	report.Evidence[0].Kind = FaceReportEvidenceTaskResult
	if err := validateFaceReport(report); err == nil {
		t.Fatal("rule match report accepted detailed evidence")
	}
}
