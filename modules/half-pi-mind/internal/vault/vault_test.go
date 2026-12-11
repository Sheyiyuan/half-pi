package vault

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func newTestKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, MasterKeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func newTestVault(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	db, err := store.New(filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	svc, err := New(db, newTestKey(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc, db
}

func TestEncryptDecryptRoundTripAndTamperDetection(t *testing.T) {
	key := newTestKey(t)
	plaintext := []byte("ghp_super_secret_token_1234567890")
	id := "sec_0123456789abcdef0123456789abcdef"
	name := "github_token"

	ct1, nonce1, err := Encrypt(key, plaintext, id, name, 1)
	if err != nil {
		t.Fatalf("Encrypt 1: %v", err)
	}
	ct2, nonce2, err := Encrypt(key, plaintext, id, name, 1)
	if err != nil {
		t.Fatalf("Encrypt 2: %v", err)
	}
	if bytes.Equal(nonce1, nonce2) || bytes.Equal(ct1, ct2) {
		t.Fatal("Encrypt reused nonce or produced identical ciphertext")
	}

	decrypted, err := Decrypt(key, ct1, nonce1, id, name, 1)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("decrypted mismatch: got %q", decrypted)
	}

	// 篡改密文必须失败关闭。
	tampered := append([]byte(nil), ct1...)
	tampered[0] ^= 0xff
	if _, err := Decrypt(key, tampered, nonce1, id, name, 1); err == nil {
		t.Fatal("tampered ciphertext was accepted")
	}

	// 篡改 Nonce 必须失败关闭。
	badNonce := append([]byte(nil), nonce1...)
	badNonce[0] ^= 0x01
	if _, err := Decrypt(key, ct1, badNonce, id, name, 1); err == nil {
		t.Fatal("tampered nonce was accepted")
	}

	// AAD 任一字段不匹配必须失败关闭（防跨行/跨版本替换）。
	if _, err := Decrypt(key, ct1, nonce1, "sec_other", name, 1); err == nil {
		t.Fatal("wrong AAD id was accepted")
	}
	if _, err := Decrypt(key, ct1, nonce1, id, "other_name", 1); err == nil {
		t.Fatal("wrong AAD name was accepted")
	}
	if _, err := Decrypt(key, ct1, nonce1, id, name, 2); err == nil {
		t.Fatal("wrong AAD version was accepted")
	}

	// 错误主密钥必须失败关闭。
	if _, err := Decrypt(newTestKey(t), ct1, nonce1, id, name, 1); err == nil {
		t.Fatal("wrong master key was accepted")
	}
}

func TestHashForVerifyAndVerifySecret(t *testing.T) {
	secret := []byte("super-secret-value")
	salt1, hash1, err := HashForVerify(secret)
	if err != nil {
		t.Fatalf("HashForVerify 1: %v", err)
	}
	salt2, hash2, err := HashForVerify(secret)
	if err != nil {
		t.Fatalf("HashForVerify 2: %v", err)
	}
	if bytes.Equal(salt1, salt2) || bytes.Equal(hash1, hash2) {
		t.Fatal("HashForVerify reused salt")
	}
	if !VerifySecret(secret, salt1, hash1) {
		t.Fatal("VerifySecret rejected matching secret")
	}
	if VerifySecret([]byte("wrong-secret"), salt1, hash1) {
		t.Fatal("VerifySecret accepted wrong secret")
	}
	if VerifySecret(secret, []byte("short"), hash1) {
		t.Fatal("VerifySecret accepted short salt")
	}
	if VerifySecret(secret, salt1, []byte("short")) {
		t.Fatal("VerifySecret accepted short hash")
	}
}

func TestLoadOrCreateMasterKeyEnvAndFile(t *testing.T) {
	keyBytes := newTestKey(t)

	// 1. 环境变量 64-char hex 优先于文件。
	t.Setenv(MasterKeyEnv, hex.EncodeToString(keyBytes))
	got, err := loadMasterKey(filepath.Join(t.TempDir(), "should-not-create.key"), true)
	if err != nil {
		t.Fatalf("LoadOrCreateMasterKey hex env: %v", err)
	}
	if !bytes.Equal(got, keyBytes) {
		t.Fatal("hex env key mismatch")
	}

	// 2. 环境变量 Base64。
	t.Setenv(MasterKeyEnv, base64.StdEncoding.EncodeToString(keyBytes))
	got, err = loadMasterKey("", true)
	if err != nil {
		t.Fatalf("LoadOrCreateMasterKey base64 env: %v", err)
	}
	if !bytes.Equal(got, keyBytes) {
		t.Fatal("base64 env key mismatch")
	}

	// 3. 环境变量设置但非法时严格 fail closed，不降级到文件。
	keyPath := filepath.Join(t.TempDir(), "vault.key")
	t.Setenv(MasterKeyEnv, "not-a-valid-key")
	if _, err := loadMasterKey(keyPath, true); err == nil {
		t.Fatal("invalid env key was accepted")
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("invalid env key created key file: %v", err)
	}

	// 4. 取消环境变量后，自动生成 32 字节 0600 密钥文件并可重复读取。
	if err := os.Unsetenv(MasterKeyEnv); err != nil {
		t.Fatal(err)
	}
	created, err := loadMasterKey(keyPath, true)
	if err != nil {
		t.Fatalf("create key file: %v", err)
	}
	if len(created) != MasterKeySize {
		t.Fatalf("created key size = %d", len(created))
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("key file perm = %04o, want 0600", info.Mode().Perm())
	}
	reloaded, err := loadMasterKey(keyPath, true)
	if err != nil {
		t.Fatalf("reload key file: %v", err)
	}
	if !bytes.Equal(created, reloaded) {
		t.Fatal("reloaded key differs from created key")
	}
}

func TestLoadOrCreateMasterKeyFailClosedNeverOverwrites(t *testing.T) {
	if err := os.Unsetenv(MasterKeyEnv); err != nil {
		t.Fatal(err)
	}

	// 错误长度文件：必须报错且不覆盖原内容。
	badSizePath := filepath.Join(t.TempDir(), "bad-size.key")
	original := []byte("corrupted-short-key")
	if err := os.WriteFile(badSizePath, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMasterKey(badSizePath, true); err == nil {
		t.Fatal("bad size key file was accepted")
	}
	after, err := os.ReadFile(badSizePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("bad size key file was overwritten")
	}

	if runtime.GOOS != "windows" {
		// 权限过宽文件：必须报错且不覆盖。
		badPermPath := filepath.Join(t.TempDir(), "bad-perm.key")
		raw := newTestKey(t)
		if err := os.WriteFile(badPermPath, raw, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(badPermPath, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadMasterKey(badPermPath, true); err == nil {
			t.Fatal("0644 key file was accepted")
		}

		// 符号链接：必须报错。
		linkPath := filepath.Join(t.TempDir(), "link.key")
		if err := os.Symlink(badPermPath, linkPath); err != nil {
			t.Fatal(err)
		}
		if _, err := loadMasterKey(linkPath, true); err == nil {
			t.Fatal("symlink key file was accepted")
		}
	}
}

func TestServiceCRUDAllowedHandsVerifyAndConcurrency(t *testing.T) {
	svc, db := newTestVault(t)

	// 校验非法输入。
	if _, err := svc.Set(SetInput{Name: "BadName", Kind: KindEnv, Value: []byte("v")}); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("uppercase name err = %v", err)
	}
	if _, err := svc.Set(SetInput{Name: "a", Kind: KindEnv, Value: []byte("v")}); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("too short name err = %v", err)
	}
	if _, err := svc.Set(SetInput{Name: "valid_name", Kind: "invalid", Value: []byte("v")}); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("invalid kind err = %v", err)
	}
	if _, err := svc.Set(SetInput{Name: "valid_name", Kind: KindEnv, Value: nil}); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("empty value err = %v", err)
	}

	// 写入全局允许的密钥（require_confirm 默认 true）。
	globalMeta, err := svc.Set(SetInput{
		Name:        "github_token",
		Description: "GitHub token",
		Kind:        KindEnv,
		Value:       []byte("ghp_v1_secret_value"),
	})
	if err != nil {
		t.Fatalf("Set global: %v", err)
	}
	if globalMeta.Version != 1 || !globalMeta.RequireConfirm {
		t.Fatalf("globalMeta = %+v", globalMeta)
	}

	// 写入限定 Hand 的密钥。
	credential, err := db.AddHandCredential("hand-staging")
	if err != nil {
		t.Fatal(err)
	}
	stagingPrincipal := strconv.FormatInt(credential.ID, 10)
	confirmFalse := false
	scopedMeta, err := svc.Set(SetInput{
		Name:           "deploy_ssh_key",
		Description:    "Staging SSH key",
		Kind:           KindFile,
		Value:          []byte("-----BEGIN KEY-----\nsecret\n-----END KEY-----\n"),
		AllowedHands:   []string{"hand-staging"},
		RequireConfirm: &confirmFalse,
	})
	if err != nil {
		t.Fatalf("Set scoped: %v", err)
	}
	if scopedMeta.RequireConfirm || len(scopedMeta.AllowedHands) != 1 {
		t.Fatalf("scopedMeta = %+v", scopedMeta)
	}

	// 轮换 github_token 到 v2。
	rotated, err := svc.Set(SetInput{
		Name:        "github_token",
		Description: "GitHub token rotated",
		Kind:        KindEnv,
		Value:       []byte("ghp_v2_secret_value"),
	})
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if rotated.ID != globalMeta.ID || rotated.Version != 2 {
		t.Fatalf("rotated = %+v (orig ID=%s)", rotated, globalMeta.ID)
	}

	// ResolveForHand 校验 allowed_hands 与解密。
	resolved, err := svc.ResolveForHand("github_token", "any-hand", "9", rotated.ID, rotated.Version)
	if err != nil {
		t.Fatalf("ResolveForHand global: %v", err)
	}
	if string(resolved.Value) != "ghp_v2_secret_value" {
		t.Fatalf("resolved value = %q", resolved.Value)
	}
	resolved.Zero()

	if _, err := svc.ResolveForHand("deploy_ssh_key", "hand-prod", "9", scopedMeta.ID, scopedMeta.Version); !errors.Is(err, ErrHandNotAllowed) {
		t.Fatalf("disallowed hand err = %v", err)
	}
	if _, err := svc.ResolveForHand("deploy_ssh_key", "", stagingPrincipal, scopedMeta.ID, scopedMeta.Version); !errors.Is(err, ErrHandNotAllowed) {
		t.Fatalf("empty hand err = %v", err)
	}
	allowedResolved, err := svc.ResolveForHand("deploy_ssh_key", "hand-staging", stagingPrincipal, scopedMeta.ID, scopedMeta.Version)
	if err != nil {
		t.Fatalf("ResolveForHand allowed: %v", err)
	}
	allowedResolved.Zero()

	// ListGlobal 与 ListForHand 过滤。
	globalList, err := svc.ListGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if len(globalList) != 1 || globalList[0].Name != "github_token" {
		t.Fatalf("globalList = %+v", globalList)
	}
	prodList, err := svc.ListForHand("hand-prod", "9")
	if err != nil {
		t.Fatal(err)
	}
	if len(prodList) != 1 || prodList[0].Name != "github_token" {
		t.Fatalf("prodList = %+v", prodList)
	}
	stagingList, err := svc.ListForHand("hand-staging", stagingPrincipal)
	if err != nil {
		t.Fatal(err)
	}
	if len(stagingList) != 2 {
		t.Fatalf("stagingList = %+v", stagingList)
	}

	matched, err := svc.Verify("github_token", []byte("ghp_v2_secret_value"))
	if err != nil || !matched {
		t.Fatalf("Verify matching without decrypt = (%v, %v)", matched, err)
	}
	matched, err = svc.Verify("github_token", []byte("ghp_v1_secret_value"))
	if err != nil || matched {
		t.Fatalf("Verify old value = (%v, %v)", matched, err)
	}
	// 并发读写检查 (-race)。
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for range 3 {
				_, _ = svc.ListForHand("hand-staging", stagingPrincipal)
				r, err := svc.ResolveForHand("github_token", "hand-staging", stagingPrincipal, rotated.ID, rotated.Version)
				if err == nil {
					r.Zero()
				}
				_ = idx
			}
		}(i)
	}
	wg.Wait()

	// Delete。
	if err := svc.Delete("github_token"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := svc.GetMeta("github_token"); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("GetMeta after delete = %v", err)
	}
	if err := svc.Delete("github_token"); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("second Delete = %v", err)
	}
}

func TestVaultRestrictedGrantRejectsReplacementCredential(t *testing.T) {
	svc, db := newTestVault(t)
	const label = "builder"
	original, err := db.AddHandCredential(label)
	if err != nil {
		t.Fatal(err)
	}
	input := SetInput{Name: "build_token", Kind: KindEnv, Value: []byte("secret-value"), AllowedHands: []string{label}}
	meta, err := svc.Set(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RemoveHandCredential(original.ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := db.AddHandCredential(label)
	if err != nil {
		t.Fatal(err)
	}
	principal := strconv.FormatInt(replacement.ID, 10)
	if _, err := svc.ResolveForHand(meta.Name, label, principal, meta.ID, meta.Version); !errors.Is(err, ErrHandNotAllowed) {
		t.Fatalf("replacement credential resolved secret: %v", err)
	}
	if list, err := svc.ListForHand(label, principal); err != nil || len(list) != 0 {
		t.Fatalf("replacement credential visible secrets = %v, %v", list, err)
	}
	legacy := insertLegacyVaultSecret(t, db, svc.key, "legacy_token", []byte("legacy-secret"), []string{label})
	if globals, err := svc.ListGlobal(); err != nil || len(globals) != 0 {
		t.Fatalf("restricted and legacy restricted secrets leaked via ListGlobal: %+v, %v", globals, err)
	}
	if _, err := svc.ResolveForHand(legacy.Name, label, strconv.FormatInt(original.ID, 10), legacy.ID, legacy.Version); !errors.Is(err, ErrHandNotAllowed) {
		t.Fatalf("legacy label-only grant resolved secret: %v", err)
	}
	meta, err = svc.Set(input)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := svc.ResolveForHand(meta.Name, label, principal, meta.ID, meta.Version)
	if err != nil {
		t.Fatalf("explicit regrant rejected: %v", err)
	}
	resolved.Zero()
}

func TestVaultResolveRejectsRotatedAndRecreatedSecret(t *testing.T) {
	svc, _ := newTestVault(t)
	noConfirm := false
	input := SetInput{Name: "deploy_token", Kind: KindEnv, Value: []byte("original-secret"), RequireConfirm: &noConfirm}
	original, err := svc.Set(input)
	if err != nil {
		t.Fatal(err)
	}
	input.Value = []byte("rotated-secret")
	input.RequireConfirm = nil
	rotated, err := svc.Set(input)
	if err != nil {
		t.Fatal(err)
	}
	if !rotated.RequireConfirm || rotated.ID != original.ID || rotated.Version == original.Version {
		t.Fatalf("rotation fixture = %+v", rotated)
	}
	if _, err := svc.ResolveForHand(input.Name, "builder", "1", original.ID, original.Version); !errors.Is(err, ErrSecretChanged) {
		t.Fatalf("rotated secret resolved under old authorization: %v", err)
	}
	if err := svc.Delete(input.Name); err != nil {
		t.Fatal(err)
	}
	recreated, err := svc.Set(input)
	if err != nil {
		t.Fatal(err)
	}
	if recreated.ID == original.ID || recreated.Version != original.Version {
		t.Fatalf("recreated fixture = %+v", recreated)
	}
	if _, err := svc.ResolveForHand(input.Name, "builder", "1", original.ID, original.Version); !errors.Is(err, ErrSecretChanged) {
		t.Fatalf("recreated secret resolved under old authorization: %v", err)
	}
}

func TestVaultRejectsShortSecretsAtSetAndDispatch(t *testing.T) {
	svc, db := newTestVault(t)
	for _, kind := range []string{KindEnv, KindFile} {
		for n := range 6 {
			_, err := svc.Set(SetInput{Name: "too_short", Kind: kind, Value: bytes.Repeat([]byte{'a'}, n)})
			if !errors.Is(err, ErrInvalidSecret) {
				t.Fatalf("Set accepted %s secret of length %d: %v", kind, n, err)
			}
		}
	}
	// 模拟升级前保存的短密钥。
	legacy := insertLegacyVaultSecret(t, db, svc.key, "legacy_short", []byte("12345"), nil)
	if _, err := svc.ResolveForHand(legacy.Name, "builder", "1", legacy.ID, legacy.Version); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("legacy short secret unexpectedly resolved: %v", err)
	}
	meta, err := svc.Set(SetInput{Name: "minimum_size", Kind: KindFile, Value: []byte("123456")})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := svc.ResolveForHand(meta.Name, "builder", "1", meta.ID, meta.Version)
	if err != nil || !bytes.Equal(resolved.Value, []byte("123456")) {
		t.Fatalf("minimum-length secret not resolved: %v", err)
	}
	resolved.Zero()
}

func insertLegacyVaultSecret(t *testing.T, db *store.Store, key []byte, name string, value []byte, allowedHands []string) store.VaultSecretRecord {
	t.Helper()
	id, err := generateSecretID()
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := Encrypt(key, value, id, name, 1)
	if err != nil {
		t.Fatal(err)
	}
	salt, hash, err := HashForVerify(value)
	if err != nil {
		t.Fatal(err)
	}
	record, err := db.UpsertVaultSecretAudited(store.VaultSecretRecord{
		ID: id, Name: name, Kind: KindEnv, Ciphertext: ciphertext, Nonce: nonce,
		VerifySalt: salt, VerifyHash: hash, Version: 1, AllowedHands: allowedHands,
	}, store.ManagementAudit{
		RequestID: "fixture-" + name, Source: "offline_cli", Actor: "fixture", Operation: "secret.set", TargetType: "secret",
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestVaultKeyCheckRejectsMissingWrongAndTamperedKeys(t *testing.T) {
	t.Setenv(MasterKeyEnv, "")
	if err := os.Unsetenv(MasterKeyEnv); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "vault.db")
	keyPath := filepath.Join(dir, "vault.key")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key := newTestKey(t)
	legacy := insertLegacyVaultSecret(t, db, key, "legacy_token", []byte("legacy-secret-value"), nil)
	if _, err := NewFromKeyPath(db, keyPath); err == nil {
		t.Fatal("missing legacy key accepted")
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing legacy key generated a file: %v", err)
	}
	wrongKey := newTestKey(t)
	if _, err := New(db, wrongKey); err == nil {
		t.Fatal("wrong key authenticated a populated legacy vault")
	}
	t.Setenv(MasterKeyEnv, hex.EncodeToString(key))
	v, err := NewFromKeyPath(db, keyPath)
	if err != nil {
		t.Fatalf("migrate authenticated legacy vault: %v", err)
	}
	defer v.Close()
	if _, err := New(db, wrongKey); err == nil {
		t.Fatal("wrong key authenticated the migrated populated vault")
	}
	resolved, err := v.ResolveForHand(legacy.Name, "builder", "1", legacy.ID, legacy.Version)
	if err != nil || !bytes.Equal(resolved.Value, []byte("legacy-secret-value")) {
		t.Fatalf("migrated credential unavailable: %v", err)
	}
	resolved.Zero()
	if err := v.Delete(legacy.Name); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(MasterKeyEnv); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFromKeyPath(db, keyPath); err == nil {
		t.Fatal("missing key accepted for previously initialized vault with no rows")
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("initialized vault generated a replacement key: %v", err)
	}
	t.Setenv(MasterKeyEnv, hex.EncodeToString(wrongKey))
	if _, err := NewFromKeyPath(db, keyPath); err == nil {
		t.Fatal("wrong environment key authenticated initialized vault with no rows")
	}
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	if _, err := rawDB.Exec(`UPDATE vault_meta SET nonce = zeroblob(12) WHERE name = 'key_check'`); err != nil {
		t.Fatal(err)
	}
	if _, err := New(db, key); err == nil {
		t.Fatal("corrupted key check authenticated under correct master key")
	}
}
