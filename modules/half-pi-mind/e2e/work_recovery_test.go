//go:build !windows

package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestWorkRecoversAcrossTwoHands(t *testing.T) {
	t.Parallel()
	const conversationID = "work-diagnosis"
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	builds, principal := createDelegationBuildFixtures(t, fixture, root, conversationID)
	builds[0].marker = "Compiler failure on the primary Hand"
	writeFile(t, filepath.Join(builds[0].workDir, "build-result.txt"), builds[0].marker+"\n", 0600)
	runDelegationBuildCommands(t, binaries, fixture, conversationID, builds,
		[2]string{"cat build-result.txt && exit 1", "cat build-result.txt"})

	writeWorkWorkerScript(t, fixture, conversationID, builds[0], principal)
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startPilotHands(t, binaries, fixture, ready, builds[:1])
	owner := startWorkFace(t, binaries, fixture, "face-a")
	request := protocol.FaceWorkCreate{
		FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "create-diagnosis", ConversationID: conversationID},
		FailedTaskID:    builds[0].taskID, BaselineTaskID: builds[1].taskID,
	}
	created := createProcessWork(t, owner, request)
	owner.stop(t)
	db := openReportTestDB(t, fixture.database)
	var firstAttempt, secondAttempt string
	awaitReportCondition(t, "A is complete and B is durably queued with Face offline", func() bool {
		err := db.QueryRow(`SELECT a.attempt_id, b.attempt_id FROM work_attempts a JOIN work_attempts b ON b.work_id = a.work_id
			JOIN delegations d ON d.delegation_id = b.delegation_id
			WHERE a.work_id = ? AND a.step_ordinal = 1 AND a.status = 'succeeded'
			AND b.step_ordinal = 2 AND b.status = 'running' AND d.status = 'queued'`, created.WorkID).Scan(&firstAttempt, &secondAttempt)
		return err == nil
	})
	mind.forceStop()
	if err := hands[0].interruptAndWait(); err != nil {
		t.Fatalf("stop first Hand: %v", err)
	}

	// 重启后的模型仅接受 B 的读取请求，A 的任何重放都会令用例失败。
	writeWorkWorkerScript(t, fixture, conversationID, builds[1], principal)
	mind, ready = startReportMind(t, binaries, fixture)
	hands = startPilotHands(t, binaries, fixture, ready, builds[:1])
	reader := startWorkFace(t, binaries, fixture, "face-a")
	recovered := awaitProcessWork(t, reader, conversationID, created.WorkID, func(item protocol.FaceWork) bool {
		return item.Steps[1].Status == "queued"
	})
	if recovered.Steps[0].AttemptID != firstAttempt || recovered.Steps[0].Conclusion != builds[0].marker ||
		recovered.Steps[1].AttemptID != secondAttempt {
		t.Fatalf("work state lost across Mind restart: %+v", recovered)
	}
	hands = append(hands, startPilotHands(t, binaries, fixture, ready, builds[1:])...)
	finished := awaitProcessWork(t, reader, conversationID, created.WorkID, func(item protocol.FaceWork) bool {
		return item.Status == "succeeded"
	})
	if finished.ReportID == "" || finished.Steps[0].AttemptID != firstAttempt || finished.Steps[1].AttemptID != secondAttempt {
		t.Fatalf("work lost attempts or the report during recovery: %+v", finished)
	}
	for index, step := range finished.Steps {
		build := builds[index]
		if step.Status != "succeeded" || step.HandID != build.credential.Label || step.TaskID != build.taskID ||
			step.Conclusion != build.marker || len(step.Evidence) != 1 ||
			step.Evidence[0] != (protocol.FaceReportEvidenceRef{Kind: protocol.FaceReportEvidenceTaskLog, ID: step.TaskID}) {
			t.Fatalf("work step %d returned the wrong device evidence: %+v", index, step)
		}
	}
	page := listProcessReports(t, reader, conversationID)
	var aggregate int
	for _, report := range page.Reports {
		switch report.SubjectKind {
		case protocol.FaceReportSubjectWork:
			if report.ReportID != finished.ReportID || report.SubjectID != finished.WorkID || report.Outcome != protocol.FaceReportOutcomeSucceeded {
				t.Fatalf("wrong terminal work report: %+v", report)
			}
			if len(report.Evidence) != 2 || report.Evidence[0].ID != builds[0].taskID || report.Evidence[1].ID != builds[1].taskID {
				t.Fatalf("work report lost a source task: %+v", report)
			}
			aggregate++
		case protocol.FaceReportSubjectTask:
		default:
			t.Fatalf("work's private child report leaked: %+v", report)
		}
	}
	if len(page.Reports) != 3 || aggregate != 1 {
		t.Fatalf("expected two task reports and one work report: %+v", page)
	}
	if replay := createProcessWork(t, reader, request); replay.WorkID != finished.WorkID || replay.ReportID != finished.ReportID {
		t.Fatalf("replay created a new work or report: %+v", replay)
	}
	request.FailedTaskID, request.BaselineTaskID = request.BaselineTaskID, request.FailedTaskID
	reader.send(t, protocol.TypeFaceWorkCreate, request)
	if failure := awaitFaceError(t, reader, request.RequestID); failure.Code != protocol.FaceErrorRequestConflict {
		t.Fatalf("same work key with different inputs: %+v", failure)
	}
	observer := startWorkFace(t, binaries, fixture, "face-b")
	shared := awaitProcessWork(t, observer, conversationID, finished.WorkID, func(item protocol.FaceWork) bool {
		return item.Status == "succeeded"
	})
	for _, step := range shared.Steps {
		if step.Conclusion != "" || len(step.Evidence) != 0 {
			t.Fatalf("another principal received private diagnostics: %+v", step)
		}
	}
	observer.stop(t)
	legacy := startDelegationFace(t, binaries, fixture, "face-b")
	if legacyPage := listProcessReports(t, legacy, conversationID); len(legacyPage.Reports) != 2 {
		t.Fatalf("Face without work.v1 received work data: %+v", legacyPage)
	}
	legacy.stop(t)
	assertWorkDurableCounts(t, fixture.database, conversationID)
	reader.stop(t)
	stopDelegationProcesses(t, mind, hands)
}

func writeWorkWorkerScript(t *testing.T, fixture processFixture, conversationID string, build delegationBuildFixture, principals ...string) {
	t.Helper()
	logData := workTestJSON(t, map[string]any{
		"text": string(build.log.Data), "offset": build.log.Offset, "next_offset": build.log.NextOffset,
		"eof": build.log.EOF, "truncated": build.log.Truncated,
	})
	modelLog := workTestJSON(t, struct {
		Reference string `json:"reference"`
		Kind      string `json:"kind"`
		Data      string `json:"data"`
	}{"e1", "log", logData})
	answer := workTestJSON(t, map[string]any{"summary": build.marker, "needs_user": false, "references": []string{"e1"}})
	steps := []map[string]any{
		scriptStep("user", "", "", toolResponse("work-log", "read_task_log", map[string]any{"task_id": build.taskID, "offset": 0, "limit": 2048})),
		scriptStep("tool", modelLog, "work-log", map[string]any{"content": answer}),
	}
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "fixtures", "work-worker.json"),
		workTestJSON(t, map[string]any{"version": 1, "steps": steps}), 0600)
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), mindConfig()+fmt.Sprintf(`
[[llm.providers]]
name = "work-worker"
adapter = "scripted"
script_path = "fixtures/work-worker.json"

[[llm.models]]
id = "work-worker"
provider = "work-worker"
context_window = 32768
max_tokens = 4096

[delegation]
enabled = true
work_enabled = true
model = "work-worker"
conversation_ids = [%q]
principal_ids = %s
`, conversationID, workTestJSON(t, principals)), 0600)
}

func workTestJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func startWorkFace(t *testing.T, binaries testBinaries, fixture processFixture, label string, extra ...protocol.FaceFeature) *faceClient {
	t.Helper()
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig[label], label)
	const requestID = "work-capabilities"
	features := []string{string(protocol.FaceFeatureReports), string(protocol.FaceFeatureWork)}
	for _, feature := range extra {
		features = append(features, string(feature))
	}
	face.send(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID: requestID, AcceptFeatures: features,
	})
	awaitAccepted(t, face, requestID, protocol.FaceOperationCapabilitiesGet)
	result := awaitResult(t, face, requestID)
	requireSuccessfulResult(t, result, protocol.FaceOperationCapabilitiesGet)
	capabilities, err := protocol.StrictDecode[protocol.FaceCapabilitiesResult](result.Data)
	if err != nil || !containsFaceFeature(capabilities.Features, protocol.FaceFeatureWork) {
		t.Fatalf("work capability missing: %+v, %v", capabilities, err)
	}
	for _, feature := range extra {
		if !containsFaceFeature(capabilities.Features, feature) {
			t.Fatalf("work capability %s missing: %+v", feature, capabilities)
		}
	}
	return face
}

func createProcessWork(t *testing.T, face *faceClient, request protocol.FaceWorkCreate) protocol.FaceWork {
	t.Helper()
	face.send(t, protocol.TypeFaceWorkCreate, request)
	return awaitWorkResult(t, face, request.RequestID, protocol.FaceOperationWorkCreate)
}

func awaitProcessWork(t *testing.T, face *faceClient, conversationID, id string, predicate func(protocol.FaceWork) bool) protocol.FaceWork {
	t.Helper()
	var item protocol.FaceWork
	var sequence int
	awaitReportCondition(t, "work step committed", func() bool {
		sequence++
		requestID := fmt.Sprintf("work-get-%d", sequence)
		face.send(t, protocol.TypeFaceWorkGet, protocol.FaceWorkGet{
			FaceCommandMeta: protocol.FaceCommandMeta{RequestID: requestID, ConversationID: conversationID}, WorkID: id,
		})
		item = awaitWorkResult(t, face, requestID, protocol.FaceOperationWorkGet)
		if item.Status == "failed" || item.Status == "interrupted" {
			t.Fatalf("work terminated before the expected step: %+v", item)
		}
		return predicate(item)
	})
	return item
}

func awaitWorkResult(t *testing.T, face *faceClient, requestID string, op protocol.FaceOperation) protocol.FaceWork {
	t.Helper()
	awaitAccepted(t, face, requestID, op)
	result := awaitResult(t, face, requestID)
	requireSuccessfulResult(t, result, op)
	work, err := protocol.StrictDecode[protocol.FaceWork](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return work
}

func assertWorkDurableCounts(t *testing.T, database, conversationID string) {
	t.Helper()
	db := openReportTestDB(t, database)
	var attempts, sends, reports int
	if err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM work_attempts),
		(SELECT COUNT(*) FROM remote_runs WHERE session_id = ? AND sent_at > 0),
		(SELECT COUNT(*) FROM conversation_reports WHERE conversation_id = ? AND subject_kind = 'work')`,
		conversationID, conversationID).Scan(&attempts, &sends, &reports); err != nil || attempts != 2 || sends != 2 || reports != 1 {
		t.Fatalf("work recovery counts = attempts %d, build dispatches %d, aggregate reports %d (%v)", attempts, sends, reports, err)
	}
}
