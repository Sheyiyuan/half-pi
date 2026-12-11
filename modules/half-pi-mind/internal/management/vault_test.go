package management

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func newManagementVaultService(t *testing.T) (*Service, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "mgmt-vault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.AddHandCredential("hand-1"); err != nil {
		t.Fatal(err)
	}

	key := make([]byte, vault.MasterKeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(db, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)

	svc := New(db, nil, Runtime{Mode: "test"})
	svc.SetVault(v)
	return svc, dbPath
}

func assertNoSecretInAudits(t *testing.T, dbPath string, forbidden ...string) int {
	t.Helper()
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	rows, err := rawDB.Query(`SELECT operation, target_type, target_id, target_label, status, code, message FROM management_audits`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var op, targetType, targetID, targetLabel, status, code, message string
		if err := rows.Scan(&op, &targetType, &targetID, &targetLabel, &status, &code, &message); err != nil {
			t.Fatal(err)
		}
		count++
		combined := op + "|" + targetType + "|" + targetID + "|" + targetLabel + "|" + status + "|" + code + "|" + message
		for _, secret := range forbidden {
			if secret != "" && strings.Contains(combined, secret) {
				t.Fatalf("audit row leaked secret %q: %s", secret, combined)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestManagementVaultLifecycleAndSecretFreeAudits(t *testing.T) {
	svc, dbPath := newManagementVaultService(t)
	meta := RequestMeta{RequestID: "req-1", Source: SourceOfflineCLI, Actor: "uid:tester"}

	secretVal := "tok_live_998877665544332211"
	saved, err := svc.SetSecret(meta, SecretSetParams{
		Name:         "api_token",
		Description:  "Internal API token",
		Value:        []byte(secretVal),
		AllowedHands: []string{"hand-1"},
	})
	if err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	if saved.Name != "api_token" || saved.Kind != vault.KindEnv || saved.Version != 1 || !saved.RequireConfirm {
		t.Fatalf("saved = %+v", saved)
	}

	list, err := svc.ListSecrets(meta)
	if err != nil {
		t.Fatalf("ListSecrets: %v", err)
	}
	if len(list) != 1 || list[0].Name != "api_token" {
		t.Fatalf("list = %+v", list)
	}

	meta.RequestID = "req-2"
	okRes, err := svc.VerifySecret(meta, "api_token", []byte(secretVal))
	if err != nil {
		t.Fatalf("VerifySecret match: %v", err)
	}
	if !okRes.Matched {
		t.Fatal("expected matched=true")
	}

	wrongVal := "wrong_candidate_secret_xyz"
	meta.RequestID = "req-3"
	badRes, err := svc.VerifySecret(meta, "api_token", []byte(wrongVal))
	if err != nil {
		t.Fatalf("VerifySecret mismatch: %v", err)
	}
	if badRes.Matched {
		t.Fatal("expected matched=false")
	}

	meta.RequestID = "req-4"
	removed, err := svc.RemoveSecret(meta, "api_token")
	if err != nil {
		t.Fatalf("RemoveSecret: %v", err)
	}
	if removed.ID != saved.ID || removed.Name != "api_token" {
		t.Fatalf("removed = %+v", removed)
	}

	// 删除后再核验应返回 not_found 并写入失败审计。
	meta.RequestID = "req-5"
	_, err = svc.VerifySecret(meta, "api_token", []byte(secretVal))
	var mgmtErr *Error
	if !errors.As(err, &mgmtErr) || mgmtErr.Code != "not_found" {
		t.Fatalf("expected not_found, got %#v", err)
	}

	auditCount := assertNoSecretInAudits(t, dbPath, secretVal, wrongVal)
	if auditCount != 5 {
		t.Fatalf("audit count = %d, want 5", auditCount)
	}
}

func TestManagementVaultFailClosedWhenUnavailable(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mgmt-novault.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	svc := New(db, nil, Runtime{Mode: "test"})
	svc.SetVaultError(errors.New("corrupted master key"))

	meta := RequestMeta{RequestID: "req-fail", Source: SourceOfflineCLI, Actor: "uid:tester"}
	_, err = svc.SetSecret(meta, SecretSetParams{Name: "api_token", Value: []byte("secret-should-not-leak")})
	var mgmtErr *Error
	if !errors.As(err, &mgmtErr) || mgmtErr.Code != "vault_unavailable" {
		t.Fatalf("expected vault_unavailable, got %#v", err)
	}
	if _, err := svc.ListSecrets(meta); !errors.As(err, &mgmtErr) || mgmtErr.Code != "vault_unavailable" {
		t.Fatalf("ListSecrets expected vault_unavailable, got %#v", err)
	}
	assertNoSecretInAudits(t, dbPath, "secret-should-not-leak")
}
