package store

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVaultSecretAuditedCRUDAndRollback(t *testing.T) {
	db := managementAuditTestStore(t)

	// 重复迁移必须幂等。
	if err := db.migrate(); err != nil {
		t.Fatalf("second migrate failed: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	rec1 := VaultSecretRecord{
		ID:             "sec_0123456789abcdef0123456789abcdef",
		Name:           "github_token",
		Description:    "GitHub API token",
		Kind:           "env",
		Ciphertext:     []byte("cipher-v1"),
		Nonce:          []byte("123456789012"),
		VerifySalt:     []byte("0123456789abcdef"),
		VerifyHash:     bytes.Repeat([]byte{0xab}, 32),
		Version:        1,
		AllowedHands:   []string{"hand-a", "hand-b"},
		AllowedHosts:   []string{"api.github.com"},
		RequireConfirm: true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	audit1 := ManagementAudit{
		RequestID:  "req-vault-set-1",
		Source:     "offline_cli",
		Actor:      "uid:test",
		Operation:  "secret.set",
		TargetType: "secret",
		CreatedAt:  now,
	}

	saved1, err := db.UpsertVaultSecretAudited(rec1, audit1)
	if err != nil {
		t.Fatalf("UpsertVaultSecretAudited v1: %v", err)
	}
	if saved1.Version != 1 || !saved1.RequireConfirm || len(saved1.AllowedHands) != 2 {
		t.Fatalf("saved1 = %+v", saved1)
	}

	// 校验审计写入且不含密文或敏感内容。
	var status, targetID, targetLabel, message string
	if err := db.db.QueryRow(
		`SELECT status, target_id, target_label, message FROM management_audits WHERE request_id = ?`,
		audit1.RequestID,
	).Scan(&status, &targetID, &targetLabel, &message); err != nil {
		t.Fatalf("query audit1: %v", err)
	}
	if status != "succeeded" || targetID != rec1.ID || targetLabel != rec1.Name {
		t.Fatalf("audit1 = (%q, %q, %q)", status, targetID, targetLabel)
	}
	if strings.Contains(message, "cipher-v1") {
		t.Fatalf("audit1 leaked ciphertext: %q", message)
	}

	// 版本冲突必须拒绝。
	badVer := rec1
	badVer.Version = 3
	if _, err := db.UpsertVaultSecretAudited(badVer, audit1); !errors.Is(err, ErrVaultSecretConflict) {
		t.Fatalf("expected ErrVaultSecretConflict for version jump, got %v", err)
	}

	// 标识冲突必须拒绝。
	badID := rec1
	badID.ID = "sec_ffffffffffffffffffffffffffffffff"
	badID.Version = 2
	if _, err := db.UpsertVaultSecretAudited(badID, audit1); !errors.Is(err, ErrVaultSecretConflict) {
		t.Fatalf("expected ErrVaultSecretConflict for ID mismatch, got %v", err)
	}

	// 正常更新 v2，保留 created_at。
	rec2 := rec1
	rec2.Version = 2
	rec2.Ciphertext = []byte("cipher-v2")
	rec2.RequireConfirm = false
	rec2.UpdatedAt = now.Add(time.Minute)
	audit2 := audit1
	audit2.RequestID = "req-vault-set-2"
	saved2, err := db.UpsertVaultSecretAudited(rec2, audit2)
	if err != nil {
		t.Fatalf("UpsertVaultSecretAudited v2: %v", err)
	}
	if saved2.Version != 2 || saved2.RequireConfirm || !saved2.CreatedAt.Equal(saved1.CreatedAt) {
		t.Fatalf("saved2 = %+v (created1=%v)", saved2, saved1.CreatedAt)
	}

	// Get 与 List。
	got, err := db.GetVaultSecretByName("github_token")
	if err != nil {
		t.Fatalf("GetVaultSecretByName: %v", err)
	}
	if !bytes.Equal(got.Ciphertext, []byte("cipher-v2")) || got.Version != 2 {
		t.Fatalf("got = %+v", got)
	}
	if _, err := db.GetVaultSecretByName("missing"); !errors.Is(err, ErrVaultSecretNotFound) {
		t.Fatalf("missing secret err = %v", err)
	}

	// 审计校验失败必须回滚写入。
	badAudit := ManagementAudit{Source: "offline_cli", Actor: "uid:test", Operation: "secret.set", TargetType: "secret", CreatedAt: now}
	recOther := rec1
	recOther.ID = "sec_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	recOther.Name = "alpha_key"
	if _, err := db.UpsertVaultSecretAudited(recOther, badAudit); err == nil {
		t.Fatal("expected error for invalid audit")
	}
	if _, err := db.GetVaultSecretByName("alpha_key"); !errors.Is(err, ErrVaultSecretNotFound) {
		t.Fatalf("rolled back secret still exists: %v", err)
	}

	// 再插入一条验证按名称排序。
	auditOther := audit1
	auditOther.RequestID = "req-vault-set-alpha"
	if _, err := db.UpsertVaultSecretAudited(recOther, auditOther); err != nil {
		t.Fatalf("insert alpha_key: %v", err)
	}
	list, err := db.ListVaultSecrets()
	if err != nil {
		t.Fatalf("ListVaultSecrets: %v", err)
	}
	if len(list) != 2 || list[0].Name != "alpha_key" || list[1].Name != "github_token" {
		t.Fatalf("list = %+v", list)
	}

	// 删除失败回滚测试。
	if _, err := db.DeleteVaultSecretAudited("alpha_key", badAudit); err == nil {
		t.Fatal("expected error for invalid delete audit")
	}
	if _, err := db.GetVaultSecretByName("alpha_key"); err != nil {
		t.Fatalf("alpha_key should still exist after rollback: %v", err)
	}

	// 正常删除。
	delAudit := ManagementAudit{
		RequestID:  "req-vault-del-alpha",
		Source:     "offline_cli",
		Actor:      "uid:test",
		Operation:  "secret.remove",
		TargetType: "secret",
		CreatedAt:  now,
	}
	deleted, err := db.DeleteVaultSecretAudited("alpha_key", delAudit)
	if err != nil {
		t.Fatalf("DeleteVaultSecretAudited: %v", err)
	}
	if deleted.ID != recOther.ID || deleted.Name != "alpha_key" {
		t.Fatalf("deleted = %+v", deleted)
	}
	if _, err := db.DeleteVaultSecretAudited("alpha_key", delAudit); !errors.Is(err, ErrVaultSecretNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
}
