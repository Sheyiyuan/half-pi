package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// ErrVaultSecretNotFound 表示指定名称的保险箱密钥不存在。
var ErrVaultSecretNotFound = errors.New("vault secret not found")

// ErrVaultSecretConflict 表示保险箱密钥版本或标识冲突。
var ErrVaultSecretConflict = errors.New("vault secret conflict")

// ErrSecretManagementForbidden 表示 Face 主体缺少密钥管理权限。
var ErrSecretManagementForbidden = errors.New("face principal lacks secret management scope")

// VaultSecretRecord 是 vault_secrets 表中单条加密密钥记录。
type VaultSecretRecord struct {
	ID           string
	Name         string
	Description  string
	Kind         string
	Ciphertext   []byte
	Nonce        []byte
	VerifySalt   []byte
	VerifyHash   []byte
	Version      int64
	AllowedHands []string
	// HandPrincipals 按 AllowedHands 的顺序保存绑定的 Hand 凭据主体 ID。
	HandPrincipals []string
	AllowedHosts   []string
	RequireConfirm bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (s *Store) migrateVaultSecrets() error {
	const schema = `CREATE TABLE IF NOT EXISTS vault_secrets (
		id              TEXT PRIMARY KEY,
		name            TEXT NOT NULL UNIQUE,
		description     TEXT NOT NULL DEFAULT '',
		kind            TEXT NOT NULL,
		ciphertext      BLOB NOT NULL,
		nonce           BLOB NOT NULL,
		verify_salt     BLOB NOT NULL,
		verify_hash     BLOB NOT NULL,
		version         INTEGER NOT NULL DEFAULT 1,
		allowed_hands   TEXT NOT NULL DEFAULT '[]',
		hand_principals TEXT NOT NULL DEFAULT '[]',
		allowed_hosts   TEXT NOT NULL DEFAULT '[]',
		require_confirm INTEGER NOT NULL DEFAULT 1,
		created_at      TEXT NOT NULL,
		updated_at      TEXT NOT NULL
	)`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate vault_secrets: %w", err)
	}
	if err := s.addColumnIfNotExists("vault_secrets", "hand_principals", "TEXT NOT NULL DEFAULT '[]'"); err != nil {
		return fmt.Errorf("migrate vault Hand principals: %w", err)
	}
	return s.migrateVaultKeyCheck()
}

// UpsertVaultSecretAudited 在同一事务中写入或更新加密密钥记录，并追加无秘密管理审计。
func (s *Store) UpsertVaultSecretAudited(record VaultSecretRecord, audit ManagementAudit) (VaultSecretRecord, error) {
	if record.ID == "" || record.Name == "" || record.Kind == "" {
		return VaultSecretRecord{}, fmt.Errorf("vault secret id, name, and kind are required")
	}
	if len(record.Ciphertext) == 0 || len(record.Nonce) == 0 || len(record.VerifySalt) == 0 || len(record.VerifyHash) == 0 {
		return VaultSecretRecord{}, fmt.Errorf("vault secret cryptographic fields are required")
	}
	if record.Version < 1 {
		return VaultSecretRecord{}, fmt.Errorf("vault secret version must be positive")
	}
	handsJSON, err := encodeStringSliceJSON(record.AllowedHands)
	if err != nil {
		return VaultSecretRecord{}, fmt.Errorf("encode allowed_hands: %w", err)
	}
	principalsJSON, err := encodeStringSliceJSON(record.HandPrincipals)
	if err != nil {
		return VaultSecretRecord{}, fmt.Errorf("encode hand_principals: %w", err)
	}
	hostsJSON, err := encodeStringSliceJSON(record.AllowedHosts)
	if err != nil {
		return VaultSecretRecord{}, fmt.Errorf("encode allowed_hosts: %w", err)
	}

	now := time.Now().UTC()
	updatedAt := record.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = now
	}
	requireConfirm := 0
	if record.RequireConfirm {
		requireConfirm = 1
	}

	tx, err := s.db.Begin()
	if err != nil {
		return VaultSecretRecord{}, err
	}
	defer tx.Rollback()

	if err := authorizeSecretMutation(tx, audit); err != nil {
		return VaultSecretRecord{}, err
	}

	var (
		existingID        string
		existingVersion   int64
		existingCreatedAt string
	)
	err = tx.QueryRow(
		`SELECT id, version, created_at FROM vault_secrets WHERE name = ?`,
		record.Name,
	).Scan(&existingID, &existingVersion, &existingCreatedAt)
	switch {
	case err == nil:
		if record.ID != existingID || record.Version != existingVersion+1 {
			return VaultSecretRecord{}, ErrVaultSecretConflict
		}
		res, err := tx.Exec(`UPDATE vault_secrets
			SET description = ?, kind = ?, ciphertext = ?, nonce = ?,
			    verify_salt = ?, verify_hash = ?, version = ?,
			    allowed_hands = ?, hand_principals = ?, allowed_hosts = ?, require_confirm = ?, updated_at = ?
			WHERE id = ? AND name = ?`,
			record.Description, record.Kind, record.Ciphertext, record.Nonce,
			record.VerifySalt, record.VerifyHash, record.Version,
			handsJSON, principalsJSON, hostsJSON, requireConfirm, formatVaultTime(updatedAt),
			record.ID, record.Name,
		)
		if err != nil {
			return VaultSecretRecord{}, fmt.Errorf("update vault secret: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return VaultSecretRecord{}, fmt.Errorf("read updated vault secret count: %w", err)
		}
		if affected != 1 {
			return VaultSecretRecord{}, ErrVaultSecretConflict
		}
		record.CreatedAt = parseVaultTime(existingCreatedAt)
		record.UpdatedAt = updatedAt
	case errors.Is(err, sql.ErrNoRows):
		if record.Version != 1 {
			return VaultSecretRecord{}, ErrVaultSecretConflict
		}
		createdAt := record.CreatedAt.UTC()
		if createdAt.IsZero() {
			createdAt = updatedAt
		}
		if _, err := tx.Exec(`INSERT INTO vault_secrets (
				id, name, description, kind, ciphertext, nonce,
				verify_salt, verify_hash, version, allowed_hands, hand_principals, allowed_hosts,
				require_confirm, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			record.ID, record.Name, record.Description, record.Kind, record.Ciphertext, record.Nonce,
			record.VerifySalt, record.VerifyHash, record.Version, handsJSON, principalsJSON, hostsJSON,
			requireConfirm, formatVaultTime(createdAt), formatVaultTime(updatedAt),
		); err != nil {
			return VaultSecretRecord{}, fmt.Errorf("insert vault secret: %w", err)
		}
		record.CreatedAt = createdAt
		record.UpdatedAt = updatedAt
	default:
		return VaultSecretRecord{}, fmt.Errorf("lookup vault secret: %w", err)
	}

	audit.TargetID = record.ID
	audit.TargetLabel = record.Name
	audit.Status = "succeeded"
	if err := insertManagementAudit(tx, audit); err != nil {
		return VaultSecretRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return VaultSecretRecord{}, fmt.Errorf("commit vault secret upsert: %w", err)
	}
	return record, nil
}

// GetVaultSecretByName 按名称读取单条加密密钥记录。
func (s *Store) GetVaultSecretByName(name string) (VaultSecretRecord, error) {
	row := s.db.QueryRow(`SELECT
		id, name, description, kind, ciphertext, nonce,
		verify_salt, verify_hash, version, allowed_hands, hand_principals, allowed_hosts,
		require_confirm, created_at, updated_at
		FROM vault_secrets WHERE name = ?`, name)
	record, err := scanVaultSecret(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return VaultSecretRecord{}, ErrVaultSecretNotFound
		}
		return VaultSecretRecord{}, fmt.Errorf("get vault secret: %w", err)
	}
	return record, nil
}

// ListVaultSecrets 返回按名称升序排列的全部加密密钥记录。
func (s *Store) ListVaultSecrets() ([]VaultSecretRecord, error) {
	rows, err := s.db.Query(`SELECT
		id, name, description, kind, ciphertext, nonce,
		verify_salt, verify_hash, version, allowed_hands, hand_principals, allowed_hosts,
		require_confirm, created_at, updated_at
		FROM vault_secrets ORDER BY name ASC`)
	if err != nil {
		return nil, fmt.Errorf("list vault secrets: %w", err)
	}
	defer rows.Close()

	var out []VaultSecretRecord
	for rows.Next() {
		record, err := scanVaultSecret(rows)
		if err != nil {
			return nil, fmt.Errorf("scan vault secret: %w", err)
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate vault secrets: %w", err)
	}
	return out, nil
}

// DeleteVaultSecretAudited 在同一事务中删除指定名称的密钥，并写入无秘密管理审计。
func (s *Store) DeleteVaultSecretAudited(name string, audit ManagementAudit) (VaultSecretRecord, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return VaultSecretRecord{}, err
	}
	defer tx.Rollback()

	if err := authorizeSecretMutation(tx, audit); err != nil {
		return VaultSecretRecord{}, err
	}

	row := tx.QueryRow(`SELECT
		id, name, description, kind, ciphertext, nonce,
		verify_salt, verify_hash, version, allowed_hands, hand_principals, allowed_hosts,
		require_confirm, created_at, updated_at
		FROM vault_secrets WHERE name = ?`, name)
	existing, err := scanVaultSecret(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return VaultSecretRecord{}, ErrVaultSecretNotFound
		}
		return VaultSecretRecord{}, fmt.Errorf("lookup vault secret for delete: %w", err)
	}

	res, err := tx.Exec(`DELETE FROM vault_secrets WHERE id = ? AND name = ?`, existing.ID, existing.Name)
	if err != nil {
		return VaultSecretRecord{}, fmt.Errorf("delete vault secret: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return VaultSecretRecord{}, fmt.Errorf("read deleted vault secret count: %w", err)
	}
	if affected != 1 {
		return VaultSecretRecord{}, ErrVaultSecretNotFound
	}

	audit.TargetID = existing.ID
	audit.TargetLabel = existing.Name
	audit.Status = "succeeded"
	if err := insertManagementAudit(tx, audit); err != nil {
		return VaultSecretRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return VaultSecretRecord{}, fmt.Errorf("commit vault secret delete: %w", err)
	}
	return existing, nil
}

func authorizeSecretMutation(tx *sql.Tx, audit ManagementAudit) error {
	if audit.Source != "face" {
		return nil
	}
	id, err := strconv.ParseInt(audit.FacePrincipalID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != audit.FacePrincipalID {
		return ErrSecretManagementForbidden
	}
	identity, err := scanFaceIdentity(tx.QueryRow(`SELECT id, label, scopes FROM face_tokens WHERE id = ?`, id))
	if err != nil {
		return err
	}
	if identity == nil || !slices.Contains(identity.Scopes, protocol.FaceScopeSecretsManage) {
		return ErrSecretManagementForbidden
	}
	return nil
}

type vaultSecretScanner interface {
	Scan(dest ...any) error
}

func scanVaultSecret(scanner vaultSecretScanner) (VaultSecretRecord, error) {
	var (
		record         VaultSecretRecord
		handsJSON      string
		principalsJSON string
		hostsJSON      string
		requireConfirm int
		createdAt      string
		updatedAt      string
	)
	if err := scanner.Scan(
		&record.ID, &record.Name, &record.Description, &record.Kind,
		&record.Ciphertext, &record.Nonce, &record.VerifySalt, &record.VerifyHash,
		&record.Version, &handsJSON, &principalsJSON, &hostsJSON, &requireConfirm,
		&createdAt, &updatedAt,
	); err != nil {
		return VaultSecretRecord{}, err
	}
	var err error
	if record.AllowedHands, err = decodeStringSliceJSON(handsJSON); err != nil {
		return VaultSecretRecord{}, fmt.Errorf("decode allowed_hands: %w", err)
	}
	if record.HandPrincipals, err = decodeStringSliceJSON(principalsJSON); err != nil {
		return VaultSecretRecord{}, fmt.Errorf("decode hand_principals: %w", err)
	}
	if record.AllowedHosts, err = decodeStringSliceJSON(hostsJSON); err != nil {
		return VaultSecretRecord{}, fmt.Errorf("decode allowed_hosts: %w", err)
	}
	record.RequireConfirm = requireConfirm != 0
	record.CreatedAt = parseVaultTime(createdAt)
	record.UpdatedAt = parseVaultTime(updatedAt)
	return record, nil
}

func encodeStringSliceJSON(values []string) (string, error) {
	if len(values) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeStringSliceJSON(raw string) ([]string, error) {
	if raw == "" || raw == "[]" {
		return nil, nil
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, nil
	}
	return values, nil
}

func formatVaultTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseVaultTime(raw string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC()
	}
	return parseTime(raw)
}
