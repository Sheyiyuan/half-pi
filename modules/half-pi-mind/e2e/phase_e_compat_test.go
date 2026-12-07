//go:build !windows

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestPhaseED5PersistedStateMigration(t *testing.T) {
	d5 := os.Getenv("HALF_PI_E2E_PHASE_D_DIR")
	if d5 == "" {
		t.Skip("D5 Mind、Face 和 Hand 由阶段 E 兼容验收环境提供")
	}
	t.Parallel()
	root := t.TempDir()
	legacy := testBinaries{mind: filepath.Join(d5, "mind"), face: filepath.Join(d5, "face"), hand: filepath.Join(d5, "hand")}
	current := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareD5CompatibilityFixture(t, root, legacy.mind)
	const buildPrompt, buildAnswer, toolID = "start the migration fixture build", "migration fixture build started", "legacy-build"
	const waitPrompt, pendingRequest = "pause at approval before migration", "legacy-pending-approval"
	writeReportScript(t, fixture,
		scriptStep("user", buildPrompt, "", toolResponse(toolID, "use_hand", map[string]any{
			"hand_id": handID, "tool": "exec_command", "confirm": true, "background": true,
			"task_timeout_ms": 30000, "args": map[string]any{"command": "printf 'phase-d artifact\\n'"},
		})),
		scriptStep("tool", "", toolID, map[string]any{"content": buildAnswer}),
		scriptStep("user", waitPrompt, "", toolResponse("legacy-write", "write_file", map[string]any{
			"path": "must-stay-absent.txt", "content": "waiting for approval",
		})))

	mind, ready := startLegacyReportMind(t, legacy, fixture)
	writeHandConfig(t, fixture.handConfig, ready.LegacyURL, fixture.handCredential, fixture.workDir, filepath.Join(root, "legacy-tasks"))
	hand := startTestProcess(t, "phase-d-hand", legacy.hand, fixture.workDir, fixture.home, "--config", fixture.handConfig)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	face := startReportFace(t, legacy, fixture, "phase-d-face")
	conversation := createConversation(t, face)
	subscribe(t, face, "legacy-approval-subscribe", conversation, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: "legacy-build-chat", ConversationID: conversation, Content: buildPrompt})
	awaitAccepted(t, face, "legacy-build-chat", protocol.FaceOperationChat)
	taskApproval := awaitApproval(t, face, "legacy-build-chat", "exec_command")
	resolveApproval(t, face, "legacy-allow-build", taskApproval.ApprovalID)
	requireChatResult(t, awaitResult(t, face, "legacy-build-chat"), buildAnswer)
	db := openReportTestDB(t, fixture.database)
	awaitReportCondition(t, "D5 committed a B2 task report", func() bool { return reportRows(t, db, conversation) == 1 })
	first := requireSingleReport(t, face, conversation)
	if first.SubjectKind != protocol.FaceReportSubjectTask || first.SubjectID != taskApproval.RunID || first.Outcome != protocol.FaceReportOutcomeSucceeded {
		t.Fatalf("D5 task report = %+v", first)
	}
	face.stop(t)

	face = startReportFace(t, legacy, fixture, "phase-d-face")
	subscribe(t, face, "legacy-pending-subscribe", conversation, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: pendingRequest, ConversationID: conversation, Content: waitPrompt})
	awaitAccepted(t, face, pendingRequest, protocol.FaceOperationChat)
	approvalEvent := awaitEvent(t, face, protocol.FaceEventApprovalRequested, func(event protocol.FaceEvent) bool {
		return event.RequestID == pendingRequest
	})
	pending := decodeEventData[protocol.ApprovalRequest](t, approvalEvent)
	if pending.ApprovalID == "" || pending.Tool != "write_file" {
		t.Fatalf("unexpected pending approval: %+v", pending)
	}
	face.stop(t)
	if err := hand.interruptAndWait(); err != nil {
		t.Fatalf("stop D5 Hand: %v\n%s", err, hand.diagnostics())
	}
	mind.forceStop()
	mind, _ = startLegacyReportMind(t, legacy, fixture)
	face = startReportFace(t, legacy, fixture, "phase-d-face")
	old := listProcessReports(t, face, conversation)
	if len(old.Reports) != 2 || !reflect.DeepEqual(old.Reports[0], first) {
		t.Fatalf("D5 reports before migration = %+v", old)
	}
	second := old.Reports[1]
	if second.SubjectKind != protocol.FaceReportSubjectApproval || second.SubjectID != pending.ApprovalID ||
		second.Outcome != protocol.FaceReportOutcomeInterrupted || !second.NeedsAction {
		t.Fatalf("D5 interrupted approval report = %+v", second)
	}
	latest := listD5CompatReportPage(t, face, protocol.FaceReportList{RequestID: "legacy-latest", ConversationID: conversation, Limit: 1})
	if !latest.HasMore || latest.OlderCursor != second.ReportID {
		t.Fatalf("D5 older cursor = %+v", latest)
	}
	earliest := listD5CompatReportPage(t, face, protocol.FaceReportList{
		RequestID: "legacy-earliest", ConversationID: conversation, Before: latest.OlderCursor, Limit: 1,
	})
	if earliest.HasMore || earliest.NewerCursor != first.ReportID {
		t.Fatalf("D5 newer cursor = %+v", earliest)
	}
	face.stop(t)
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop D5 Mind: %v\n%s", err, mind.diagnostics())
	}
	checkSchema := func(wantTables, wantOrigin int) {
		t.Helper()
		var tables, origin int
		if err := db.QueryRow(`SELECT
			(SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name IN ('rule_configs', 'rule_triggers', 'rule_analysis_grants')),
			(SELECT COUNT(*) FROM pragma_table_info('delegations') WHERE name = 'rule_origin')`).Scan(&tables, &origin); err != nil ||
			tables != wantTables || origin != wantOrigin {
			t.Fatalf("migration schema: %d rule tables and %d origin columns, want %d and %d (%v)", tables, origin, wantTables, wantOrigin, err)
		}
	}
	checkSchema(0, 0)
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), mindConfig(), 0600)
	mind, ready = startReportMind(t, current, fixture)
	checkSchema(3, 1)
	face = startReportFace(t, current, fixture, "phase-d-face")
	page := listProcessReports(t, face, conversation)
	if !reflect.DeepEqual(page, old) {
		t.Fatalf("stored D5 history changed after migration: old=%+v new=%+v", old, page)
	}
	for _, query := range []protocol.FaceReportList{
		{RequestID: "migrated-after", ConversationID: conversation, After: earliest.NewerCursor, Limit: 1},
		{RequestID: "migrated-before", ConversationID: conversation, Before: latest.OlderCursor, Limit: 1},
	} {
		page := listD5CompatReportPage(t, face, query)
		want := first
		if query.After != "" {
			want = second
		}
		if len(page.Reports) != 1 || !reflect.DeepEqual(page.Reports[0], want) || page.HasMore {
			t.Fatalf("D5 cursor query %+v after upgrade: %+v", query, page)
		}
	}
	face.stop(t)
	cursor, followConfig := filepath.Join(root, "follow.json"), filepath.Join(root, "follow.toml")
	writeFaceConfig(t, followConfig, ready.FaceURL, fixture.credentials["phase-d-face"], "headless")
	checkFollow := func(reports ...protocol.FaceReport) {
		t.Helper()
		follow := startTestProcess(t, "migration-report-follow", current.face, fixture.workDir, fixture.home,
			"--config", followConfig, "--mode", "report-follow", "--conversation", conversation, "--cursor-file", cursor)
		for _, report := range reports {
			line, err := follow.stdout.next(processWaitTimeout)
			if err != nil {
				t.Fatalf("read followed report: %v\n%s", err, follow.diagnostics())
			}
			var persisted struct {
				protocol.FaceReport
				ConversationID string `json:"conversation_id"`
			}
			if err := json.Unmarshal([]byte(line), &persisted); err != nil || persisted.ReportID != report.ReportID ||
				persisted.ConversationID != conversation || persisted.SubjectID != report.SubjectID || persisted.SubjectKind != report.SubjectKind ||
				persisted.Outcome != report.Outcome || strings.Contains(line, `"evidence"`) {
				t.Fatalf("follow output = %q (%v), expected report %+v", line, err, report)
			}
		}
		awaitReportCondition(t, "report-follow saved the persistent report ID", func() bool {
			raw, err := os.ReadFile(cursor)
			return err == nil && strings.Contains(string(raw), reports[len(reports)-1].ReportID)
		})
		if err := follow.interruptAndWait(); err != nil {
			t.Fatalf("stop report-follow: %v\n%s", err, follow.diagnostics())
		}
		if output := strings.TrimSpace(follow.stdout.String()); len(strings.Split(output, "\n")) != len(reports) {
			t.Fatalf("report-follow repeated a report: %s", output)
		}
	}
	checkFollow(first, second)
	if _, err := os.Stat(filepath.Join(fixture.workDir, "must-stay-absent.txt")); !os.IsNotExist(err) {
		t.Fatalf("unapproved file changed during migration: %v", err)
	}
	if err := mind.interruptAndWait(); err != nil {
		t.Fatalf("stop upgraded Mind: %v\n%s", err, mind.diagnostics())
	}
}

func listD5CompatReportPage(t *testing.T, face *faceClient, query protocol.FaceReportList) protocol.FaceReportListResult {
	t.Helper()
	face.send(t, protocol.TypeFaceReportList, query)
	awaitAccepted(t, face, query.RequestID, protocol.FaceOperationReportList)
	result := awaitResult(t, face, query.RequestID)
	requireSuccessfulResult(t, result, protocol.FaceOperationReportList)
	page, err := protocol.StrictDecode[protocol.FaceReportListResult](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func prepareD5CompatibilityFixture(t *testing.T, root, legacyMind string) processFixture {
	t.Helper()
	home, workDir := prepareManagementRuntime(t, root, true)
	// 只能使用旧版管理入口初始化 SQLite，否则测试开始时就已执行 E 迁移。
	config := filepath.Join(home, ".half-pi", "config.toml")
	writeFile(t, config, strings.Replace(mindConfig(), "hand_grpc_port = 0\n", "", 1), 0600)
	const label = "phase-d-face"
	face := runMindCLI(t, legacyMind, workDir, home, "face", "add", label, "--scopes",
		"face:chat,face:sessions:read,face:sessions:write,face:tasks:read,face:approve", "--format", "json")
	requireCLIExit(t, face, 0)
	faceCredential := faceCredentialFromDTO(decodeCLIResult[management.SecretCredentialDTO](t, face.stdout))
	hand := runMindCLI(t, legacyMind, workDir, home, "hand", "add", handID, "--format", "json")
	requireCLIExit(t, hand, 0)
	handCredential := faceCredentialFromDTO(decodeCLIResult[management.SecretCredentialDTO](t, hand.stdout))
	return processFixture{
		home: home, workDir: workDir, database: filepath.Join(home, ".half-pi", "db", "half-pi.db"),
		handConfig:     filepath.Join(root, "hand.toml"),
		faceConfig:     map[string]string{label: filepath.Join(root, "face.toml")},
		credentials:    map[string]*store.FaceCredential{label: faceCredential},
		handCredential: &handCredential.Credential,
	}
}
