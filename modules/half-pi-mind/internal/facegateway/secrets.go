package facegateway

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

const (
	secretVerifyWindow      = 60 * time.Second
	secretVerifyMaxAttempts = 5
	secretVerifyMaxEntries  = 1024
)

type secretVerifyKey struct {
	principalID string
	secretName  string
}

type secretVerifyLimiter struct {
	mu          sync.Mutex
	window      time.Duration
	maxAttempts int
	maxEntries  int
	now         func() time.Time
	attempts    map[secretVerifyKey][]time.Time
}

func newSecretVerifyLimiter() *secretVerifyLimiter {
	return &secretVerifyLimiter{
		window:      secretVerifyWindow,
		maxAttempts: secretVerifyMaxAttempts,
		maxEntries:  secretVerifyMaxEntries,
		now:         time.Now,
		attempts:    make(map[secretVerifyKey][]time.Time),
	}
}

func (l *secretVerifyLimiter) allow(principalID, secretName string) bool {
	if l == nil {
		return true
	}
	now := l.now().UTC()
	cutoff := now.Add(-l.window)
	key := secretVerifyKey{principalID: principalID, secretName: secretName}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.attempts[key]; !exists && len(l.attempts) >= l.maxEntries {
		l.pruneOrEvictLocked(cutoff)
	}

	recent := l.attempts[key][:0]
	for _, ts := range l.attempts[key] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= l.maxAttempts {
		l.attempts[key] = recent
		return false
	}
	recent = append(recent, now)
	l.attempts[key] = recent
	return true
}

func (l *secretVerifyLimiter) pruneOrEvictLocked(cutoff time.Time) {
	var oldestKey secretVerifyKey
	var oldestTime time.Time
	hasOldest := false
	for k, timestamps := range l.attempts {
		kept := timestamps[:0]
		for _, ts := range timestamps {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) == 0 {
			delete(l.attempts, k)
			continue
		}
		l.attempts[k] = kept
		if !hasOldest || kept[len(kept)-1].Before(oldestTime) {
			oldestKey = k
			oldestTime = kept[len(kept)-1]
			hasOldest = true
		}
	}
	if len(l.attempts) >= l.maxEntries && hasOldest {
		delete(l.attempts, oldestKey)
	}
}

func (g *Gateway) handleSecretCommand(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	meta := decodeMeta(env.Payload)
	if !g.requireFeature(state, meta, protocol.FaceFeatureSecrets) {
		return
	}
	if !g.requireScope(state, identity, meta, protocol.FaceScopeSecretsManage) {
		return
	}
	svc := g.managementService()
	if svc == nil {
		g.sendError(state, meta, protocol.FaceErrorInternal, "Secret management is unavailable", false)
		return
	}
	reqMeta := management.RequestMeta{
		RequestID:       meta.RequestID,
		Source:          management.SourceFace,
		Actor:           identity.Label,
		FacePrincipalID: identity.ID,
	}

	switch env.Type {
	case protocol.TypeFaceSecretList:
		items, err := svc.ListSecrets(reqMeta)
		if err != nil {
			code, msg := secretManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		out := make([]protocol.FaceSecretMeta, 0, len(items))
		for _, item := range items {
			out = append(out, faceSecretMeta(item))
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationSecretList, 0) {
			g.sendResult(state, meta, protocol.FaceOperationSecretList, protocol.FaceSecretListResult{
				Secrets: out,
			})
		}

	case protocol.TypeFaceSecretUpsert:
		request, _ := protocol.DecodePayload[protocol.FaceSecretUpsert](&env)
		valueBytes, err := decodeSecretInput(request.Value, request.ValueBase64)
		defer security.ZeroBytes(valueBytes)
		if err != nil {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, err.Error(), false)
			return
		}
		saved, err := svc.SetSecret(reqMeta, management.SecretSetParams{
			Name:           strings.TrimSpace(request.Name),
			Description:    request.Description,
			Kind:           request.Kind,
			Value:          valueBytes,
			AllowedHands:   request.AllowedHands,
			RequireConfirm: request.RequireConfirm,
		})
		if err != nil {
			code, msg := secretManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationSecretUpsert, 0) {
			g.sendResult(state, meta, protocol.FaceOperationSecretUpsert, protocol.FaceSecretUpsertResult{
				Secret: faceSecretMeta(saved),
			})
		}

	case protocol.TypeFaceSecretVerify:
		request, _ := protocol.DecodePayload[protocol.FaceSecretVerify](&env)
		name := strings.TrimSpace(request.Name)
		if !g.secretVerifyLimiter.allow(identity.ID, name) {
			g.sendError(state, meta, protocol.FaceErrorRateLimited, "Secret verification rate limit exceeded", true)
			return
		}
		candidateBytes, err := decodeSecretInput(request.Candidate, request.CandidateBase64)
		defer security.ZeroBytes(candidateBytes)
		if err != nil {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, err.Error(), false)
			return
		}
		verified, err := svc.VerifySecret(reqMeta, name, candidateBytes)
		if err != nil {
			code, msg := secretManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationSecretVerify, 0) {
			g.sendResult(state, meta, protocol.FaceOperationSecretVerify, protocol.FaceSecretVerifyResult{
				Name:    verified.Name,
				Matched: verified.Matched,
			})
		}

	case protocol.TypeFaceSecretDelete:
		request, _ := protocol.DecodePayload[protocol.FaceSecretDelete](&env)
		removed, err := svc.RemoveSecret(reqMeta, strings.TrimSpace(request.Name))
		if err != nil {
			code, msg := secretManageError(err)
			g.sendError(state, meta, code, msg, false)
			return
		}
		if g.sendAccepted(state, meta, protocol.FaceOperationSecretDelete, 0) {
			g.sendResult(state, meta, protocol.FaceOperationSecretDelete, protocol.FaceSecretDeleteResult{
				Name:    removed.Name,
				Deleted: true,
			})
		}
	}
}

func decodeSecretInput(plain, b64 string) ([]byte, error) {
	if plain != "" {
		return []byte(plain), nil
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		security.ZeroBytes(decoded)
		return nil, err
	}
	return decoded, nil
}

func faceSecretMeta(meta vault.SecretMeta) protocol.FaceSecretMeta {
	hands := make([]string, 0, len(meta.AllowedHands))
	hands = append(hands, meta.AllowedHands...)
	return protocol.FaceSecretMeta{
		ID:             meta.ID,
		Name:           meta.Name,
		Description:    meta.Description,
		Kind:           meta.Kind,
		Version:        meta.Version,
		AllowedHands:   hands,
		RequireConfirm: meta.RequireConfirm,
		CreatedAt:      meta.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:      meta.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func secretManageError(err error) (protocol.FaceErrorCode, string) {
	var mgmtErr *management.Error
	if errors.As(err, &mgmtErr) {
		switch mgmtErr.Code {
		case "invalid_argument":
			return protocol.FaceErrorInvalidRequest, mgmtErr.Error()
		case "conflict":
			return protocol.FaceErrorConflict, mgmtErr.Error()
		case "not_found":
			return protocol.FaceErrorInvalidRequest, mgmtErr.Error()
		case "forbidden":
			return protocol.FaceErrorForbidden, mgmtErr.Error()
		case "vault_unavailable":
			return protocol.FaceErrorInternal, "Secret vault is unavailable"
		}
	}
	return protocol.FaceErrorInternal, "Secret management operation failed"
}
