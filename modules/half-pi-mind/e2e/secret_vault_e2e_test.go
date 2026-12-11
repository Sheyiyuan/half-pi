//go:build linux

package e2e

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func TestSecretVaultRealProcessesE2E(t *testing.T) {
	const (
		envSecretVal     = "sk-e2e-env-secret-987654321"
		fileSecretVal    = "-----BEGIN TEST KEY-----\nsecret-file-body-123456\n-----END TEST KEY-----\n"
		confirmSecretVal = "confirm-secret-value-54321"
		otherHandVal     = "other-hand-secret-11111"
		conversationID   = "secret-vault-e2e"
	)

	root := t.TempDir()
	fixture := prepareProcessFixture(t, root)

	// 1. Seed SQLite conversation (yolo mode) and Mind Secret Vault.
	runDir := filepath.Join(fixture.home, ".half-pi", "run")
	db, err := store.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	group, err := db.UpsertGroup(fixture.workDir)
	if err == nil {
		err = db.CreateSessionWithActiveHand(group.ID, conversationID, conversationID, handID)
	}
	if err == nil {
		err = db.SetSessionMode(conversationID, "yolo")
	}
	if err == nil {
		_, err = db.AddHandCredential("other-hand")
	}
	if err != nil {
		_ = db.Close()
		t.Fatalf("prepare conversation: %v", err)
	}
	v, err := vault.NewFromKeyPath(db, vault.DefaultKeyPath(runDir))
	if err != nil {
		_ = db.Close()
		t.Fatalf("init vault: %v", err)
	}
	noConfirm := false
	yesConfirm := true
	seedSecrets := []vault.SetInput{
		{
			Name:           "test_env_secret",
			Kind:           vault.KindEnv,
			Description:    "E2E env secret",
			Value:          []byte(envSecretVal),
			AllowedHands:   []string{handID},
			RequireConfirm: &noConfirm,
		},
		{
			Name:           "test_file_secret",
			Kind:           vault.KindFile,
			Description:    "E2E file secret",
			Value:          []byte(fileSecretVal),
			AllowedHands:   []string{handID},
			RequireConfirm: &noConfirm,
		},
		{
			Name:           "confirm_secret",
			Kind:           vault.KindEnv,
			Description:    "E2E confirm secret",
			Value:          []byte(confirmSecretVal),
			AllowedHands:   []string{handID},
			RequireConfirm: &yesConfirm,
		},
		{
			Name:           "other_hand_secret",
			Kind:           vault.KindEnv,
			Description:    "Restricted to other hand",
			Value:          []byte(otherHandVal),
			AllowedHands:   []string{"other-hand"},
			RequireConfirm: &noConfirm,
		},
	}
	for _, in := range seedSecrets {
		if _, err := v.Set(in); err != nil {
			v.Close()
			_ = db.Close()
			t.Fatalf("seed secret %s: %v", in.Name, err)
		}
	}
	v.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Start mock LLM server driving all Phase 1 acceptance gates.
	var mu sync.Mutex
	toolOutputs := make(map[string]string)
	var sawRuntimeSecrets bool
	var leakedInPrompt bool
	plaintexts := []string{envSecretVal, fileSecretVal, "secret-file-body-123456", confirmSecretVal, otherHandVal}

	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveSecretVaultModel(t, w, r, &mu, toolOutputs, &sawRuntimeSecrets, &leakedInPrompt, plaintexts)
	}))
	t.Cleanup(model.Close)

	cfg := strings.Replace(mindConfig(), "adapter = \"scripted\"\nscript_path = \"fixtures/face-e2e.json\"",
		fmt.Sprintf("adapter = \"openai\"\nbase_url = %q\napi_key = \"secret-vault-e2e-fixture\"", model.URL), 1)
	writeFile(t, filepath.Join(fixture.home, ".half-pi", "config.toml"), cfg, 0600)

	// 3. Build and start Mind, Hand (default auto sandbox -> bwrap if available), and Headless Faces.
	binaries := buildTestBinaries(t, filepath.Join(root, "bin"))
	mind := startTestProcess(t, "vault-mind", binaries.mind, fixture.workDir, fixture.home)
	ready := awaitReady(t, mind, func(value mindReady) bool { return value.Type == "mind.ready" })
	writeHandConfig(t, fixture.handConfig, ready.HandURL, fixture.handCredential, fixture.workDir, filepath.Join(root, "tasks"))
	hand := startTestProcess(t, "vault-hand", binaries.hand, fixture.workDir, fixture.home, "--config", fixture.handConfig)
	awaitReady(t, hand, func(value handReady) bool { return value.Type == "hand.ready" && value.HandID == handID })
	for _, label := range []string{"face-a", "face-c"} {
		writeFaceConfig(t, fixture.faceConfig[label], ready.FaceURL, fixture.credentials[label], "headless")
	}
	face := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-a"], "vault-face")
	approver := startHeadlessFace(t, binaries.face, fixture.workDir, fixture.home, fixture.faceConfig["face-c"], "vault-approver")

	subscribe(t, face, "subscribe-vault-progress", conversationID, nil, protocol.FaceTransientRunProgress)
	subscribe(t, approver, "subscribe-vault-approval", conversationID, []protocol.FaceEventType{protocol.FaceEventApprovalRequested})

	// 4. Trigger chat turn and approve each intentional credential disclosure.
	const requestID = "secret-vault-chat"
	face.send(t, protocol.TypeFaceChat, protocol.FaceChat{
		RequestID:      requestID,
		ConversationID: conversationID,
		Content:        "exercise secret vault",
	})
	awaitAccepted(t, face, requestID, protocol.FaceOperationChat)

	for _, handle := range []string{"test_env_secret", "test_file_secret", "confirm_secret"} {
		pending := awaitApproval(t, approver, requestID, "exec_command")
		if pending.TargetNode != handID || !strings.Contains(pending.Reason, "may disclose") {
			t.Fatalf("unexpected forced approval request for %s: %+v", handle, pending)
		}
		if handle == "confirm_secret" && !strings.Contains(pending.Reason, "vault:confirm_secret") {
			t.Fatalf("approval lacks the configured confirmation reason: %+v", pending)
		}
		for _, value := range plaintexts {
			if strings.Contains(pending.Reason, value) {
				t.Fatalf("approval reason leaked plaintext secret: %q", pending.Reason)
			}
		}
		resolveApproval(t, approver, "allow-"+handle, pending.ApprovalID)
	}

	requireChatResult(t, awaitResult(t, face, requestID), "secret vault e2e completed")

	// 5. Verify streaming progress events were redacted and contained no plaintext.
	var sawRedactedProgress bool
	for _, env := range face.backlog {
		raw := string(env.Payload)
		for _, pt := range plaintexts {
			if strings.Contains(raw, pt) {
				t.Fatalf("streaming face frame (%s) leaked plaintext secret %q: %s", env.Type, pt, raw)
			}
		}
		if strings.Contains(raw, "run.progress") && strings.Contains(raw, "***REDACTED:") {
			sawRedactedProgress = true
		}
	}
	if !sawRedactedProgress {
		t.Logf("note: no ***REDACTED: marker observed in transient progress frames (output may have completed in final result)")
	}

	// 6. Verify model observations: <available_secrets>, env/file injection, redaction, cleanup, and rejections.
	mu.Lock()
	defer mu.Unlock()
	if !sawRuntimeSecrets {
		t.Fatalf("model did not receive <available_secrets> in <runtime_context>")
	}
	if leakedInPrompt {
		t.Fatalf("model request contained plaintext secret!")
	}

	envOut := toolOutputs["vault-env"]
	wantEnvLen := fmt.Sprintf("env_len=%d", len(envSecretVal))
	if !strings.Contains(envOut, wantEnvLen) || !strings.Contains(envOut, "leaked=***REDACTED:test_env_secret***") {
		t.Fatalf("env secret gate failed: %q", envOut)
	}

	fileOut := toolOutputs["vault-file"]
	if !strings.Contains(fileOut, "mode=600") || !strings.Contains(fileOut, "***REDACTED:test_file_secret***") {
		t.Fatalf("file secret gate failed: %q", fileOut)
	}
	pathMatch := regexp.MustCompile(`path=(\S+)`).FindStringSubmatch(fileOut)
	if len(pathMatch) != 2 {
		t.Fatalf("missing secret file path in output: %q", fileOut)
	}
	secretFilePath := pathMatch[1]
	if _, statErr := os.Stat(secretFilePath); !os.IsNotExist(statErr) {
		t.Fatalf("secret file %q still exists after command exit (stat err=%v)", secretFilePath, statErr)
	}
	if _, statErr := os.Stat(filepath.Dir(secretFilePath)); !os.IsNotExist(statErr) {
		t.Fatalf("secret temp dir %q still exists after command exit (stat err=%v)", filepath.Dir(secretFilePath), statErr)
	}

	if ldOut := toolOutputs["vault-ld-preload"]; !strings.Contains(ldOut, "LD_PRELOAD") {
		t.Fatalf("expected LD_PRELOAD rejection, got: %q", ldOut)
	}
	if ttyOut := toolOutputs["vault-tty"]; !strings.Contains(ttyOut, "tty") {
		t.Fatalf("expected tty+secrets rejection, got: %q", ttyOut)
	}
	if handOut := toolOutputs["vault-wrong-hand"]; !strings.Contains(handOut, "other_hand_secret") {
		t.Fatalf("expected allowed_hands mismatch rejection, got: %q", handOut)
	}

	confirmOut := toolOutputs["vault-confirm"]
	wantConfirmLen := fmt.Sprintf("confirm_len=%d", len(confirmSecretVal))
	if !strings.Contains(confirmOut, wantConfirmLen) || !strings.Contains(confirmOut, "val=***REDACTED:confirm_secret***") {
		t.Fatalf("confirm secret gate failed: %q", confirmOut)
	}

	// 7. Stop processes and audit SQLite tables for zero plaintext.
	face.stop(t)
	approver.stop(t)
	_ = hand.interruptAndWait()
	_ = mind.interruptAndWait()
	assertSQLiteZeroPlaintext(t, fixture.database, plaintexts)
}

func serveSecretVaultModel(
	t *testing.T,
	w http.ResponseWriter,
	r *http.Request,
	mu *sync.Mutex,
	toolOutputs map[string]string,
	sawRuntimeSecrets *bool,
	leakedInPrompt *bool,
	plaintexts []string,
) {
	t.Helper()
	var request struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			ToolID  string `json:"tool_call_id"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
		t.Errorf("decode secret vault model request: %v", err)
		http.Error(w, "invalid fixture request", http.StatusBadRequest)
		return
	}

	mu.Lock()
	for _, msg := range request.Messages {
		for _, pt := range plaintexts {
			if strings.Contains(msg.Content, pt) {
				*leakedInPrompt = true
			}
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "<available_secrets ") &&
			strings.Contains(msg.Content, "</available_secrets>") &&
			strings.Contains(msg.Content, `name="test_env_secret"`) &&
			strings.Contains(msg.Content, `name="test_file_secret"`) &&
			strings.Contains(msg.Content, `name="confirm_secret"`) &&
			!strings.Contains(msg.Content, "other_hand_secret") {
			*sawRuntimeSecrets = true
		}
		if msg.Role == "tool" && msg.ToolID != "" {
			toolOutputs[msg.ToolID] = msg.Content
		}
	}
	mu.Unlock()

	call := func(id string, args map[string]any) map[string]any {
		args["hand_id"] = handID
		return pilotCall(t, id, "exec_command", args)
	}

	last := request.Messages[len(request.Messages)-1]
	var message map[string]any
	switch {
	case last.Role == "user":
		message = call("vault-env", map[string]any{
			"command":       `printf 'env_len=%d\n' "${#TEST_SECRET}"; printf 'leaked=%s\n' "$TEST_SECRET"; sleep 0.2`,
			"secrets":       map[string]any{"TEST_SECRET": "vault:test_env_secret"},
			"yield_time_ms": 5000,
		})
	case last.ToolID == "vault-env":
		message = call("vault-file", map[string]any{
			"command":      `mode=$(stat -c '%a' "$KEY_FILE" 2>/dev/null || stat -f '%Lp' "$KEY_FILE"); printf 'mode=%s path=%s\n' "$mode" "$KEY_FILE"; cat "$KEY_FILE"`,
			"secret_files": map[string]any{"KEY_FILE": "vault:test_file_secret"},
		})
	case last.ToolID == "vault-file":
		message = call("vault-ld-preload", map[string]any{
			"command": "echo should-not-run",
			"secrets": map[string]any{"LD_PRELOAD": "vault:test_env_secret"},
		})
	case last.ToolID == "vault-ld-preload":
		message = call("vault-tty", map[string]any{
			"command": "echo should-not-run",
			"tty":     true,
			"secrets": map[string]any{"TEST_SECRET": "vault:test_env_secret"},
		})
	case last.ToolID == "vault-tty":
		message = call("vault-wrong-hand", map[string]any{
			"command": "echo should-not-run",
			"secrets": map[string]any{"OTHER": "vault:other_hand_secret"},
		})
	case last.ToolID == "vault-wrong-hand":
		message = call("vault-confirm", map[string]any{
			"command": `printf 'confirm_len=%d val=%s\n' "${#CONFIRM_VAR}" "$CONFIRM_VAR"`,
			"secrets": map[string]any{"CONFIRM_VAR": "vault:confirm_secret"},
		})
	default:
		message = map[string]any{"role": "assistant", "content": "secret vault e2e completed"}
	}
	key := "message"
	if request.Stream {
		key = "delta"
	}
	response := pilotJSON(t, map[string]any{
		"choices": []any{map[string]any{key: message}},
		"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 25},
	})
	if request.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", response)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(w, response)
}

func assertSQLiteZeroPlaintext(t *testing.T, dbPath string, plaintexts []string) {
	t.Helper()
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()

	tables := []string{
		"messages",
		"remote_runs",
		"remote_run_events",
		"management_audits",
		"approval_audits",
		"tool_display_projections",
	}
	for _, table := range tables {
		rows, err := sqlDB.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		cols, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		rawVals := make([]sql.RawBytes, len(cols))
		ptrs := make([]any, len(cols))
		for i := range rawVals {
			ptrs[i] = &rawVals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			for i, b := range rawVals {
				val := string(b)
				for _, pt := range plaintexts {
					if strings.Contains(val, pt) {
						_ = rows.Close()
						t.Fatalf("SQLite table %s col %s leaked plaintext %q", table, cols[i], pt)
					}
				}
			}
		}
		_ = rows.Close()
	}
}
