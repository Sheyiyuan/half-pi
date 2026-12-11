package management

import (
	"errors"
	"slices"
	"strconv"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

// MaxSecretInputBytes 限制管理面接收的单个密钥值或候选值的明文字节数。
const MaxSecretInputBytes = 1 << 20

// SecretSetParams 描述通过管理面写入或轮换保险箱密钥的参数。
type SecretSetParams struct {
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	Value          []byte   `json:"value_base64"`
	AllowedHands   []string `json:"allowed_hands,omitempty"`
	AllowedHosts   []string `json:"allowed_hosts,omitempty"`
	RequireConfirm *bool    `json:"require_confirm,omitempty"`
}

// SecretVerifyParams 描述通过管理面核验密钥候选值的参数。
type SecretVerifyParams struct {
	Name      string `json:"name"`
	Candidate []byte `json:"candidate_base64"`
}

// SecretVerifyResult 返回密钥核验结果，永不包含明文。
type SecretVerifyResult struct {
	Name    string `json:"name"`
	Matched bool   `json:"matched"`
}

// SecretRemoveParams 描述通过管理面删除密钥的参数。
type SecretRemoveParams struct {
	Name string `json:"name"`
}

// SecretRemoveResult 返回已删除密钥的无秘密摘要。
type SecretRemoveResult struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SetVault 绑定保险箱服务实例，并清除此前的初始化错误状态。
func (s *Service) SetVault(v *vault.Service) {
	s.rtMu.Lock()
	s.vault = v
	s.vaultErr = nil
	s.rtMu.Unlock()
}

// SetVaultError 记录保险箱初始化失败原因，使密钥管理接口严格 fail closed。
func (s *Service) SetVaultError(err error) {
	s.rtMu.Lock()
	s.vault = nil
	s.vaultErr = err
	s.rtMu.Unlock()
}

func (s *Service) activeVault() (*vault.Service, *Error) {
	s.rtMu.RLock()
	v := s.vault
	initErr := s.vaultErr
	s.rtMu.RUnlock()
	if v != nil {
		return v, nil
	}
	if initErr != nil {
		return nil, wrap("vault_unavailable", "vault is unavailable: "+initErr.Error(), initErr)
	}
	return nil, errorf("vault_unavailable", "vault is not initialized")
}

// SetSecret 写入或轮换一条保险箱密钥，并记录无秘密管理审计。
func (s *Service) SetSecret(meta RequestMeta, params SecretSetParams) (vault.SecretMeta, error) {
	if len(params.Value) > MaxSecretInputBytes {
		return vault.SecretMeta{}, errorf("invalid_argument", "secret value exceeds maximum size of %d bytes", MaxSecretInputBytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	kind := params.Kind
	if kind == "" {
		kind = vault.KindEnv
	}
	audit := s.audit(meta, "secret.set", "secret", "", params.Name)
	if authErr := s.authorizeFaceSecrets(meta); authErr != nil {
		if auditErr := s.auditFailure(audit, authErr.Code, authErr); auditErr != nil {
			return vault.SecretMeta{}, wrap("internal", "write failure audit", auditErr)
		}
		return vault.SecretMeta{}, authErr
	}
	v, vaultErr := s.activeVault()
	if vaultErr != nil {
		if auditErr := s.auditFailure(audit, vaultErr.Code, vaultErr); auditErr != nil {
			return vault.SecretMeta{}, wrap("internal", "write failure audit", auditErr)
		}
		return vault.SecretMeta{}, vaultErr
	}

	saved, err := v.SetAudited(vault.SetInput{
		Name:           params.Name,
		Description:    params.Description,
		Kind:           kind,
		Value:          params.Value,
		AllowedHands:   params.AllowedHands,
		AllowedHosts:   params.AllowedHosts,
		RequireConfirm: params.RequireConfirm,
	}, audit)
	if err != nil {
		failure := mapVaultError(err, "set secret")
		if auditErr := s.auditFailure(audit, failure.Code, failure); auditErr != nil {
			return vault.SecretMeta{}, wrap("internal", "write failure audit", auditErr)
		}
		return vault.SecretMeta{}, failure
	}
	return saved, nil
}

// ListSecrets 返回全部保险箱密钥的无秘密元数据清单。
func (s *Service) ListSecrets(meta RequestMeta) ([]vault.SecretMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if authErr := s.authorizeFaceSecrets(meta); authErr != nil {
		return nil, authErr
	}
	v, vaultErr := s.activeVault()
	if vaultErr != nil {
		return nil, vaultErr
	}
	list, err := v.List()
	if err != nil {
		return nil, wrap("internal", "list vault secrets", err)
	}
	return list, nil
}

// VerifySecret 以恒定时间核验候选值是否匹配指定密钥，并写入无秘密审计。
func (s *Service) VerifySecret(meta RequestMeta, name string, candidate []byte) (SecretVerifyResult, error) {
	if len(candidate) > MaxSecretInputBytes {
		return SecretVerifyResult{}, errorf("invalid_argument", "secret candidate exceeds maximum size of %d bytes", MaxSecretInputBytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	audit := s.audit(meta, "secret.verify", "secret", "", name)
	if authErr := s.authorizeFaceSecrets(meta); authErr != nil {
		if auditErr := s.auditFailure(audit, authErr.Code, authErr); auditErr != nil {
			return SecretVerifyResult{}, wrap("internal", "write failure audit", auditErr)
		}
		return SecretVerifyResult{}, authErr
	}
	v, vaultErr := s.activeVault()
	if vaultErr != nil {
		if auditErr := s.auditFailure(audit, vaultErr.Code, vaultErr); auditErr != nil {
			return SecretVerifyResult{}, wrap("internal", "write failure audit", auditErr)
		}
		return SecretVerifyResult{}, vaultErr
	}

	matched, err := v.Verify(name, candidate)
	if err != nil {
		failure := mapVaultError(err, "verify secret")
		if auditErr := s.auditFailure(audit, failure.Code, failure); auditErr != nil {
			return SecretVerifyResult{}, wrap("internal", "write failure audit", auditErr)
		}
		return SecretVerifyResult{}, failure
	}

	audit.Status = "succeeded"
	if matched {
		audit.Message = "matched"
	} else {
		audit.Message = "unmatched"
	}
	if err := s.store.AddManagementAudit(audit); err != nil {
		return SecretVerifyResult{}, wrap("internal", "write verify audit", err)
	}
	return SecretVerifyResult{Name: name, Matched: matched}, nil
}

// RemoveSecret 删除指定名称的保险箱密钥，并记录无秘密管理审计。
func (s *Service) RemoveSecret(meta RequestMeta, name string) (SecretRemoveResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	audit := s.audit(meta, "secret.remove", "secret", "", name)
	if authErr := s.authorizeFaceSecrets(meta); authErr != nil {
		if auditErr := s.auditFailure(audit, authErr.Code, authErr); auditErr != nil {
			return SecretRemoveResult{}, wrap("internal", "write failure audit", auditErr)
		}
		return SecretRemoveResult{}, authErr
	}
	v, vaultErr := s.activeVault()
	if vaultErr != nil {
		if auditErr := s.auditFailure(audit, vaultErr.Code, vaultErr); auditErr != nil {
			return SecretRemoveResult{}, wrap("internal", "write failure audit", auditErr)
		}
		return SecretRemoveResult{}, vaultErr
	}

	removed, err := v.DeleteAudited(name, audit)
	if err != nil {
		failure := mapVaultError(err, "remove secret")
		if auditErr := s.auditFailure(audit, failure.Code, failure); auditErr != nil {
			return SecretRemoveResult{}, wrap("internal", "write failure audit", auditErr)
		}
		return SecretRemoveResult{}, failure
	}
	return SecretRemoveResult{ID: removed.ID, Name: removed.Name}, nil
}

func (s *Service) authorizeFaceSecrets(meta RequestMeta) *Error {
	if meta.Source != SourceFace {
		return nil
	}
	id, err := strconv.ParseInt(meta.FacePrincipalID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != meta.FacePrincipalID {
		return errorf("forbidden", "face principal lacks %s scope", protocol.FaceScopeSecretsManage)
	}
	identity, err := s.store.FaceIdentityByID(id)
	if err != nil {
		return wrap("internal", "verify face principal scopes", err)
	}
	if identity == nil || !slices.Contains(identity.Scopes, protocol.FaceScopeSecretsManage) {
		return errorf("forbidden", "face principal lacks %s scope", protocol.FaceScopeSecretsManage)
	}
	return nil
}

func mapVaultError(err error, fallbackMsg string) *Error {
	switch {
	case errors.Is(err, store.ErrSecretManagementForbidden):
		return wrap("forbidden", err.Error(), err)
	case errors.Is(err, vault.ErrInvalidSecret):
		return wrap("invalid_argument", err.Error(), err)
	case errors.Is(err, vault.ErrSecretNotFound), errors.Is(err, store.ErrVaultSecretNotFound):
		return wrap("not_found", "secret not found", err)
	case errors.Is(err, store.ErrVaultSecretConflict):
		return wrap("conflict", "secret version conflict", err)
	case errors.Is(err, vault.ErrHandNotAllowed):
		return wrap("forbidden", err.Error(), err)
	default:
		return wrap("internal", fallbackMsg+": "+err.Error(), err)
	}
}
