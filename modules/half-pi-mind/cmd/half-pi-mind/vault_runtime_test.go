package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func TestVaultStateDisablesUnisolatedMindTools(t *testing.T) {
	t.Setenv(vault.MasterKeyEnv, "")
	if err := os.Unsetenv(vault.MasterKeyEnv); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	db, err := store.New(filepath.Join(dir, "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	keyPath := vault.DefaultKeyPath(dir)
	assertLocal := func(want bool) {
		t.Helper()
		allowed, err := canEnableUnisolatedLocalTools(db, keyPath)
		if err != nil || allowed != want {
			t.Fatalf("allow Mind-local tools = %t, %v; want %t", allowed, err, want)
		}
	}
	assertLocal(true)

	// 不完整的环境密钥或已存在的密钥文件也不允许本机进程接近保险箱。
	t.Setenv(vault.MasterKeyEnv, "configured")
	assertLocal(false)
	if err := os.Unsetenv(vault.MasterKeyEnv); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	assertLocal(false)
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	assertLocal(true)

	service, err := vault.NewFromKeyPath(db, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	service.Close()
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	assertLocal(false)
}
