package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func TestCLISecretLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Unsetenv(vault.MasterKeyEnv); err != nil {
		t.Fatal(err)
	}

	const secretValue = "ghp_cli_secret_value_abcdef123456"
	const wrongValue = "ghp_cli_wrong_candidate_999999"

	var out, logs bytes.Buffer

	// 1. secret set (reads from stdin, never via CLI flag).
	err := runSecretCLIWithInput(
		[]string{"set", "github_token", "--kind", "env", "--desc", "GitHub CLI token", "--hands", "hand-a,hand-b", "--confirm=false", "--format", "json"},
		&out,
		strings.NewReader(secretValue),
		&logs,
		false,
	)
	if err != nil {
		t.Fatalf("secret set: %v", err)
	}
	if strings.Contains(out.String(), secretValue) || strings.Contains(logs.String(), secretValue) {
		t.Fatalf("secret set leaked value: out=%q logs=%q", out.String(), logs.String())
	}
	var setResp struct {
		OK     bool             `json:"ok"`
		Result vault.SecretMeta `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &setResp); err != nil {
		t.Fatalf("decode set JSON: %v: %s", err, out.String())
	}
	if !setResp.OK || setResp.Result.Name != "github_token" || setResp.Result.Version != 1 || setResp.Result.RequireConfirm || len(setResp.Result.AllowedHands) != 2 {
		t.Fatalf("setResp = %+v", setResp)
	}

	// 2. secret list (table & json via top-level run).
	out.Reset()
	if err := run([]string{"secret", "list"}, &out, &logs); err != nil {
		t.Fatalf("secret list table: %v", err)
	}
	if !strings.Contains(out.String(), "github_token") || strings.Contains(out.String(), secretValue) {
		t.Fatalf("secret list table = %q", out.String())
	}

	out.Reset()
	if err := run([]string{"secret", "list", "--format", "json"}, &out, &logs); err != nil {
		t.Fatalf("secret list json: %v", err)
	}
	if strings.Contains(out.String(), secretValue) {
		t.Fatalf("secret list json leaked value: %s", out.String())
	}

	// 3. secret verify (matched & unmatched).
	out.Reset()
	err = runSecretCLIWithInput(
		[]string{"verify", "github_token"},
		&out,
		strings.NewReader(secretValue),
		&logs,
		false,
	)
	if err != nil {
		t.Fatalf("secret verify match: %v", err)
	}
	if strings.TrimSpace(out.String()) != "matched" {
		t.Fatalf("verify match output = %q", out.String())
	}

	out.Reset()
	err = runSecretCLIWithInput(
		[]string{"verify", "github_token", "--format", "json"},
		&out,
		strings.NewReader(wrongValue),
		&logs,
		false,
	)
	if err != nil {
		t.Fatalf("secret verify mismatch: %v", err)
	}
	var verifyResp struct {
		OK     bool                          `json:"ok"`
		Result management.SecretVerifyResult `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &verifyResp); err != nil {
		t.Fatalf("decode verify JSON: %v", err)
	}
	if !verifyResp.OK || verifyResp.Result.Matched {
		t.Fatalf("verifyResp = %+v", verifyResp)
	}

	// 4. secret remove without --yes outside TTY must fail with usage (exit 2).
	out.Reset()
	err = runSecretCLIWithInput(
		[]string{"remove", "github_token"},
		&out,
		strings.NewReader(""),
		&logs,
		false,
	)
	var cliErr *cliError
	if !errors.As(err, &cliErr) || cliErr.exit != 2 {
		t.Fatalf("remove without --yes error = %#v", err)
	}

	// 5. secret remove --yes.
	out.Reset()
	err = runSecretCLIWithInput(
		[]string{"remove", "github_token", "--yes"},
		&out,
		strings.NewReader(""),
		&logs,
		false,
	)
	if err != nil {
		t.Fatalf("secret remove --yes: %v", err)
	}
	if !strings.Contains(out.String(), `secret "github_token" removed`) {
		t.Fatalf("remove output = %q", out.String())
	}

	// 6. Verify management_audits in SQLite contains zero plaintext.
	dbPath := filepath.Join(home, ".half-pi", "db", "half-pi.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	rows, err := rawDB.Query(`SELECT operation, target_label, status, code, message FROM management_audits`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	auditCount := 0
	for rows.Next() {
		var op, label, status, code, msg string
		if err := rows.Scan(&op, &label, &status, &code, &msg); err != nil {
			t.Fatal(err)
		}
		auditCount++
		joined := op + "|" + label + "|" + status + "|" + code + "|" + msg
		if strings.Contains(joined, secretValue) || strings.Contains(joined, wrongValue) {
			t.Fatalf("SQLite management_audits leaked secret: %s", joined)
		}
	}
	if auditCount < 4 {
		t.Fatalf("expected at least 4 audit rows (set, verify x2, remove), got %d", auditCount)
	}
}

func TestCLISecretFailClosedInvalidKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(vault.MasterKeyEnv, "invalid-vault-key")

	var out, logs bytes.Buffer
	// 非密钥命令不受主密钥损坏影响。
	if err := run([]string{"hand", "list", "--format", "json"}, &out, &logs); err != nil {
		t.Fatalf("hand list should succeed even with invalid vault key: %v", err)
	}

	// 密钥命令必须 fail closed。
	out.Reset()
	err := run([]string{"secret", "list"}, &out, &logs)
	var cliErr *cliError
	if !errors.As(err, &cliErr) || cliErr.code != "vault_unavailable" {
		t.Fatalf("expected vault_unavailable, got %#v", err)
	}
}
