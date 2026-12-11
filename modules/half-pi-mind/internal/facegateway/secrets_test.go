package facegateway

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func attachTestVault(t *testing.T, fixture *gatewayFixture, mgmt *management.Service) {
	t.Helper()
	key := make([]byte, vault.MasterKeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(fixture.store, key)
	if err != nil {
		t.Fatal(err)
	}
	mgmt.SetVault(v)
}

func TestFaceSecretsFeatureAndScopeGating(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	adminID := registerTestChatIdentity(t, fixture, "secret-admin", protocol.FaceScopeSecretsManage)
	observerID := registerTestChatIdentity(t, fixture, "secret-observer")
	admin := newGatewayTestConnection(32, adminID)
	observer := newGatewayTestConnection(32, observerID)

	dispatch := func(state *connection, identity protocol.FaceIdentity, typ string, body any) {
		t.Helper()
		env := commandEnvelope(t, typ, body)
		if err := protocol.ValidateFacePayload(typ, env.Payload); err != nil {
			t.Fatal(err)
		}
		fixture.gateway.handleCommand(state, identity, env)
	}
	expectError := func(state *connection, code protocol.FaceErrorCode) {
		t.Helper()
		if got := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); got.Code != code {
			t.Fatalf("error = %+v, want %s", got, code)
		}
	}

	// managementService 未注入时，即使请求 secrets.v1 也不得广播该能力。
	dispatch(admin, adminID, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap-without-mgmt",
		AcceptFeatures: []string{string(protocol.FaceFeatureSecrets)},
	})
	caps := modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")
	if slices.Contains(caps.Features, protocol.FaceFeatureSecrets) {
		t.Fatalf("secrets.v1 advertised without managementService: %+v", caps.Features)
	}
	if slices.Contains(caps.Identity.Scopes, protocol.FaceScopeSecretsManage) {
		t.Fatalf("face:secrets:manage should be hidden when feature is not negotiated: %+v", caps.Identity.Scopes)
	}

	mgmt := management.New(fixture.store, fixture.hub, management.Runtime{Mode: "test"})
	attachTestVault(t, fixture, mgmt)
	fixture.gateway.SetManagementService(mgmt)

	// 未协商 secrets.v1 前所有命令均应返回 invalid_request。
	for _, tc := range []struct {
		typ string
		cmd any
	}{
		{protocol.TypeFaceSecretList, protocol.FaceSecretList{RequestID: "unneg-list"}},
		{protocol.TypeFaceSecretUpsert, protocol.FaceSecretUpsert{RequestID: "unneg-upsert", Name: "api_key", Kind: "env", Value: "secret-123"}},
		{protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{RequestID: "unneg-verify", Name: "api_key", Candidate: "secret-123"}},
		{protocol.TypeFaceSecretDelete, protocol.FaceSecretDelete{RequestID: "unneg-del", Name: "api_key"}},
	} {
		dispatch(admin, adminID, tc.typ, tc.cmd)
		expectError(admin, protocol.FaceErrorInvalidRequest)
	}

	// 协商后：admin 拥有 secrets.v1 与 face:secrets:manage；observer 调用被 forbidden 拒绝。
	dispatch(admin, adminID, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap-admin",
		AcceptFeatures: []string{string(protocol.FaceFeatureSecrets)},
	})
	adminCaps := modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")
	if !slices.Contains(adminCaps.Features, protocol.FaceFeatureSecrets) || !slices.Contains(adminCaps.Identity.Scopes, protocol.FaceScopeSecretsManage) {
		t.Fatalf("admin capabilities = %+v", adminCaps)
	}

	dispatch(observer, observerID, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap-observer",
		AcceptFeatures: []string{string(protocol.FaceFeatureSecrets)},
	})
	_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, observer, protocol.FaceOperationCapabilitiesGet, "")

	for _, tc := range []struct {
		typ string
		cmd any
	}{
		{protocol.TypeFaceSecretList, protocol.FaceSecretList{RequestID: "obs-list"}},
		{protocol.TypeFaceSecretUpsert, protocol.FaceSecretUpsert{RequestID: "obs-upsert", Name: "api_key", Kind: "env", Value: "secret-123"}},
		{protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{RequestID: "obs-verify", Name: "api_key", Candidate: "secret-123"}},
		{protocol.TypeFaceSecretDelete, protocol.FaceSecretDelete{RequestID: "obs-del", Name: "api_key"}},
	} {
		dispatch(observer, observerID, tc.typ, tc.cmd)
		expectError(observer, protocol.FaceErrorForbidden)
	}
}

func TestFaceSecretsRechecksPrincipalBeforeExecution(t *testing.T) {
	for _, change := range []string{"scope downgraded", "credential replaced"} {
		t.Run(change, func(t *testing.T) {
			fixture := newGatewayFixture(t, 32)
			mgmt := management.New(fixture.store, fixture.hub, management.Runtime{})
			attachTestVault(t, fixture, mgmt)
			fixture.gateway.SetManagementService(mgmt)

			identity := registerTestChatIdentity(t, fixture, "secret-operator", protocol.FaceScopeSecretsManage)
			state := newGatewayTestConnection(32, identity)
			dispatch := func(typ string, body any) {
				t.Helper()
				fixture.gateway.handleCommand(state, identity, commandEnvelope(t, typ, body))
			}
			dispatch(protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
				RequestID:      "cap",
				AcceptFeatures: []string{string(protocol.FaceFeatureSecrets)},
			})
			_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, state, protocol.FaceOperationCapabilitiesGet, "")

			localMeta := management.RequestMeta{RequestID: "local-secret-set", Source: management.SourceIPC, Actor: "test"}
			if _, err := mgmt.SetSecret(localMeta, management.SecretSetParams{
				Name:  "existing_key",
				Kind:  vault.KindEnv,
				Value: []byte("top-secret-value"),
			}); err != nil {
				t.Fatal(err)
			}

			localMeta.RequestID = "local-face-change"
			switch change {
			case "scope downgraded":
				if _, err := mgmt.UpdateFace(localMeta, "id", identity.ID, []protocol.FaceScope{protocol.FaceScopeSessionsRead}); err != nil {
					t.Fatal(err)
				}
			case "credential replaced":
				if _, err := mgmt.RemoveFace(localMeta, "id", identity.ID); err != nil {
					t.Fatal(err)
				}
				localMeta.RequestID = "local-face-replacement"
				if _, err := mgmt.AddFace(localMeta, identity.Label, identity.Scopes); err != nil {
					t.Fatal(err)
				}
			}

			for _, tc := range []struct {
				typ string
				cmd any
			}{
				{protocol.TypeFaceSecretList, protocol.FaceSecretList{RequestID: "stale-list"}},
				{protocol.TypeFaceSecretUpsert, protocol.FaceSecretUpsert{RequestID: "stale-upsert", Name: "new_key", Kind: "env", Value: "secret-123"}},
				{protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{RequestID: "stale-verify", Name: "existing_key", Candidate: "top-secret-value"}},
				{protocol.TypeFaceSecretDelete, protocol.FaceSecretDelete{RequestID: "stale-del", Name: "existing_key"}},
			} {
				dispatch(tc.typ, tc.cmd)
				if got := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); got.Code != protocol.FaceErrorForbidden {
					t.Fatalf("%s error = %+v, want forbidden", tc.typ, got)
				}
			}
			secrets, err := mgmt.ListSecrets(management.RequestMeta{Source: management.SourceIPC, Actor: "test"})
			if err != nil || len(secrets) != 1 || secrets[0].Name != "existing_key" {
				t.Fatalf("secrets after stale operations = %+v, %v", secrets, err)
			}
		})
	}
}

func TestFaceSecretsLifecycleBinaryAndZeroPlaintextAudit(t *testing.T) {
	fixture := newGatewayFixture(t, 64)
	mgmt := management.New(fixture.store, fixture.hub, management.Runtime{Mode: "test"})
	attachTestVault(t, fixture, mgmt)
	fixture.gateway.SetManagementService(mgmt)

	localMeta := management.RequestMeta{RequestID: "add-hand", Source: management.SourceIPC, Actor: "test"}
	if _, err := mgmt.AddHand(localMeta, "gpu-box"); err != nil {
		t.Fatal(err)
	}

	adminID := registerTestChatIdentity(t, fixture, "secret-operator", protocol.FaceScopeSecretsManage)
	admin := newGatewayTestConnection(64, adminID)
	dispatch := func(typ string, body any) {
		t.Helper()
		env := commandEnvelope(t, typ, body)
		if err := protocol.ValidateFacePayload(typ, env.Payload); err != nil {
			t.Fatal(err)
		}
		fixture.gateway.handleCommand(admin, adminID, env)
	}

	dispatch(protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap",
		AcceptFeatures: []string{string(protocol.FaceFeatureSecrets)},
	})
	_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")

	// 1. 初始列表为空，allowed_hands / secrets 均不为 null。
	dispatch(protocol.TypeFaceSecretList, protocol.FaceSecretList{RequestID: "list-0"})
	list0 := modelCommandResult[protocol.FaceSecretListResult](t, admin, protocol.FaceOperationSecretList, "")
	if list0.Secrets == nil || len(list0.Secrets) != 0 {
		t.Fatalf("initial list = %+v", list0)
	}

	// 2. 写入 UTF-8 env 密钥（不回显明文，allowed_hands 序列化为 []）。
	const plainSecret = "sk-live-super-secret-token-999"
	dispatch(protocol.TypeFaceSecretUpsert, protocol.FaceSecretUpsert{
		RequestID:   "upsert-env",
		Name:        "api_token",
		Description: "prod token",
		Kind:        "env",
		Value:       plainSecret,
	})
	upserted := modelCommandResult[protocol.FaceSecretUpsertResult](t, admin, protocol.FaceOperationSecretUpsert, "")
	if upserted.Secret.Name != "api_token" || upserted.Secret.Version != 1 || !upserted.Secret.RequireConfirm {
		t.Fatalf("upserted = %+v", upserted)
	}
	rawUpsert, _ := json.Marshal(upserted)
	if strings.Contains(string(rawUpsert), plainSecret) {
		t.Fatalf("upsert response leaked plaintext: %s", string(rawUpsert))
	}
	if !strings.Contains(string(rawUpsert), `"allowed_hands":[]`) {
		t.Fatalf("expected allowed_hands:[], got %s", string(rawUpsert))
	}

	// 3. 写入二进制 base64 file 密钥并绑定 Hand。
	binarySecret := []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0xfe, 0xff}
	requireConfirmFalse := false
	dispatch(protocol.TypeFaceSecretUpsert, protocol.FaceSecretUpsert{
		RequestID:      "upsert-bin",
		Name:           "tls_cert",
		Kind:           "file",
		ValueBase64:    base64.StdEncoding.EncodeToString(binarySecret),
		AllowedHands:   []string{"gpu-box"},
		RequireConfirm: &requireConfirmFalse,
	})
	upsertedBin := modelCommandResult[protocol.FaceSecretUpsertResult](t, admin, protocol.FaceOperationSecretUpsert, "")
	if upsertedBin.Secret.Name != "tls_cert" || upsertedBin.Secret.Kind != "file" || upsertedBin.Secret.RequireConfirm || !slices.Equal(upsertedBin.Secret.AllowedHands, []string{"gpu-box"}) {
		t.Fatalf("upsertedBin = %+v", upsertedBin)
	}

	// 4. 校验长度不足 6 字节被拒绝（即使跳过前端校验直接发给网关）。
	fixture.gateway.handleCommand(admin, adminID, commandEnvelope(t, protocol.TypeFaceSecretUpsert, protocol.FaceSecretUpsert{
		RequestID: "short-secret",
		Name:      "short_key",
		Kind:      "env",
		Value:     "12345",
	}))
	if errResp := nextPayload[protocol.FaceError](t, admin, protocol.TypeFaceError); errResp.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("short secret error = %+v, want invalid_request", errResp)
	}

	// 5. 核验匹配与不匹配（含二进制 candidate_base64）。
	dispatch(protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
		RequestID: "verify-ok",
		Name:      "api_token",
		Candidate: plainSecret,
	})
	if v := modelCommandResult[protocol.FaceSecretVerifyResult](t, admin, protocol.FaceOperationSecretVerify, ""); !v.Matched || v.Name != "api_token" {
		t.Fatalf("verify match = %+v", v)
	}

	dispatch(protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
		RequestID: "verify-bad",
		Name:      "api_token",
		Candidate: "wrong-secret-value",
	})
	if v := modelCommandResult[protocol.FaceSecretVerifyResult](t, admin, protocol.FaceOperationSecretVerify, ""); v.Matched {
		t.Fatalf("verify mismatch = %+v", v)
	}

	dispatch(protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
		RequestID:       "verify-bin",
		Name:            "tls_cert",
		CandidateBase64: base64.StdEncoding.EncodeToString(binarySecret),
	})
	if v := modelCommandResult[protocol.FaceSecretVerifyResult](t, admin, protocol.FaceOperationSecretVerify, ""); !v.Matched {
		t.Fatalf("verify binary = %+v", v)
	}

	// 6. 列出与删除。
	dispatch(protocol.TypeFaceSecretList, protocol.FaceSecretList{RequestID: "list-1"})
	list1 := modelCommandResult[protocol.FaceSecretListResult](t, admin, protocol.FaceOperationSecretList, "")
	if len(list1.Secrets) != 2 {
		t.Fatalf("list-1 len = %d, want 2", len(list1.Secrets))
	}

	dispatch(protocol.TypeFaceSecretDelete, protocol.FaceSecretDelete{RequestID: "del-1", Name: "api_token"})
	if del := modelCommandResult[protocol.FaceSecretDeleteResult](t, admin, protocol.FaceOperationSecretDelete, ""); !del.Deleted || del.Name != "api_token" {
		t.Fatalf("delete = %+v", del)
	}

	// 7. 检查审计表：所有操作均写入 source="face" 且不含任何明文秘密。
	rawDB, err := sql.Open("sqlite", fixture.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	rows, err := rawDB.Query(`SELECT source, operation, target_label, status, message FROM management_audits WHERE source = 'face' ORDER BY id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ops []string
	for rows.Next() {
		var source, op, target, status, msg string
		if err := rows.Scan(&source, &op, &target, &status, &msg); err != nil {
			t.Fatal(err)
		}
		ops = append(ops, op+":"+status)
		if strings.Contains(msg, plainSecret) || strings.Contains(msg, "wrong-secret-value") || strings.Contains(msg, base64.StdEncoding.EncodeToString(binarySecret)) {
			t.Fatalf("audit leaked secret material: %q", msg)
		}
	}
	if len(ops) < 5 {
		t.Fatalf("expected >=5 face secret audit rows, got %v", ops)
	}
}

func TestFaceSecretsVerifyRateLimit(t *testing.T) {
	fixture := newGatewayFixture(t, 64)
	mgmt := management.New(fixture.store, fixture.hub, management.Runtime{Mode: "test"})
	attachTestVault(t, fixture, mgmt)
	fixture.gateway.SetManagementService(mgmt)

	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	fixture.gateway.secretVerifyLimiter.now = func() time.Time { return now }

	localMeta := management.RequestMeta{RequestID: "seed-secret", Source: management.SourceIPC, Actor: "test"}
	for _, name := range []string{"secret_a", "secret_b"} {
		if _, err := mgmt.SetSecret(localMeta, management.SecretSetParams{
			Name:  name,
			Kind:  vault.KindEnv,
			Value: []byte("valid-secret-123"),
		}); err != nil {
			t.Fatal(err)
		}
	}

	adminID := registerTestChatIdentity(t, fixture, "secret-operator", protocol.FaceScopeSecretsManage)
	admin := newGatewayTestConnection(64, adminID)
	fixture.gateway.handleCommand(admin, adminID, commandEnvelope(t, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap",
		AcceptFeatures: []string{string(protocol.FaceFeatureSecrets)},
	}))
	_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")

	for i := range secretVerifyMaxAttempts {
		fixture.gateway.handleCommand(admin, adminID, commandEnvelope(t, protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
			RequestID: "v-" + string(rune('a'+i)),
			Name:      "secret_a",
			Candidate: "wrong-candidate",
		}))
		res := modelCommandResult[protocol.FaceSecretVerifyResult](t, admin, protocol.FaceOperationSecretVerify, "")
		if res.Matched {
			t.Fatal("expected unmatched")
		}
		now = now.Add(5 * time.Second)
	}

	// 第 6 次在同一窗口内应被限流，返回 FaceErrorRateLimited。
	fixture.gateway.handleCommand(admin, adminID, commandEnvelope(t, protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
		RequestID: "v-rate-limited",
		Name:      "secret_a",
		Candidate: "valid-secret-123",
	}))
	if errResp := nextPayload[protocol.FaceError](t, admin, protocol.TypeFaceError); errResp.Code != protocol.FaceErrorRateLimited || !errResp.Retryable {
		t.Fatalf("rate limit error = %+v, want %s retryable=true", errResp, protocol.FaceErrorRateLimited)
	}

	// 另一个密钥名称不受影响。
	fixture.gateway.handleCommand(admin, adminID, commandEnvelope(t, protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
		RequestID: "v-other-secret",
		Name:      "secret_b",
		Candidate: "valid-secret-123",
	}))
	if res := modelCommandResult[protocol.FaceSecretVerifyResult](t, admin, protocol.FaceOperationSecretVerify, ""); !res.Matched {
		t.Fatalf("other secret verify = %+v", res)
	}

	// 窗口滑过后恢复可用。
	now = now.Add(secretVerifyWindow + time.Second)
	fixture.gateway.handleCommand(admin, adminID, commandEnvelope(t, protocol.TypeFaceSecretVerify, protocol.FaceSecretVerify{
		RequestID: "v-after-window",
		Name:      "secret_a",
		Candidate: "valid-secret-123",
	}))
	if res := modelCommandResult[protocol.FaceSecretVerifyResult](t, admin, protocol.FaceOperationSecretVerify, ""); !res.Matched {
		t.Fatalf("after window verify = %+v", res)
	}
}
