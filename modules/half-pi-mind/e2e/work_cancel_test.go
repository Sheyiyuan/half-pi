//go:build !windows

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
)

func TestWorkCancelAfterPilotDisabled(t *testing.T) {
	t.Parallel()
	const conversationID = "work-cancel"
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	builds, principal := createDelegationBuildFixtures(t, fixture, root, conversationID)
	writeFile(t, filepath.Join(builds[0].workDir, "build-result.txt"), builds[0].marker+"\n", 0600)
	runDelegationBuildCommands(t, binaries, fixture, conversationID, builds,
		[2]string{"cat build-result.txt && exit 1", "cat build-result.txt"})
	writeWorkWorkerScript(t, fixture, conversationID, builds[0], principal)
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startPilotHands(t, binaries, fixture, ready, builds[:1])
	owner := startWorkFace(t, binaries, fixture, "face-a", protocol.FaceFeatureWorkControl, protocol.FaceFeatureWorkCancel)
	create := protocol.FaceWorkCreate{
		FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "create-owner-cancel", ConversationID: conversationID},
		FailedTaskID:    builds[0].taskID, BaselineTaskID: builds[1].taskID,
	}
	first := createProcessWork(t, owner, create)
	queued := awaitProcessWork(t, owner, conversationID, first.WorkID, func(item protocol.FaceWork) bool {
		return item.Steps[0].Status == "succeeded" && item.Steps[1].Status == "queued"
	})
	control := protocol.FaceWorkControl{
		FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "pause-before-disable", ConversationID: conversationID},
		WorkID:          queued.WorkID, ExpectedVersion: queued.Version,
	}
	owner.send(t, protocol.TypeFaceWorkTakeover, control)
	paused := awaitWorkResult(t, owner, control.RequestID, protocol.FaceOperationWorkTakeover)
	if paused.ControlState != "paused" {
		t.Fatalf("work with a queued child did not pause: %+v", paused)
	}
	if err := hands[0].interruptAndWait(); err != nil {
		t.Fatalf("stop first Hand: %v", err)
	}
	create.RequestID = "create-offline-admin-cancel"
	offlineWork := createProcessWork(t, owner, create)
	awaitProcessWork(t, owner, conversationID, offlineWork.WorkID, func(item protocol.FaceWork) bool {
		return item.Steps[0].Status == "queued"
	})
	owner.stop(t)
	mind.forceStop()

	local := runMindCLI(t, binaries.mind, fixture.workDir, fixture.home,
		"work", "cancel", "--id", offlineWork.WorkID, "--format", "json")
	requireCLIExit(t, local, 0)
	localResult := decodeCLIResult[management.WorkCancelResult](t, local.stdout)
	if localResult.WorkID != offlineWork.WorkID || localResult.Status != "cancelled" || localResult.ReportID == "" {
		t.Fatalf("offline admin did not durably cancel work: %+v", localResult)
	}
	disableWorkPilot(t, fixture)
	mind, _ = startReportMind(t, binaries, fixture)
	owner = startWorkFace(t, binaries, fixture, "face-a", protocol.FaceFeatureWorkControl, protocol.FaceFeatureWorkCancel)
	recovered := awaitProcessWork(t, owner, conversationID, first.WorkID, func(item protocol.FaceWork) bool {
		return item.ControlState == "paused"
	})
	if recovered.ControlAllowed || !recovered.CancelAllowed {
		t.Fatalf("disabled pilot exposed wrong work controls: %+v", recovered)
	}
	control.RequestID, control.ExpectedVersion = "permanent-owner-cancel", recovered.Version
	owner.send(t, protocol.TypeFaceWorkCancel, control)
	cancelled := awaitWorkResult(t, owner, control.RequestID, protocol.FaceOperationWorkCancel)
	if cancelled.Status != "cancelled" || cancelled.ReportID == "" || cancelled.CancelAllowed ||
		cancelled.Steps[0].AttemptID != queued.Steps[0].AttemptID || cancelled.Steps[0].Status != "succeeded" {
		t.Fatalf("owner cancellation did not preserve completed work: %+v", cancelled)
	}
	owner.send(t, protocol.TypeFaceWorkCancel, control)
	if replay := awaitWorkResult(t, owner, control.RequestID, protocol.FaceOperationWorkCancel); replay.ReportID != cancelled.ReportID {
		t.Fatalf("replayed cancellation changed the report: %+v", replay)
	}
	checkWorkCancellationReports(t, owner, conversationID, protocol.FaceReportOutcomeCancelled, localResult.ReportID, cancelled.ReportID)
	owner.stop(t)
	legacyBinaries := binaries
	if face := os.Getenv("HALF_PI_E2E_WORK_V1_FACE"); face != "" {
		legacyBinaries.face = face
	}
	legacy := startWorkFace(t, legacyBinaries, fixture, "face-a", protocol.FaceFeatureWorkControl)
	get := protocol.FaceWorkGet{
		FaceCommandMeta: protocol.FaceCommandMeta{RequestID: "read-legacy-cancelled", ConversationID: conversationID},
		WorkID:          first.WorkID,
	}
	legacy.send(t, protocol.TypeFaceWorkGet, get)
	if oldView := awaitWorkResult(t, legacy, get.RequestID, protocol.FaceOperationWorkGet); oldView.Status != "interrupted" ||
		oldView.ReportID != cancelled.ReportID || oldView.CancelAllowed {
		t.Fatalf("old Face received unsupported cancellation state: %+v", oldView)
	}
	checkWorkCancellationReports(t, legacy, conversationID, protocol.FaceReportOutcomeInterrupted, localResult.ReportID, cancelled.ReportID)
	legacy.stop(t)

	local = runMindCLI(t, binaries.mind, fixture.workDir, fixture.home,
		"work", "cancel", "--id", offlineWork.WorkID, "--format", "json")
	requireCLIExit(t, local, 0)
	if replay := decodeCLIResult[management.WorkCancelResult](t, local.stdout); replay != localResult {
		t.Fatalf("online admin replay changed offline cancellation: %+v", replay)
	}
	db := openReportTestDB(t, fixture.database)
	var offlineAudits, onlineAudits int
	if err := db.QueryRow(`SELECT COUNT(*) FILTER (WHERE source = 'offline_cli'), COUNT(*) FILTER (WHERE source = 'ipc')
		FROM management_audits WHERE operation = 'work.cancel' AND target_id = ? AND status = 'succeeded'`,
		offlineWork.WorkID).Scan(&offlineAudits, &onlineAudits); err != nil || offlineAudits != 1 || onlineAudits != 1 {
		t.Fatalf("missing offline or online management audit: offline=%d, ipc=%d, err=%v", offlineAudits, onlineAudits, err)
	}
	stopDelegationProcesses(t, mind, nil)
}

func disableWorkPilot(t *testing.T, fixture processFixture) {
	t.Helper()
	path := filepath.Join(fixture.home, ".half-pi", "config.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(data), "work_enabled = true", "work_enabled = false", 1)
	if updated == string(data) {
		t.Fatal("fixture did not enable the Work pilot")
	}
	writeFile(t, path, updated, 0600)
}

func checkWorkCancellationReports(t *testing.T, face *faceClient, conversationID string, outcome protocol.FaceReportOutcome, ids ...string) {
	t.Helper()
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	for _, report := range listProcessReports(t, face, conversationID).Reports {
		if report.SubjectKind != protocol.FaceReportSubjectWork {
			continue
		}
		if !want[report.ReportID] || report.Outcome != outcome {
			t.Fatalf("unexpected work cancellation report: %+v", report)
		}
		delete(want, report.ReportID)
	}
	if len(want) != 0 {
		t.Fatalf("missing work cancellation reports: %v", want)
	}
}
