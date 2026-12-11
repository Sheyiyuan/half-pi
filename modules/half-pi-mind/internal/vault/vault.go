package vault

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	// KindEnv 表示通过环境变量注入的密钥。
	KindEnv = "env"
	// KindFile 表示通过受限临时文件注入的密钥。
	KindFile = "file"
)

var (
	// ErrInvalidSecret 表示密钥参数校验失败。
	ErrInvalidSecret = errors.New("invalid secret")
	// ErrSecretNotFound 表示目标密钥不存在。
	ErrSecretNotFound = errors.New("secret not found")
	// ErrHandNotAllowed 表示指定 Hand 无权访问该密钥。
	ErrHandNotAllowed = errors.New("hand is not allowed to access secret")
	// ErrSecretChanged 表示授权时绑定的密钥记录或版本已变化。
	ErrSecretChanged = errors.New("secret changed since authorization")

	secretNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
)

// Store 是保险箱依赖的持久化存储接口，由 *store.Store 实现。
type Store interface {
	OpenVaultKeyCheck(prepare func(bool, *store.VaultKeyCheck) (store.VaultKeyCheck, error), verifyLegacy func(store.VaultSecretRecord) error) error
	HandCredentialPrincipalID(label string) (string, error)
	UpsertVaultSecretAudited(record store.VaultSecretRecord, audit store.ManagementAudit) (store.VaultSecretRecord, error)
	GetVaultSecretByName(name string) (store.VaultSecretRecord, error)
	ListVaultSecrets() ([]store.VaultSecretRecord, error)
	DeleteVaultSecretAudited(name string, audit store.ManagementAudit) (store.VaultSecretRecord, error)
}

// SecretMeta 是不含明文与密文的密钥元数据视图。
type SecretMeta struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description,omitempty"`
	Kind           string    `json:"kind"`
	Version        int64     `json:"version"`
	AllowedHands   []string  `json:"allowed_hands,omitempty"`
	AllowedHosts   []string  `json:"allowed_hosts,omitempty"`
	RequireConfirm bool      `json:"require_confirm"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`

	handPrincipals []string
}

// AllowsHand 判断目标 Hand 是否被允许使用该密钥。
func (m SecretMeta) AllowsHand(handID, principalID string) bool {
	if handID == "" || principalID == "" {
		return false
	}
	if len(m.AllowedHands) == 0 {
		return true
	}
	// 旧版记录没有主体身份，只能由管理员重新授权。
	if len(m.AllowedHands) != len(m.handPrincipals) {
		return false
	}
	for i, label := range m.AllowedHands {
		if label == handID && m.handPrincipals[i] == principalID {
			return true
		}
	}
	return false
}

// SetInput 描述新增或轮换保险箱密钥的输入参数。
type SetInput struct {
	Name           string
	Description    string
	Kind           string
	Value          []byte
	AllowedHands   []string
	AllowedHosts   []string
	RequireConfirm *bool
}

// ResolvedSecret 包含经授权解密后的瞬时密钥明文与元数据。
// 调用方在使用完毕后必须调用 Zero 清零明文切片。
type ResolvedSecret struct {
	Meta  SecretMeta
	Value []byte
}

// Zero 原地清零解密后的密钥明文。
func (r *ResolvedSecret) Zero() {
	if r == nil {
		return
	}
	ZeroBytes(r.Value)
	r.Value = nil
}

// Service 提供 Mind 侧保险箱的加密存储、元数据查询、Hand 授权解析与核验能力。
type Service struct {
	store Store
	key   []byte
	mu    sync.Mutex
}

// New 使用给定持久化存储和经认证的 32 字节主密钥创建保险箱服务。
func New(s Store, masterKey []byte) (*Service, error) {
	if len(masterKey) != MasterKeySize {
		return nil, fmt.Errorf("invalid master key size: got %d, want %d", len(masterKey), MasterKeySize)
	}
	return openVault(s, func(bool) ([]byte, error) { return append([]byte(nil), masterKey...), nil })
}

// NewFromKeyPath 加载并认证主密钥，仅在空的未初始化保险箱中创建密钥文件。
func NewFromKeyPath(s Store, keyPath string) (*Service, error) {
	return openVault(s, func(initialized bool) ([]byte, error) {
		return loadMasterKey(keyPath, !initialized)
	})
}

// Close 清零内存中保存的主密钥副本。
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	ZeroBytes(s.key)
	s.key = nil
}

// ValidateName 校验密钥逻辑句柄名是否符合 ^[a-z][a-z0-9_-]{1,63}$。
func ValidateName(name string) error {
	if !secretNamePattern.MatchString(name) {
		return fmt.Errorf("%w: name %q must match ^[a-z][a-z0-9_-]{1,63}$", ErrInvalidSecret, name)
	}
	return nil
}

// ValidateKind 校验密钥注入类型是否受支持。
func ValidateKind(kind string) error {
	switch kind {
	case KindEnv, KindFile:
		return nil
	default:
		return fmt.Errorf("%w: unsupported kind %q (expected %q or %q)", ErrInvalidSecret, kind, KindEnv, KindFile)
	}
}

// Set 写入或更新一条密钥，并使用默认本地管理审计记录变更。
func (s *Service) Set(input SetInput) (SecretMeta, error) {
	audit := store.ManagementAudit{
		RequestID:  uuid.NewString(),
		Source:     "offline_cli",
		Actor:      "vault",
		Operation:  "secret.set",
		TargetType: "secret",
		CreatedAt:  time.Now().UTC(),
	}
	return s.SetAudited(input, audit)
}

// SetAudited 写入或更新一条密钥，并在同一 SQLite 事务中写入调用方提供的无秘密审计记录。
func (s *Service) SetAudited(input SetInput, audit store.ManagementAudit) (SecretMeta, error) {
	if err := ValidateName(input.Name); err != nil {
		return SecretMeta{}, err
	}
	if err := ValidateKind(input.Kind); err != nil {
		return SecretMeta{}, err
	}
	if err := validateSecretLength(len(input.Value)); err != nil {
		return SecretMeta{}, err
	}
	allowedHands, err := normalizeStringList("allowed_hands", input.AllowedHands)
	if err != nil {
		return SecretMeta{}, err
	}
	allowedHosts, err := normalizeStringList("allowed_hosts", input.AllowedHosts)
	if err != nil {
		return SecretMeta{}, err
	}
	requireConfirm := true
	if input.RequireConfirm != nil {
		requireConfirm = *input.RequireConfirm
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.key) != MasterKeySize {
		return SecretMeta{}, fmt.Errorf("vault is closed")
	}

	var handPrincipals []string
	for _, label := range allowedHands {
		principalID, err := s.store.HandCredentialPrincipalID(label)
		if err != nil {
			return SecretMeta{}, fmt.Errorf("%w: resolve allowed Hand %q: %w", ErrInvalidSecret, label, err)
		}
		handPrincipals = append(handPrincipals, principalID)
	}

	var (
		id      string
		version int64 = 1
	)
	existing, err := s.store.GetVaultSecretByName(input.Name)
	switch {
	case err == nil:
		id = existing.ID
		version = existing.Version + 1
	case errors.Is(err, store.ErrVaultSecretNotFound):
		id, err = generateSecretID()
		if err != nil {
			return SecretMeta{}, err
		}
	default:
		return SecretMeta{}, fmt.Errorf("lookup existing secret: %w", err)
	}

	ciphertext, nonce, err := Encrypt(s.key, input.Value, id, input.Name, version)
	if err != nil {
		return SecretMeta{}, fmt.Errorf("encrypt secret: %w", err)
	}
	salt, hash, err := HashForVerify(input.Value)
	if err != nil {
		return SecretMeta{}, fmt.Errorf("hash secret: %w", err)
	}

	now := time.Now().UTC()
	saved, err := s.store.UpsertVaultSecretAudited(store.VaultSecretRecord{
		ID:             id,
		Name:           input.Name,
		Description:    strings.TrimSpace(input.Description),
		Kind:           input.Kind,
		Ciphertext:     ciphertext,
		Nonce:          nonce,
		VerifySalt:     salt,
		VerifyHash:     hash,
		Version:        version,
		AllowedHands:   allowedHands,
		HandPrincipals: handPrincipals,
		AllowedHosts:   allowedHosts,
		RequireConfirm: requireConfirm,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, audit)
	if err != nil {
		return SecretMeta{}, err
	}
	return metaFromRecord(saved), nil
}

// List 返回所有保险箱密钥的无秘密元数据清单。
func (s *Service) List() ([]SecretMeta, error) {
	records, err := s.store.ListVaultSecrets()
	if err != nil {
		return nil, err
	}
	out := make([]SecretMeta, len(records))
	for i, rec := range records {
		out[i] = metaFromRecord(rec)
	}
	return out, nil
}

// GetMeta 返回指定密钥的无秘密元数据。
func (s *Service) GetMeta(name string) (SecretMeta, error) {
	if err := ValidateName(name); err != nil {
		return SecretMeta{}, err
	}
	rec, err := s.store.GetVaultSecretByName(name)
	if err != nil {
		if errors.Is(err, store.ErrVaultSecretNotFound) {
			return SecretMeta{}, ErrSecretNotFound
		}
		return SecretMeta{}, err
	}
	return metaFromRecord(rec), nil
}

// ResolveForHand 核对已授权的密钥版本和 Hand 凭据主体，再解密并返回瞬时明文。
func (s *Service) ResolveForHand(name, handID, principalID, expectedID string, expectedVersion int64) (ResolvedSecret, error) {
	if err := ValidateName(name); err != nil {
		return ResolvedSecret{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.key) != MasterKeySize {
		return ResolvedSecret{}, fmt.Errorf("vault is closed")
	}
	rec, err := s.store.GetVaultSecretByName(name)
	if err != nil {
		if errors.Is(err, store.ErrVaultSecretNotFound) {
			return ResolvedSecret{}, ErrSecretNotFound
		}
		return ResolvedSecret{}, err
	}
	if rec.ID != expectedID || rec.Version != expectedVersion {
		return ResolvedSecret{}, fmt.Errorf("%w: %q", ErrSecretChanged, name)
	}
	meta := metaFromRecord(rec)
	if !meta.AllowsHand(handID, principalID) {
		return ResolvedSecret{}, fmt.Errorf("%w: secret %q is not allowed on hand %q", ErrHandNotAllowed, name, handID)
	}

	plaintext, err := Decrypt(s.key, rec.Ciphertext, rec.Nonce, rec.ID, rec.Name, rec.Version)
	if err != nil {
		return ResolvedSecret{}, err
	}
	if err := validateSecretLength(len(plaintext)); err != nil {
		ZeroBytes(plaintext)
		return ResolvedSecret{}, fmt.Errorf("secret %q: %w", name, err)
	}
	return ResolvedSecret{
		Meta:  meta,
		Value: plaintext,
	}, nil
}

// ListGlobal 返回未限定特定 Hand 的全局可用密钥元数据清单（allowed_hands 为空）。
func (s *Service) ListGlobal() ([]SecretMeta, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]SecretMeta, 0, len(all))
	for _, meta := range all {
		if len(meta.AllowedHands) == 0 {
			out = append(out, meta)
		}
	}
	return out, nil
}

// ListForHand 返回指定 Hand 可访问的密钥元数据清单（供 <runtime_context> 注入）。
func (s *Service) ListForHand(handID, principalID string) ([]SecretMeta, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]SecretMeta, 0, len(all))
	for _, meta := range all {
		if meta.AllowsHand(handID, principalID) {
			out = append(out, meta)
		}
	}
	return out, nil
}

// Verify 在不解密密文的前提下，按恒定时间比对候选值是否与当前库中密钥一致。
func (s *Service) Verify(name string, candidate []byte) (bool, error) {
	if err := ValidateName(name); err != nil {
		return false, err
	}
	rec, err := s.store.GetVaultSecretByName(name)
	if err != nil {
		if errors.Is(err, store.ErrVaultSecretNotFound) {
			return false, ErrSecretNotFound
		}
		return false, err
	}
	return VerifySecret(candidate, rec.VerifySalt, rec.VerifyHash), nil
}

// Delete 删除指定密钥，并使用默认本地管理审计记录变更。
func (s *Service) Delete(name string) error {
	audit := store.ManagementAudit{
		RequestID:  uuid.NewString(),
		Source:     "offline_cli",
		Actor:      "vault",
		Operation:  "secret.remove",
		TargetType: "secret",
		CreatedAt:  time.Now().UTC(),
	}
	_, err := s.DeleteAudited(name, audit)
	return err
}

// DeleteAudited 删除指定密钥，并在同一 SQLite 事务中写入调用方提供的无秘密审计记录。
func (s *Service) DeleteAudited(name string, audit store.ManagementAudit) (SecretMeta, error) {
	if err := ValidateName(name); err != nil {
		return SecretMeta{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted, err := s.store.DeleteVaultSecretAudited(name, audit)
	if err != nil {
		if errors.Is(err, store.ErrVaultSecretNotFound) {
			return SecretMeta{}, ErrSecretNotFound
		}
		return SecretMeta{}, err
	}
	return metaFromRecord(deleted), nil
}

func validateSecretLength(length int) error {
	if length < security.MinRedactionSecretBytes {
		return fmt.Errorf("%w: secret value must be at least %d bytes", ErrInvalidSecret, security.MinRedactionSecretBytes)
	}
	return nil
}

func metaFromRecord(rec store.VaultSecretRecord) SecretMeta {
	return SecretMeta{
		ID:             rec.ID,
		Name:           rec.Name,
		Description:    rec.Description,
		Kind:           rec.Kind,
		Version:        rec.Version,
		AllowedHands:   rec.AllowedHands,
		handPrincipals: rec.HandPrincipals,
		AllowedHosts:   rec.AllowedHosts,
		RequireConfirm: rec.RequireConfirm,
		CreatedAt:      rec.CreatedAt,
		UpdatedAt:      rec.UpdatedAt,
	}
}

func generateSecretID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate secret ID: %w", err)
	}
	return "sec_" + hex.EncodeToString(raw[:]), nil
}

func normalizeStringList(field string, values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: %s must not contain empty values", ErrInvalidSecret, field)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}
