package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// VaultKeyCheck 保存验证保险箱主密钥所需的认证密文和随机 Nonce。
type VaultKeyCheck struct {
	Ciphertext []byte
	Nonce      []byte
}

// HasVaultState 判断数据库中是否已有密钥或主密钥认证记录。
func (s *Store) HasVaultState() (bool, error) {
	var exists bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM vault_meta) OR EXISTS(SELECT 1 FROM vault_secrets)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check vault state: %w", err)
	}
	return exists, nil
}

func (s *Store) migrateVaultKeyCheck() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS vault_meta (
		name TEXT PRIMARY KEY,
		ciphertext BLOB NOT NULL,
		nonce BLOB NOT NULL
	)`)
	if err != nil {
		return fmt.Errorf("migrate vault_meta: %w", err)
	}
	return nil
}

// OpenVaultKeyCheck 在一个 SQLite 写事务中校验已保存的主密钥认证记录。
// 对缺少认证记录的库，prepare 先加载主密钥并构造认证记录，verifyLegacy 再验证所有旧密文。
// prepare 和 verifyLegacy 不得访问 Store。
func (s *Store) OpenVaultKeyCheck(prepare func(initialized bool, existing *VaultKeyCheck) (VaultKeyCheck, error), verifyLegacy func(VaultSecretRecord) error) error {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open vault key check connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("start vault key check transaction: %w", err)
	}
	defer conn.ExecContext(ctx, "ROLLBACK")

	var existing VaultKeyCheck
	err = conn.QueryRowContext(ctx, `SELECT ciphertext, nonce FROM vault_meta WHERE name = 'key_check'`).Scan(&existing.Ciphertext, &existing.Nonce)
	if err == nil {
		if _, err := prepare(true, &existing); err != nil {
			return err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		var populated bool
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM vault_secrets)`).Scan(&populated); err != nil {
			return fmt.Errorf("check for existing vault secrets: %w", err)
		}
		check, err := prepare(populated, nil)
		if err != nil {
			return err
		}
		if populated {
			if err := verifyLegacyVaultSecrets(ctx, conn, verifyLegacy); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO vault_meta (name, ciphertext, nonce) VALUES ('key_check', ?, ?)`, check.Ciphertext, check.Nonce); err != nil {
			return fmt.Errorf("insert vault key check: %w", err)
		}
	} else {
		return fmt.Errorf("read vault key check: %w", err)
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit vault key check: %w", err)
	}
	return nil
}

func verifyLegacyVaultSecrets(ctx context.Context, conn *sql.Conn, verify func(VaultSecretRecord) error) error {
	rows, err := conn.QueryContext(ctx, `SELECT id, name, version, ciphertext, nonce FROM vault_secrets`)
	if err != nil {
		return fmt.Errorf("read legacy vault secrets: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var record VaultSecretRecord
		if err := rows.Scan(&record.ID, &record.Name, &record.Version, &record.Ciphertext, &record.Nonce); err != nil {
			return fmt.Errorf("scan legacy vault secret: %w", err)
		}
		if err := verify(record); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy vault secrets: %w", err)
	}
	return nil
}
