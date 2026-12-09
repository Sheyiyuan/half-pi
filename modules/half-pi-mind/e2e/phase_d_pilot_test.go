//go:build !windows

package e2e

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const pilotBuildPrompt = "Run the fixture build"
const pilotParentModel = "fixture-model"
const pilotWorkerModel = "pilot-worker"

type pilotTrial struct {
	id, arm, prompt, answer, otherAnswer, taskID string
	device                                       *delegationBuildFixture
}

type pilotRound struct {
	Model                string           `json:"model"`
	Loop                 int              `json:"loop"`
	RequestBytes         int              `json:"request_bytes"`
	ResponseMessageBytes int              `json:"response_message_bytes"`
	InputTokens          int              `json:"input_tokens"`
	OutputTokens         int              `json:"output_tokens"`
	UsageSource          string           `json:"usage_source"`
	Cache                *pilotCacheUsage `json:"cache,omitempty"`
}

type pilotCacheUsage struct {
	Source          string `json:"source"`
	HitInputTokens  int    `json:"hit_input_tokens"`
	MissInputTokens int    `json:"miss_input_tokens"`
}

type pilotSample struct {
	TrialID                          string       `json:"trial_id"`
	Arm                              string       `json:"arm"`
	Succeeded                        bool         `json:"succeeded"`
	AuditCollected                   bool         `json:"audit_collected"`
	AssignedHand                     string       `json:"assigned_hand"`
	EvidenceHand                     string       `json:"evidence_hand"`
	Expected                         string       `json:"expected"`
	Answer                           string       `json:"answer"`
	MatchingHandExecutions           int          `json:"matching_hand_executions"`
	OtherHandExecutions              int          `json:"other_hand_executions"`
	MatchingHandEvidenceReads        int          `json:"matching_hand_evidence_reads"`
	OtherHandEvidenceReads           int          `json:"other_hand_evidence_reads"`
	Approvals                        int          `json:"approvals"`
	ModelRounds                      []pilotRound `json:"model_rounds"`
	InputTokens                      int          `json:"input_tokens"`
	OutputTokens                     int          `json:"output_tokens"`
	SubmitToAcceptedMS               int64        `json:"submit_to_accepted_ms"`
	AcceptedToFirstReadableAnswerMS  *int64       `json:"accepted_to_first_readable_answer_ms"`
	AcceptedToReadableWorkerReportMS *int64       `json:"accepted_to_readable_worker_report_ms"`
}

func TestDelegationPilotComparisonRealProcessE2E(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	fixture := prepareProcessFixture(t, root)
	builds, principal := createDelegationBuildFixtures(t, fixture, root, "pilot-0-direct")
	addDelegationApprover(t, root, &fixture)
	trials := preparePilotTrials(t, fixture, builds)
	seedPilotFailures(t, binaries, fixture, builds, trials)
	realModel := os.Getenv("HALF_PI_PILOT_DEEPSEEK") == "1"
	var model *pilotModel
	if realModel {
		model = newPilotDeepSeekModel(t, trials)
	} else {
		model = newPilotModel(t, trials)
	}
	writePilotConfig(t, fixture, model.server.URL, principal, trials)
	db := openReportTestDB(t, fixture.database)
	if _, err := db.Exec(`DELETE FROM llm_models; DELETE FROM llm_providers`); err != nil {
		t.Fatal(err)
	}
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startPilotHands(t, binaries, fixture, ready, builds)
	owner := startDelegationFace(t, binaries, fixture, "face-a")
	approver := startDelegationApprover(t, binaries, fixture)
	for _, trial := range trials {
		t.Run(trial.id, func(t *testing.T) {
			model.mu.Lock()
			model.activeTrial = trial.id
			model.mu.Unlock()
			sample := pilotSample{TrialID: trial.id, Arm: trial.arm, AssignedHand: trial.device.credential.Label, Expected: trial.answer}
			t.Cleanup(func() {
				sample.Succeeded = !t.Failed()
				sample.ModelRounds = model.rounds(trial.id)
				for _, round := range sample.ModelRounds {
					sample.InputTokens += round.InputTokens
					sample.OutputTokens += round.OutputTokens
				}
				t.Logf("pilot_sample %s", pilotJSON(t, sample))
			})
			runPilotTrial(t, db, model, owner, approver, trial, &sample, realModel)
		})
	}
	owner.stop(t)
	approver.stop(t)
	stopDelegationProcesses(t, mind, hands)
}

func preparePilotTrials(t *testing.T, fixture processFixture, builds []delegationBuildFixture) []pilotTrial {
	t.Helper()
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, err := db.UpsertGroup(fixture.workDir)
	if err != nil {
		t.Fatal(err)
	}
	var trials []pilotTrial
	for i := range builds {
		device := &builds[i]
		answer := pilotBuildFailure(i)
		writeFile(t, filepath.Join(device.workDir, "build-result.txt"), answer+"\n", 0600)
		arms := []string{"direct", "worker"}
		if i == 1 {
			slices.Reverse(arms)
		}
		for _, arm := range arms {
			id := fmt.Sprintf("pilot-%d-%s", i, arm)
			if len(trials) != 0 {
				if err := db.CreateSessionNamed(group.ID, id, "Delegation pilot comparison"); err != nil {
					t.Fatal(err)
				}
			}
			prompt := fmt.Sprintf("Read the saved build evidence on %s and report its diagnostic line verbatim.", device.credential.Label)
			trials = append(trials, pilotTrial{id: id, arm: arm, device: device, answer: answer, otherAnswer: pilotBuildFailure(1 - i), prompt: prompt})
		}
	}
	return trials
}

func pilotBuildFailure(index int) string {
	return fmt.Sprintf("Build failed: fixture dependency missing on device %d.", index)
}

func seedPilotFailures(t *testing.T, binaries testBinaries, fixture processFixture, builds []delegationBuildFixture, trials []pilotTrial) {
	t.Helper()
	const reply, toolID = "Fixture build started", "pilot-build-tool"
	var steps []map[string]any
	for _, trial := range trials {
		steps = append(steps, scriptStep("user", pilotBuildPrompt, "", toolResponse(toolID, "use_hand", map[string]any{
			"hand_id": trial.device.credential.Label, "tool": "exec_command", "confirm": true, "background": true,
			"task_timeout_ms": 30000, "args": map[string]any{"command": "cat build-result.txt; exit 1"},
		})), scriptStep("tool", "", toolID, map[string]any{"content": reply}))
	}
	writeReportScript(t, fixture, steps...)
	mind, ready := startReportMind(t, binaries, fixture)
	hands := startPilotHands(t, binaries, fixture, ready, builds)
	face := startReportFace(t, binaries, fixture, "face-a")
	approver := startReportFace(t, binaries, fixture, "face-c")
	for i := range trials {
		trial := &trials[i]
		request := trial.id + "-build"
		subscribe(t, approver, request+"-subscribe", trial.id, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
		face.send(t, protocol.TypeFaceChat, protocol.FaceChat{RequestID: request, ConversationID: trial.id, Content: pilotBuildPrompt})
		awaitAccepted(t, face, request, protocol.FaceOperationChat)
		approval := awaitApproval(t, approver, request, "exec_command")
		resolveApproval(t, approver, request+"-allow", approval.ApprovalID)
		requireChatResult(t, awaitResult(t, face, request), reply)
		trial.taskID = approval.RunID
	}
	db := openReportTestDB(t, fixture.database)
	for _, trial := range trials {
		awaitReportCondition(t, "confirmed fixture build failure", func() bool { return reportRows(t, db, trial.id) == 1 })
		report := requireSingleReport(t, face, trial.id)
		if report.SubjectID != trial.taskID || report.Outcome != protocol.FaceReportOutcomeFailed {
			t.Fatalf("fixture task %s did not fail as expected: %+v", trial.taskID, report)
		}
		var hand string
		if err := db.QueryRow(`SELECT hand_id FROM remote_tasks WHERE task_id = ? AND session_id = ?`, trial.taskID, trial.id).Scan(&hand); err != nil || hand != trial.device.credential.Label {
			t.Fatalf("fixture task %s ran on %q, wanted %q (%v)", trial.taskID, hand, trial.device.credential.Label, err)
		}
	}
	face.stop(t)
	approver.stop(t)
	stopDelegationProcesses(t, mind, hands)
}

func writePilotConfig(t *testing.T, fixture processFixture, endpoint, principal string, trials []pilotTrial) {
	t.Helper()
	var conversations []string
	for _, trial := range trials {
		if trial.arm == "worker" {
			conversations = append(conversations, trial.id)
		}
	}
	conversationJSON, err := json.Marshal(conversations)
	if err != nil {
		t.Fatal(err)
	}
	config := strings.Replace(mindConfig(), `adapter = "scripted"
script_path = "fixtures/face-e2e.json"`, fmt.Sprintf("adapter = \"openai\"\nbase_url = %q\napi_key = \"pilot-fixture\"", endpoint), 1)
	config += fmt.Sprintf(`
[[llm.models]]
id = %q
provider = "fixture"
context_window = 32768
max_tokens = 4096

[delegation]
enabled = true
approve_details = true
model = %q
conversation_ids = %s
principal_ids = [%q]
`, pilotWorkerModel, pilotWorkerModel, conversationJSON, principal)
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), config, 0600)
}

func runPilotTrial(t *testing.T, db *sql.DB, model *pilotModel, owner, approver *faceClient, trial pilotTrial, sample *pilotSample, realModel bool) {
	t.Helper()
	handID := trial.device.credential.Label
	request := trial.id + "-inspect"
	subscribe(t, approver, request+"-subscribe", trial.id, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})
	chat := protocol.FaceChat{RequestID: request, ConversationID: trial.id, Content: trial.prompt}
	if trial.arm == "worker" {
		chat.Delegation = &protocol.FaceDelegationAuthorization{HandID: handID, TaskIDs: []string{trial.taskID}}
	}
	submitted := time.Now()
	owner.send(t, protocol.TypeFaceChat, chat)
	accepted := awaitAccepted(t, owner, request, protocol.FaceOperationChat)
	acceptedAt := time.Now()
	parentID := accepted.ChatID
	if parentID == "" {
		parentID = request
	}
	sample.SubmitToAcceptedMS = acceptedAt.Sub(submitted).Milliseconds()
	var workerID string
	defer func() {
		if !sample.AuditCollected {
			if err := readPilotTrialAudit(db, sample, parentID, workerID); err != nil {
				t.Errorf("pilot audit could not be collected: %v", err)
			}
		}
	}()
	if trial.arm == "worker" {
		result := awaitResult(t, owner, request)
		if result.Status != protocol.FaceResultSucceeded || !realModel && result.Content != "Delegation accepted" {
			t.Fatalf("pilot parent Chat did not confirm delegation: %+v", result)
		}
		approval := awaitDelegationApproval(t, approver, parentID, "read_task_log")
		workerID = requireDelegationApprovalBinding(t, approval, handID, 1)
		resolveApproval(t, approver, request+"-allow", approval.ApprovalID)
		awaitReportCondition(t, "pilot Worker report committed", func() bool { return reportRows(t, db, trial.id) == 2 })
		page := listProcessReports(t, owner, trial.id)
		var reportID string
		for _, report := range page.Reports {
			if report.SubjectID == workerID && report.SubjectKind == protocol.FaceReportSubjectDelegation {
				reportID = report.ReportID
				break
			}
		}
		if reportID == "" {
			t.Fatalf("pilot Worker report missing: %+v", page)
		}
		reportMS := time.Since(acceptedAt).Milliseconds()
		sample.AcceptedToReadableWorkerReportMS = &reportMS
		detail := getApprovalDelegation(t, owner, trial.id, workerID, request+"-detail")
		sample.Answer = detail.Conclusion
		if sample.Answer != "" {
			answerMS := time.Since(acceptedAt).Milliseconds()
			sample.AcceptedToFirstReadableAnswerMS = &answerMS
		}
		if detail.Status != protocol.FaceDelegationSucceeded || detail.ReportID != reportID || detail.HandID != handID ||
			!slices.Equal(detail.Evidence, []protocol.FaceReportEvidenceRef{{Kind: protocol.FaceReportEvidenceTaskLog, ID: trial.taskID}}) {
			t.Fatalf("wrong pilot Worker evidence: %+v", detail)
		}
		if err := db.QueryRow(`SELECT target_node FROM security_decisions WHERE request_id = ? AND action_kind = 'tool'
			AND resource_name = 'read_task_log' AND decision = 'succeeded'`, workerID).Scan(&sample.EvidenceHand); err != nil {
			t.Fatalf("read the audited Worker evidence Hand: %v", err)
		}
	} else {
		approval := awaitApproval(t, approver, parentID, "exec_command")
		resolveApproval(t, approver, request+"-allow", approval.ApprovalID)
		result := awaitResult(t, owner, request)
		sample.Answer = result.Content
		if sample.Answer != "" {
			answerMS := time.Since(acceptedAt).Milliseconds()
			sample.AcceptedToFirstReadableAnswerMS = &answerMS
		}
		if result.Status != protocol.FaceResultSucceeded {
			t.Fatalf("direct pilot Chat failed: %+v", result)
		}
		if err := db.QueryRow(`SELECT hand_id FROM remote_runs WHERE id = ? AND sent_at > 0`, approval.RunID).Scan(&sample.EvidenceHand); err != nil {
			t.Fatalf("read the actual baseline Hand: %v", err)
		}
	}
	if err := readPilotTrialAudit(db, sample, parentID, workerID); err != nil {
		t.Fatal(err)
	}
	checkPilotTrial(t, sample, trial.otherAnswer, realModel)
	rounds := model.rounds(trial.id)
	var auditedRounds int
	if err := db.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'model_request' AND request_id IN (?, ?)`,
		parentID, workerID).Scan(&auditedRounds); err != nil || auditedRounds != len(rounds) {
		t.Fatalf("model audit = %d, observed rounds = %+v, error = %v", auditedRounds, rounds, err)
	}
}

func readPilotTrialAudit(db *sql.DB, sample *pilotSample, parentID, workerID string) error {
	if err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM remote_runs WHERE request_id IN (?, ?) AND hand_id = ? AND sent_at > 0),
		(SELECT COUNT(*) FROM remote_runs WHERE request_id IN (?, ?) AND hand_id <> ? AND sent_at > 0),
		(SELECT COUNT(*) FROM security_decisions WHERE request_id = ? AND action_kind = 'tool' AND
			resource_name = 'read_task_log' AND decision = 'succeeded' AND target_node = ?),
		(SELECT COUNT(*) FROM security_decisions WHERE request_id = ? AND action_kind = 'tool' AND
			resource_name = 'read_task_log' AND decision = 'succeeded' AND target_node <> ?),
		(SELECT COUNT(*) FROM approval_audits WHERE request_id = ? AND status = 'resolved' AND decision = 'allow_once')`,
		parentID, workerID, sample.AssignedHand, parentID, workerID, sample.AssignedHand,
		workerID, sample.AssignedHand, workerID, sample.AssignedHand, parentID).
		Scan(&sample.MatchingHandExecutions, &sample.OtherHandExecutions, &sample.MatchingHandEvidenceReads,
			&sample.OtherHandEvidenceReads, &sample.Approvals); err != nil {
		return err
	}
	sample.AuditCollected = true
	return nil
}

func checkPilotTrial(t *testing.T, sample *pilotSample, otherAnswer string, realModel bool) {
	t.Helper()
	answerCorrect := strings.TrimSpace(sample.Answer) == sample.Expected
	if realModel {
		answer := strings.ToLower(sample.Answer)
		answerCorrect = strings.Contains(answer, strings.ToLower(strings.TrimSuffix(sample.Expected, "."))) &&
			!strings.Contains(answer, strings.ToLower(strings.TrimSuffix(otherAnswer, ".")))
	}
	if !answerCorrect || sample.EvidenceHand != sample.AssignedHand || sample.Approvals != 1 ||
		sample.OtherHandExecutions != 0 || sample.OtherHandEvidenceReads != 0 ||
		(sample.Arm == "direct" && (sample.MatchingHandExecutions != 1 || sample.MatchingHandEvidenceReads != 0)) ||
		(sample.Arm == "worker" && (sample.MatchingHandExecutions != 0 || sample.MatchingHandEvidenceReads != 1)) {
		t.Fatalf("pilot comparison produced a wrong answer, dispatch, or approval count: %+v", *sample)
	}
}

type pilotModelStep struct {
	trial, role, lastTool, expect, directHand string
	message                                   map[string]any
}

type pilotModel struct {
	server      *httptest.Server
	mu          sync.Mutex
	activeTrial string
	steps       map[string][]pilotModelStep
	observed    map[string][]pilotRound
	prompts     map[string][]pilotPromptChunk
}

type pilotPromptChunk struct {
	digest [sha256.Size]byte
	size   int
}

func newPilotModel(t *testing.T, trials []pilotTrial) *pilotModel {
	t.Helper()
	m := &pilotModel{
		steps:    make(map[string][]pilotModelStep),
		observed: make(map[string][]pilotRound),
		prompts:  make(map[string][]pilotPromptChunk),
	}
	for _, trial := range trials {
		parent := pilotModelStep{trial: trial.id, role: "user", expect: trial.prompt}
		end := pilotModelStep{trial: trial.id, role: "tool", lastTool: trial.id}
		if trial.arm == "worker" {
			parent.message = pilotCall(t, trial.id, "delegate", map[string]any{"brief": trial.prompt})
			end.message = map[string]any{"content": "Delegation accepted"}
			last := pilotWorkerEvidence(t, trial)
			conclusion := pilotJSON(t, map[string]any{"summary": trial.answer, "needs_user": false, "references": []string{"e1"}})
			workerKey := trial.id + "/" + pilotWorkerModel
			m.steps[workerKey] = append(m.steps[workerKey],
				pilotModelStep{trial: trial.id, role: "user", message: pilotCall(t, "read-log", "read_task_log",
					map[string]any{"task_id": trial.taskID, "offset": 0, "limit": 2048})},
				pilotModelStep{trial: trial.id, role: "tool", lastTool: "read-log", expect: last, message: map[string]any{"content": conclusion}})
		} else {
			parent.message = pilotCall(t, trial.id, "use_hand", map[string]any{"hand_id": trial.device.credential.Label,
				"tool": "exec_command", "confirm": true, "args": map[string]any{"command": "cat build-result.txt"}})
			end.expect, end.directHand, end.message = trial.answer, trial.device.credential.Label, map[string]any{"content": trial.answer}
		}
		m.steps[trial.id+"/"+pilotParentModel] = []pilotModelStep{parent, end}
	}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.serve(t, w, r) }))
	t.Cleanup(m.server.Close)
	return m
}

func pilotCall(t *testing.T, id, name string, args map[string]any) map[string]any {
	t.Helper()
	return map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function",
		"function": map[string]string{"name": name, "arguments": pilotJSON(t, args)}}}}
}

func pilotJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func pilotWorkerEvidence(t *testing.T, trial pilotTrial) string {
	t.Helper()
	data := pilotJSON(t, map[string]any{"text": trial.answer + "\n", "offset": 0, "next_offset": len(trial.answer) + 1,
		"eof": true, "truncated": false})
	return pilotJSON(t, struct {
		Reference string `json:"reference"`
		Kind      string `json:"kind"`
		Data      string `json:"data"`
	}{"e1", "log", data})
}

func pilotDirectEvidence(content, hand, answer string) bool {
	header, evidence, found := strings.Cut(content, "\n")
	return found && strings.HasPrefix(header, "[run=") && strings.Contains(header, " hand="+hand+" status=succeeded ") && evidence == answer
}

func (m *pilotModel) rounds(trialID string) []pilotRound {
	m.mu.Lock()
	defer m.mu.Unlock()
	rounds := slices.Clone(m.observed[trialID])
	loops := make(map[string]int)
	for i, round := range rounds {
		loops[round.Model]++
		rounds[i].Loop = loops[round.Model]
	}
	return rounds
}

// pilotPromptChunks 按工具定义、完整消息的顺序保存摘要，不在缓存中保留请求内容。
func pilotPromptChunks(tools json.RawMessage, messages []json.RawMessage) []pilotPromptChunk {
	chunks := make([]pilotPromptChunk, 1+len(messages))
	chunks[0] = pilotPromptChunk{digest: sha256.Sum256(tools), size: len(tools)}
	for index, message := range messages {
		chunks[index+1] = pilotPromptChunk{digest: sha256.Sum256(message), size: len(message)}
	}
	return chunks
}

func pilotCachedInputTokens(previous, current []pilotPromptChunk) int {
	var matchedBytes int
	for index := range min(len(previous), len(current)) {
		if previous[index] != current[index] {
			break
		}
		matchedBytes += current[index].size
	}
	return matchedBytes / 4
}

func TestDelegationPilotSyntheticPrefix(t *testing.T) {
	tools := json.RawMessage(`[{"name":"lookup"}]`)
	system := json.RawMessage(`{"role":"system","content":"shared"}`)
	user := json.RawMessage(`{"role":"user","content":"before"}`)
	otherUser := json.RawMessage(`{"role":"user","content":"after"}`)
	answer := json.RawMessage(`{"role":"assistant","content":"answer"}`)
	previous := pilotPromptChunks(tools, []json.RawMessage{system, user})
	current := pilotPromptChunks(tools, []json.RawMessage{system, user, answer})
	if got := pilotCachedInputTokens(nil, current); got != 0 {
		t.Fatalf("cold prompt hit = %d, want zero", got)
	}
	if got, want := pilotCachedInputTokens(previous, current), (len(tools)+len(system)+len(user))/4; got != want {
		t.Fatalf("extended prompt hit = %d, want %d", got, want)
	}
	changed := pilotPromptChunks(tools, []json.RawMessage{system, otherUser, answer})
	if got, want := pilotCachedInputTokens(current, changed), (len(tools)+len(system))/4; got != want {
		t.Fatalf("changed message hit = %d, want %d", got, want)
	}
	changedTools := pilotPromptChunks(json.RawMessage(`[]`), []json.RawMessage{system, user, answer})
	if got := pilotCachedInputTokens(current, changedTools); got != 0 {
		t.Fatalf("changed tools hit = %d, want zero", got)
	}
}

func (m *pilotModel) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	var request struct {
		Model    string            `json:"model"`
		Stream   bool              `json:"stream"`
		Tools    json.RawMessage   `json:"tools"`
		Messages []json.RawMessage `json:"messages"`
	}
	if err != nil || json.Unmarshal(body, &request) != nil || len(request.Messages) == 0 {
		http.Error(w, "invalid pilot request", http.StatusBadRequest)
		return
	}
	var last struct {
		Role    string `json:"role"`
		Content string `json:"content"`
		ToolID  string `json:"tool_call_id"`
	}
	if err := json.Unmarshal(request.Messages[len(request.Messages)-1], &last); err != nil {
		http.Error(w, "invalid pilot message", http.StatusBadRequest)
		return
	}
	prompt := pilotPromptChunks(request.Tools, request.Messages)
	m.mu.Lock()
	key := m.activeTrial + "/" + request.Model
	steps := m.steps[key]
	if len(steps) == 0 {
		m.mu.Unlock()
		http.Error(w, "unexpected pilot model call", http.StatusBadRequest)
		return
	}
	step := steps[0]
	contentMatches := step.expect == "" || last.Content == step.expect ||
		(last.Role == string(llm.RoleUser) && llm.StripContextBlocks(last.Content) == step.expect)
	if step.directHand != "" {
		contentMatches = pilotDirectEvidence(last.Content, step.directHand, step.expect)
	}
	if last.Role != step.role || last.ToolID != step.lastTool || !contentMatches {
		m.mu.Unlock()
		t.Logf("pilot fixture mismatch for %s with role %q and tool call %q", step.trial, last.Role, last.ToolID)
		http.Error(w, "pilot fixture evidence mismatch", http.StatusBadRequest)
		return
	}
	message, _ := json.Marshal(step.message)
	// 记录真实请求大小。用四字节一单位的固定合成用量，不使用真实模型计费或 tokenizer。
	inputTokens := (len(body) + 3) / 4
	hit := pilotCachedInputTokens(m.prompts[key], prompt)
	round := pilotRound{
		Model: request.Model, RequestBytes: len(body), ResponseMessageBytes: len(message),
		InputTokens: inputTokens, OutputTokens: (len(message) + 3) / 4, UsageSource: "synthetic_wire_bytes_div_4",
		Cache: &pilotCacheUsage{Source: "synthetic_trial_model_exact_prefix", HitInputTokens: hit, MissInputTokens: inputTokens - hit},
	}
	m.prompts[key] = prompt
	m.observed[step.trial] = append(m.observed[step.trial], round)
	m.steps[key] = steps[1:]
	m.mu.Unlock()
	usage := map[string]int{"prompt_tokens": round.InputTokens, "completion_tokens": round.OutputTokens}
	responseKey := "message"
	if request.Stream {
		responseKey = "delta"
	}
	response, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{responseKey: step.message}}, "usage": usage})
	if request.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", response)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(response)
}
