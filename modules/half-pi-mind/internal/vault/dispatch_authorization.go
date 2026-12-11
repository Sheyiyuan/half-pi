package vault

import (
	"context"
	"errors"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

type dispatchAuthorizationKey struct{}

// DispatchAuthorization 将一次冻结调用的密钥句柄绑定到目标凭据和已审查的密钥版本。
type DispatchAuthorization struct {
	handID      string
	principalID string
	bindings    map[string]SecretMeta
}

// WithDispatchAuthorization 为一次远程调用建立隔离的密钥授权上下文。
func WithDispatchAuthorization(ctx context.Context, handID, principalID string) (context.Context, *DispatchAuthorization) {
	dispatch := &DispatchAuthorization{handID: handID, principalID: principalID}
	return context.WithValue(ctx, dispatchAuthorizationKey{}, dispatch), dispatch
}

// BindDispatchAuthorization 校验冻结的密钥引用，并保存决定本次审批的元数据版本。
func (s *Service) BindDispatchAuthorization(ctx context.Context, handID string, refs []tools.ExecSecretRef) ([]string, error) {
	dispatch, _ := ctx.Value(dispatchAuthorizationKey{}).(*DispatchAuthorization)
	if dispatch == nil || handID == "" || dispatch.handID != handID || dispatch.principalID == "" || dispatch.bindings != nil {
		return nil, errors.New("secret call requires an authenticated Hand dispatch context")
	}
	bindings := make(map[string]SecretMeta, len(refs))
	var confirmations []string
	for _, ref := range refs {
		meta, found := bindings[ref.SecretName]
		if !found {
			var err error
			meta, err = s.GetMeta(ref.SecretName)
			if err != nil {
				return nil, fmt.Errorf("look up secret %q: %w", ref.SecretName, err)
			}
			if !meta.AllowsHand(dispatch.handID, dispatch.principalID) {
				return nil, fmt.Errorf("%w: secret %q on Hand %q", ErrHandNotAllowed, ref.SecretName, handID)
			}
			if meta.RequireConfirm {
				confirmations = append(confirmations, "vault:"+ref.SecretName)
			}
			bindings[ref.SecretName] = meta
		}
		if meta.Kind != ref.Kind {
			return nil, fmt.Errorf("secret %q is of kind %q, expected %q", ref.SecretName, meta.Kind, ref.Kind)
		}
	}
	dispatch.bindings = bindings
	return confirmations, nil
}

// Resolve 校验冻结授权中的密钥身份和版本后解密，供获批调用派发。
func (d *DispatchAuthorization) Resolve(s *Service, ref tools.ExecSecretRef) (ResolvedSecret, error) {
	meta, ok := d.bindings[ref.SecretName]
	if s == nil || !ok || meta.Kind != ref.Kind {
		return ResolvedSecret{}, fmt.Errorf("secret %q has no matching frozen authorization", ref.SecretName)
	}
	return s.ResolveForHand(ref.SecretName, d.handID, d.principalID, meta.ID, meta.Version)
}
