package local

import (
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

type deviceSecrets struct {
	payloads []protocol.TransientSecret
	values   map[string]vault.ResolvedSecret
	redactor *security.SecretRedactor
}

func resolveDeviceSecrets(refs []tools.ExecSecretRef, resolve func(tools.ExecSecretRef) (vault.ResolvedSecret, error)) (secrets deviceSecrets, err error) {
	if len(refs) == 0 {
		return secrets, nil
	}
	if len(refs) > tools.MaxExecSecretMappings {
		return secrets, fmt.Errorf("密钥映射数不能超过 %d", tools.MaxExecSecretMappings)
	}
	defer func() {
		if err != nil {
			secrets.zero()
		}
	}()
	secrets.values = make(map[string]vault.ResolvedSecret, len(refs))
	secrets.payloads = make([]protocol.TransientSecret, 0, len(refs))
	remaining := tools.MaxExecSecretBytes
	for _, ref := range refs {
		secret, found := secrets.values[ref.SecretName]
		if !found {
			secret, err = resolve(ref)
			if err != nil {
				return secrets, fmt.Errorf("解析密钥 %q 失败: %w", ref.SecretName, err)
			}
			secrets.values[ref.SecretName] = secret
		}
		if secret.Meta.Kind != ref.Kind {
			return secrets, fmt.Errorf("密钥 %q 类型为 %q，不能作为 %q 注入", ref.SecretName, secret.Meta.Kind, ref.Kind)
		}
		if len(secret.Value) > remaining {
			return secrets, fmt.Errorf("注入密钥总大小不能超过 %d 字节", tools.MaxExecSecretBytes)
		}
		remaining -= len(secret.Value)
		secrets.payloads = append(secrets.payloads, protocol.TransientSecret{
			EnvName: ref.EnvName, SecretName: ref.SecretName, Kind: ref.Kind, Value: secret.Value,
		})
	}
	redactionList := make([]security.RedactionSecret, 0, len(secrets.values))
	for name, secret := range secrets.values {
		redactionList = append(redactionList, security.RedactionSecret{Name: name, Value: secret.Value})
	}
	secrets.redactor = security.NewSecretRedactor(redactionList)
	return secrets, nil
}

func (s *deviceSecrets) zero() {
	for _, secret := range s.values {
		secret.Zero()
	}
	s.values = nil
	s.payloads = nil
}
