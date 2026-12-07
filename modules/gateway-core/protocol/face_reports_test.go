package protocol

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFaceReportWireValidation(t *testing.T) {
	validateCommand := func(query FaceReportList) error {
		encoded, _ := json.Marshal(query)
		return ValidateFacePayload(TypeFaceReportList, encoded)
	}
	query := FaceReportList{RequestID: "query", ConversationID: "conversation", Before: "older"}
	if err := validateCommand(query); err != nil {
		t.Fatal(err)
	}
	query.After = "newer"
	if err := validateCommand(query); err == nil {
		t.Fatal("accepted two report anchors")
	}
	query.Before, query.Limit = "", MaxFaceReportListLimit+1
	if err := validateCommand(query); err == nil {
		t.Fatal("accepted unbounded report page")
	}

	stamp := time.Unix(1, 0).UTC()
	report := FaceReport{
		ReportID: "r1", SubjectID: "task1", SubjectKind: FaceReportSubjectTask, ReportKind: FaceReportKindTaskTerminal,
		Outcome: FaceReportOutcomeSucceeded, CreatedAt: stamp, FinishedAt: stamp.Add(time.Second),
		Evidence: []FaceReportEvidenceRef{{Kind: FaceReportEvidenceTaskLog, ID: "task1"}},
	}
	validatePage := func(page FaceReportListResult) error {
		encoded, _ := json.Marshal(page)
		return ValidateFaceResultData(FaceOperationReportList, encoded)
	}
	page := FaceReportListResult{Reports: []FaceReport{report}, NewerCursor: "r1"}
	if err := validatePage(page); err != nil {
		t.Fatal(err)
	}
	page.OlderCursor = "r1"
	if err := validatePage(page); err == nil {
		t.Fatal("accepted an older cursor without remaining reports")
	}
	page.OlderCursor = ""
	page.NewerCursor = "hidden"
	if err := validatePage(page); err == nil {
		t.Fatal("accepted a report cursor outside the page")
	}
	page.NewerCursor = "r1"
	page.Reports = append(page.Reports, report)
	if err := validatePage(page); err == nil {
		t.Fatal("accepted duplicate report IDs")
	}
	page.Reports = []FaceReport{report}
	page.Reports[0].Evidence[0].ID = "wrong-task"
	if err := validatePage(page); err == nil {
		t.Fatal("accepted evidence for a different task")
	}
	if err := ValidateFaceResultData(FaceOperationReportList, json.RawMessage(`{"reports":[],"hidden":1}`)); err == nil {
		t.Fatal("accepted unknown report result fields")
	}

	event := FaceEvent{
		ConversationID: "conversation", EventSeq: 1, Type: FaceEventReportChanged, Source: "report", Level: FaceEventLevelInfo,
		Message: "report available", Data: json.RawMessage(`{"report_id":"r1","subject_kind":"task"}`), Timestamp: stamp,
	}
	encoded, _ := json.Marshal(event)
	if err := ValidateFacePayload(TypeFaceEvent, encoded); err != nil {
		t.Fatal(err)
	}
	event.Data = json.RawMessage(`{"report_id":"r1","subject_kind":"task","raw_log":"forbidden"}`)
	encoded, _ = json.Marshal(event)
	if err := ValidateFacePayload(TypeFaceEvent, encoded); err == nil {
		t.Fatal("accepted report hint with evidence data")
	}
}
