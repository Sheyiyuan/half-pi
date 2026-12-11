package store

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

var validFaceScopes = map[protocol.FaceScope]struct{}{
	protocol.FaceScopeModelsManage:  {},
	protocol.FaceScopeChat:          {},
	protocol.FaceScopeSessionsRead:  {},
	protocol.FaceScopeSessionsWrite: {},
	protocol.FaceScopeRunsRead:      {},
	protocol.FaceScopeRunsCancel:    {},
	protocol.FaceScopeRunsOutput:    {},
	protocol.FaceScopeApprove:       {},
	protocol.FaceScopeHandsRead:     {},
	protocol.FaceScopeHandsManage:   {},
	protocol.FaceScopeSecretsManage: {},
	protocol.FaceScopeTasksRead:     {},
	protocol.FaceScopeTasksCancel:   {},
	protocol.FaceScopePathsComplete: {},
	protocol.FaceScopeSkillsUse:     {},
	protocol.FaceScopeRulesManage:   {},
}

// FaceCredential 是带有规范权限集合的 Face 凭据。
type FaceCredential struct {
	Credential
	Scopes []protocol.FaceScope
}

// Identity 返回该凭据对应的不含秘密的 Face 身份。
func (c FaceCredential) Identity() protocol.FaceIdentity {
	return faceIdentity(c.ID, c.Label, c.Scopes)
}

// FaceIdentityByLabel 返回不含凭据秘密的 Face 身份；不存在时返回 nil。
func (s *Store) FaceIdentityByLabel(label string) (*protocol.FaceIdentity, error) {
	if err := validateCredentialLabel(label); err != nil {
		return nil, nil
	}
	return scanFaceIdentity(s.db.QueryRow(`SELECT id, label, scopes FROM face_tokens WHERE label = ?`, label))
}

// FaceIdentityByID 按数字主键返回不含凭据秘密的 Face 身份；不存在时返回 nil。
func (s *Store) FaceIdentityByID(id int64) (*protocol.FaceIdentity, error) {
	if id <= 0 {
		return nil, nil
	}
	return scanFaceIdentity(s.db.QueryRow(`SELECT id, label, scopes FROM face_tokens WHERE id = ?`, id))
}

func scanFaceIdentity(row *sql.Row) (*protocol.FaceIdentity, error) {
	var id int64
	var storedLabel, scopesJSON string
	err := row.Scan(&id, &storedLabel, &scopesJSON)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get Face identity: %w", err)
	}
	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(scopesJSON), &scopes); err != nil {
		return nil, fmt.Errorf("decode Face identity scopes: %w", err)
	}
	canonical, encoded, err := encodeFaceScopes(scopes)
	if err != nil {
		return nil, fmt.Errorf("validate Face identity scopes: %w", err)
	}
	if encoded != scopesJSON {
		return nil, fmt.Errorf("Face identity scopes are not canonical")
	}
	identity := faceIdentity(id, storedLabel, canonical)
	return &identity, nil
}

func faceIdentity(id int64, label string, scopes []protocol.FaceScope) protocol.FaceIdentity {
	return protocol.FaceIdentity{ID: strconv.FormatInt(id, 10), Label: label, Scopes: scopes, Profile: inferFaceProfile(scopes)}
}

func inferFaceProfile(scopes []protocol.FaceScope) protocol.FaceProfile {
	observer := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeHandsRead,
		protocol.FaceScopeRunsRead, protocol.FaceScopeTasksRead}
	if len(scopes) != len(observer) {
		return protocol.FaceProfileOperator
	}
	seen := make(map[protocol.FaceScope]struct{}, len(scopes))
	for _, scope := range scopes {
		seen[scope] = struct{}{}
	}
	for _, scope := range observer {
		if _, ok := seen[scope]; !ok {
			return protocol.FaceProfileOperator
		}
	}
	return protocol.FaceProfileObserver
}

// CanonicalFaceScopes 校验、去重并按字典序排列 Face scopes。
func CanonicalFaceScopes(scopes []protocol.FaceScope) ([]protocol.FaceScope, error) {
	if len(scopes) == 0 {
		return nil, fmt.Errorf("face scopes must not be empty")
	}
	seen := make(map[protocol.FaceScope]struct{}, len(scopes))
	canonical := make([]protocol.FaceScope, 0, len(scopes))
	for _, scope := range scopes {
		if _, ok := validFaceScopes[scope]; !ok {
			return nil, fmt.Errorf("unknown face scope %q", scope)
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		canonical = append(canonical, scope)
	}
	slices.Sort(canonical)
	return canonical, nil
}

// AddFaceToken 创建绑定到 label 和 scopes 的 Face 凭据。
func (s *Store) AddFaceToken(label string, scopes []protocol.FaceScope) (*FaceCredential, error) {
	credential, err := GenerateCredential(label)
	if err != nil {
		return nil, err
	}
	canonical, encoded, err := encodeFaceScopes(scopes)
	if err != nil {
		return nil, err
	}
	result, err := s.db.Exec(
		`INSERT INTO face_tokens (label, token, application_key, scopes) VALUES (?, ?, ?, ?)`,
		credential.Label, credential.Token, credential.ApplicationKey, encoded,
	)
	if err != nil {
		return nil, fmt.Errorf("add face token: %w", err)
	}
	credential.ID, err = result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read face token ID: %w", err)
	}
	face, err := s.faceTokenByLabel(label)
	if err != nil {
		return nil, fmt.Errorf("read added face token: %w", err)
	}
	face.Scopes = canonical
	return face, nil
}

// ListFaceTokens 返回全部 Face 凭据及其规范权限。
func (s *Store) ListFaceTokens() ([]FaceCredential, error) {
	rows, err := s.db.Query(
		`SELECT id, label, token, application_key, scopes, created_at FROM face_tokens ORDER BY id`,
	)
	if err != nil {
		return nil, fmt.Errorf("list face tokens: %w", err)
	}
	defer rows.Close()

	var tokens []FaceCredential
	for rows.Next() {
		token, err := scanFaceCredential(rows)
		if err != nil {
			return nil, fmt.Errorf("scan face token: %w", err)
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list face tokens: %w", err)
	}
	return tokens, nil
}

// RemoveFaceToken 按 ID 删除 Face 凭据。
func (s *Store) RemoveFaceToken(id int64) error {
	return removeCredential(s.db, "face_tokens", "id", id, "face token")
}

// RemoveFaceTokenByLabel 按 label 删除 Face 凭据。
func (s *Store) RemoveFaceTokenByLabel(label string) error {
	if err := validateCredentialLabel(label); err != nil {
		return err
	}
	return removeCredential(s.db, "face_tokens", "label", label, "face token")
}

// AuthenticateFaceToken 验证 label 和 token，并返回绑定的 Face 凭据及 scopes。
func (s *Store) AuthenticateFaceToken(label, token string) (*FaceCredential, error) {
	if err := validateCredentialLabel(label); err != nil {
		return nil, fmt.Errorf("authentication failed")
	}
	if err := validateCredentialSecret("token", token); err != nil {
		return nil, fmt.Errorf("authentication failed")
	}
	credential, err := s.faceTokenByLabel(label)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("authentication failed")
		}
		return nil, fmt.Errorf("authenticate face token: %w", err)
	}
	if !credentialMatches(credential.Label, credential.Token, label, token) {
		return nil, fmt.Errorf("authentication failed")
	}
	return credential, nil
}

// FaceAuthByToken 验证 Bearer token，并返回绑定的 Face 凭据及 scopes。
func (s *Store) FaceAuthByToken(token string) (*FaceCredential, error) {
	if err := validateCredentialSecret("token", token); err != nil {
		return nil, fmt.Errorf("authentication failed")
	}
	rows, err := s.db.Query(`SELECT id, label, token, application_key, scopes, created_at FROM face_tokens`)
	if err != nil {
		return nil, fmt.Errorf("query Face credentials: %w", err)
	}
	defer rows.Close()
	var match faceCredentialRow
	found := 0
	// 对每一行做等长比较，扫描时间不随匹配位置变化。
	for rows.Next() {
		row, err := readFaceCredentialRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan Face credential: %w", err)
		}
		equal := subtle.ConstantTimeCompare([]byte(row.credential.Token), []byte(token))
		if equal == 1 {
			match = row
		}
		found |= equal
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read Face credentials: %w", err)
	}
	if found != 1 {
		return nil, fmt.Errorf("authentication failed")
	}
	credential, err := match.decode()
	if err != nil {
		return nil, fmt.Errorf("decode matched Face credential: %w", err)
	}
	return &credential, nil
}

func (s *Store) faceTokenByLabel(label string) (*FaceCredential, error) {
	row := s.db.QueryRow(
		`SELECT id, label, token, application_key, scopes, created_at FROM face_tokens WHERE label = ?`, label,
	)
	credential, err := scanFaceCredential(row)
	if err != nil {
		return nil, err
	}
	return &credential, nil
}

func scanFaceCredential(scanner credentialScanner) (FaceCredential, error) {
	row, err := readFaceCredentialRow(scanner)
	if err != nil {
		return FaceCredential{}, err
	}
	return row.decode()
}

type faceCredentialRow struct {
	credential            FaceCredential
	scopesJSON, createdAt string
}

func readFaceCredentialRow(scanner credentialScanner) (faceCredentialRow, error) {
	var row faceCredentialRow
	err := scanner.Scan(&row.credential.ID, &row.credential.Label, &row.credential.Token,
		&row.credential.ApplicationKey, &row.scopesJSON, &row.createdAt)
	return row, err
}

func (r faceCredentialRow) decode() (FaceCredential, error) {
	credential := r.credential
	parsed, err := validateCredentialRecord(credential.Credential, r.createdAt)
	if err != nil {
		return FaceCredential{}, err
	}
	credential.CreatedAt = parsed

	var scopes []protocol.FaceScope
	if err := json.Unmarshal([]byte(r.scopesJSON), &scopes); err != nil {
		return FaceCredential{}, fmt.Errorf("invalid face scopes JSON: %w", err)
	}
	canonical, encoded, err := encodeFaceScopes(scopes)
	if err != nil {
		return FaceCredential{}, err
	}
	if encoded != r.scopesJSON {
		return FaceCredential{}, fmt.Errorf("face scopes are not canonical")
	}
	credential.Scopes = canonical
	return credential, nil
}

func encodeFaceScopes(scopes []protocol.FaceScope) ([]protocol.FaceScope, string, error) {
	canonical, err := CanonicalFaceScopes(scopes)
	if err != nil {
		return nil, "", err
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return nil, "", fmt.Errorf("encode face scopes: %w", err)
	}
	return canonical, string(encoded), nil
}
