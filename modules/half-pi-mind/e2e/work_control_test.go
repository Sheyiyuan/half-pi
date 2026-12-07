//go:build !windows

package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestWorkTakeoverAndResumeAcrossTwoHands(t *testing.T) {
	t.Parallel()
	const conversationID = "work-takeover"
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	builds, principal := createDelegationBuildFixtures(t, fixture, root, conversationID)
	foreignPrincipal := workControlFacePrincipal(t, fixture, "face-b")
	builds[0].marker = "Primary build failed before the baseline comparison"
	writeFile(t, filepath.Join(builds[0].workDir, "build-result.txt"), builds[0].marker+"\n", 0600)
	runDelegationBuildCommands(t, binaries, fixture, conversationID, builds,
		[2]string{"cat build-result.txt && exit 1", "cat build-result.txt"})

	writeWorkWorkerScript(t, fixture, conversationID, builds[0], principal, foreignPrincipal)
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startPilotHands(t, binaries, fixture, ready, builds[:1])
	owner := startWorkFace(t, binaries, fixture, "face-a", protocol.FaceFeatureWorkControl)
	created := createProcessWork(t, owner, protocol.FaceWorkCreate{
		FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "create-takeover", ConversationID: conversationID},
		FailedTaskID:    builds[0].taskID, BaselineTaskID: builds[1].taskID,
	})
	queued := awaitProcessWork(t, owner, conversationID, created.WorkID, func(item protocol.FaceWork) bool {
		return item.Steps[0].Status == "succeeded" && item.Steps[1].Status == "queued"
	})
	if !queued.ControlAllowed || queued.ControlState != "" {
		t.Fatalf("owner did not receive control rights: %+v", queued)
	}
	request := protocol.FaceWorkControl{
		FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "takeover-work", ConversationID: conversationID},
		WorkID:          queued.WorkID, ExpectedVersion: queued.Version,
	}
	observer := startWorkFace(t, binaries, fixture, "face-b", protocol.FaceFeatureWorkControl)
	observer.send(t, protocol.TypeFaceWorkTakeover, request)
	if failure := awaitFaceError(t, observer, request.RequestID); failure.Code != protocol.FaceErrorForbidden {
		t.Fatalf("a different principal could take control: %+v", failure)
	}
	observer.stop(t)
	owner.send(t, protocol.TypeFaceWorkTakeover, request)
	awaitWorkResult(t, owner, request.RequestID, protocol.FaceOperationWorkTakeover)
	paused := awaitProcessWork(t, owner, conversationID, queued.WorkID, func(item protocol.FaceWork) bool {
		return item.ControlState == "paused"
	})
	if paused.Version <= queued.Version || paused.Steps[0].AttemptID != queued.Steps[0].AttemptID || paused.ReportID != "" {
		t.Fatalf("takeover lost the completed step or ended the work: %+v", paused)
	}
	owner.stop(t)
	mind.forceStop()
	if err := hands[0].interruptAndWait(); err != nil {
		t.Fatalf("stop first Hand: %v", err)
	}

	// 重启后模型只允许 B 的证据读取。交还之前也不允许消费这段模型脚本。
	writeWorkWorkerScript(t, fixture, conversationID, builds[1], principal, foreignPrincipal)
	mind, ready = startReportMind(t, binaries, fixture)
	hands = startPilotHands(t, binaries, fixture, ready, builds)
	legacyBinaries := binaries
	if face := os.Getenv("HALF_PI_E2E_WORK_V1_FACE"); face != "" {
		legacyBinaries.face = face
	}
	legacy := startWorkFace(t, legacyBinaries, fixture, "face-a")
	legacyState := awaitProcessWork(t, legacy, conversationID, created.WorkID, func(item protocol.FaceWork) bool { return true })
	if legacyState.ControlAllowed || legacyState.ControlState != "" {
		t.Fatalf("legacy Work client got control fields: %+v", legacyState)
	}
	legacy.stop(t)
	checkTUIWorkPaused(t, binaries, fixture, ready.FaceURL, conversationID, created.WorkID, builds[0].marker)
	owner = startWorkFace(t, binaries, fixture, "face-a", protocol.FaceFeatureWorkControl)
	list := protocol.FaceWorkList{FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "recover-work-list", ConversationID: conversationID}}
	owner.send(t, protocol.TypeFaceWorkList, list)
	awaitAccepted(t, owner, list.RequestID, protocol.FaceOperationWorkList)
	result := awaitResult(t, owner, list.RequestID)
	requireSuccessfulResult(t, result, protocol.FaceOperationWorkList)
	page, err := protocol.StrictDecode[protocol.FaceWorkListResult](result.Data)
	if err != nil || len(page.Works) != 1 || page.Works[0].WorkID != created.WorkID || page.Works[0].ControlState != "paused" ||
		!page.Works[0].ControlAllowed || page.Works[0].Steps[0].Conclusion != "" || len(page.Works[0].Steps[0].Evidence) != 0 {
		t.Fatalf("work list did not recover a private-detail-free paused summary: %+v, %v", page, err)
	}
	owner.send(t, protocol.TypeFaceWorkTakeover, request)
	replayed := awaitWorkResult(t, owner, request.RequestID, protocol.FaceOperationWorkTakeover)
	if replayed.Version != paused.Version || replayed.ControlState != "paused" || replayed.Steps[0].Conclusion != builds[0].marker {
		t.Fatalf("takeover replay changed its receipt or lost A evidence: %+v", replayed)
	}
	request.ExpectedVersion++
	owner.send(t, protocol.TypeFaceWorkTakeover, request)
	if failure := awaitFaceError(t, owner, request.RequestID); failure.Code != protocol.FaceErrorRequestConflict {
		t.Fatalf("takeover accepted a different intent for the same request: %+v", failure)
	}
	request.RequestID, request.ExpectedVersion = "resume-stale", queued.Version
	owner.send(t, protocol.TypeFaceWorkResume, request)
	if failure := awaitFaceError(t, owner, request.RequestID); failure.Code != protocol.FaceErrorRequestConflict {
		t.Fatalf("resume accepted a stale version: %+v", failure)
	}
	assertOriginalWorkAttemptDidNotStart(t, fixture.database, created.WorkID, queued.Steps[1].AttemptID)

	request.RequestID, request.ExpectedVersion = "resume-work", paused.Version
	owner.send(t, protocol.TypeFaceWorkResume, request)
	awaitWorkResult(t, owner, request.RequestID, protocol.FaceOperationWorkResume)
	complete := awaitProcessWork(t, owner, conversationID, created.WorkID, func(item protocol.FaceWork) bool {
		return item.Status == "succeeded"
	})
	if complete.ControlState != "" || complete.ControlAllowed || complete.ReportID == "" ||
		complete.Steps[0].AttemptID != queued.Steps[0].AttemptID || complete.Steps[1].AttemptID == queued.Steps[1].AttemptID ||
		complete.Steps[1].Conclusion != builds[1].marker {
		t.Fatalf("resume did not run just B with a fresh attempt: %+v", complete)
	}
	owner.send(t, protocol.TypeFaceWorkResume, request)
	if replay := awaitWorkResult(t, owner, request.RequestID, protocol.FaceOperationWorkResume); replay.ReportID != complete.ReportID {
		t.Fatalf("resumed work replay did not return its final result: %+v", replay)
	}
	db := openReportTestDB(t, fixture.database)
	var a, b, started, reports int
	if err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM work_attempts WHERE work_id = ? AND step_ordinal = 1),
		(SELECT COUNT(*) FROM work_attempts WHERE work_id = ? AND step_ordinal = 2),
		(SELECT COUNT(*) FROM work_attempts a JOIN delegations d ON d.delegation_id = a.delegation_id
			WHERE a.work_id = ? AND a.step_ordinal = 2 AND d.started_at > 0),
		(SELECT COUNT(*) FROM conversation_reports WHERE subject_id = ? AND subject_kind = 'work')`,
		created.WorkID, created.WorkID, created.WorkID, created.WorkID).Scan(&a, &b, &started, &reports); err != nil || a != 1 || b != 2 || started != 1 || reports != 1 {
		t.Fatalf("unexpected takeover/resume counts: A %d, B %d, started B %d, reports %d (%v)", a, b, started, reports, err)
	}
	owner.stop(t)
	stopDelegationProcesses(t, mind, hands)
}

func workControlFacePrincipal(t *testing.T, fixture processFixture, label string) string {
	t.Helper()
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	identity, err := db.FaceIdentityByLabel(label)
	if err != nil || identity == nil {
		t.Fatalf("work control Face identity %s unavailable: %v", label, err)
	}
	return identity.ID
}

func assertOriginalWorkAttemptDidNotStart(t *testing.T, database, workID, attemptID string) {
	t.Helper()
	db := openReportTestDB(t, database)
	for until := time.Now().Add(time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		var started, attempts int
		var status string
		if err := db.QueryRow(`SELECT d.status, d.started_at,
			(SELECT COUNT(*) FROM work_attempts WHERE work_id = a.work_id AND step_ordinal = 2)
			FROM work_attempts a JOIN delegations d ON d.delegation_id = a.delegation_id
			WHERE a.work_id = ? AND a.attempt_id = ?`, workID, attemptID).Scan(&status, &started, &attempts); err != nil || status != "cancelled" || started != 0 || attempts != 1 {
			t.Fatalf("paused work dispatched the baseline attempt: %s, %d, %d (%v)", status, started, attempts, err)
		}
	}
}
