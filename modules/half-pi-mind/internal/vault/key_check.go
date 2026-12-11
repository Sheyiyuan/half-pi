package vault

import (
	"bytes"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	keyCheckID      = "meta"
	keyCheckName    = "key_check"
	keyCheckVersion = 1
	keyCheckPayload = "half-pi-vault-key-check"
)

func openVault(s Store, loadKey func(initialized bool) ([]byte, error)) (*Service, error) {
	if s == nil {
		return nil, fmt.Errorf("vault store is required")
	}
	var key []byte
	err := s.OpenVaultKeyCheck(func(initialized bool, existing *store.VaultKeyCheck) (store.VaultKeyCheck, error) {
		var err error
		key, err = loadKey(initialized)
		if err != nil {
			return store.VaultKeyCheck{}, err
		}
		if existing != nil {
			return store.VaultKeyCheck{}, verifyKeyCheck(key, *existing)
		}
		ciphertext, nonce, err := Encrypt(key, []byte(keyCheckPayload), keyCheckID, keyCheckName, keyCheckVersion)
		return store.VaultKeyCheck{Ciphertext: ciphertext, Nonce: nonce}, err
	}, func(rec store.VaultSecretRecord) error {
		plaintext, err := Decrypt(key, rec.Ciphertext, rec.Nonce, rec.ID, rec.Name, rec.Version)
		ZeroBytes(plaintext)
		if err != nil {
			return fmt.Errorf("authenticate legacy vault secret %q: %w", rec.Name, err)
		}
		return nil
	})
	if err != nil {
		ZeroBytes(key)
		return nil, err
	}
	return &Service{store: s, key: key}, nil
}

func verifyKeyCheck(key []byte, check store.VaultKeyCheck) error {
	value, err := Decrypt(key, check.Ciphertext, check.Nonce, keyCheckID, keyCheckName, keyCheckVersion)
	if err != nil {
		return fmt.Errorf("authenticate vault key check: %w", err)
	}
	defer ZeroBytes(value)
	if !bytes.Equal(value, []byte(keyCheckPayload)) {
		return fmt.Errorf("invalid vault key check record")
	}
	return nil
}
