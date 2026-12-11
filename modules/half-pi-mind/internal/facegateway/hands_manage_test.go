package facegateway

import (
	"context"
	"database/sql"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
)

func TestFaceHandsManageFeatureAndScopeGating(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	adminID := registerTestChatIdentity(t, fixture, "hand-admin", protocol.FaceScopeHandsManage)
	observerID := registerTestChatIdentity(t, fixture, "hand-observer")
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

	// managementService 未注入时，即使请求 hands_manage.v1 也不得广播该能力。
	dispatch(admin, adminID, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap-without-mgmt",
		AcceptFeatures: []string{string(protocol.FaceFeatureHandsManage)},
	})
	caps := modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")
	if slices.Contains(caps.Features, protocol.FaceFeatureHandsManage) {
		t.Fatalf("hands_manage.v1 advertised without managementService: %+v", caps.Features)
	}
	if slices.Contains(caps.Identity.Scopes, protocol.FaceScopeHandsManage) {
		t.Fatalf("face:hands:manage should be hidden when feature is not negotiated: %+v", caps.Identity.Scopes)
	}

	// 注入 managementService，但未协商前所有命令均应返回 invalid_request。
	mgmt := management.New(fixture.store, fixture.hub, management.Runtime{
		Mode:       "test",
		HubEnabled: true,
		HandURL:    "grpcs://127.0.0.1:15708",
	})
	fixture.gateway.SetManagementService(mgmt)

	for _, tc := range []struct {
		typ string
		cmd any
	}{
		{protocol.TypeFaceHandCredentialList, protocol.FaceHandCredentialList{RequestID: "unneg-list"}},
		{protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "unneg-add", Label: "box-1"}},
		{protocol.TypeFaceHandRemove, protocol.FaceHandRemove{RequestID: "unneg-rm", Label: "box-1"}},
	} {
		dispatch(admin, adminID, tc.typ, tc.cmd)
		expectError(admin, protocol.FaceErrorInvalidRequest)
	}

	// 协商后：admin 拥有 hands_manage.v1 与 face:hands:manage；observer 协商成功但调用被 forbidden 拒绝。
	dispatch(admin, adminID, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap-admin",
		AcceptFeatures: []string{string(protocol.FaceFeatureHandsManage)},
	})
	adminCaps := modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")
	if !slices.Contains(adminCaps.Features, protocol.FaceFeatureHandsManage) || !slices.Contains(adminCaps.Identity.Scopes, protocol.FaceScopeHandsManage) {
		t.Fatalf("admin capabilities = %+v", adminCaps)
	}

	dispatch(observer, observerID, protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap-observer",
		AcceptFeatures: []string{string(protocol.FaceFeatureHandsManage)},
	})
	_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, observer, protocol.FaceOperationCapabilitiesGet, "")

	for _, tc := range []struct {
		typ string
		cmd any
	}{
		{protocol.TypeFaceHandCredentialList, protocol.FaceHandCredentialList{RequestID: "obs-list"}},
		{protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "obs-add", Label: "box-1"}},
		{protocol.TypeFaceHandRemove, protocol.FaceHandRemove{RequestID: "obs-rm", Label: "box-1"}},
	} {
		dispatch(observer, observerID, tc.typ, tc.cmd)
		expectError(observer, protocol.FaceErrorForbidden)
	}
}

func TestFaceHandsManageRechecksPrincipalBeforeMutation(t *testing.T) {
	for _, change := range []string{"scope downgraded", "credential replaced"} {
		t.Run(change, func(t *testing.T) {
			fixture := newGatewayFixture(t, 32)
			mgmt := management.New(fixture.store, fixture.hub, management.Runtime{})
			fixture.gateway.SetManagementService(mgmt)
			identity := registerTestChatIdentity(t, fixture, "hand-operator", protocol.FaceScopeHandsManage)
			state := newGatewayTestConnection(32, identity)
			dispatch := func(typ string, body any) {
				t.Helper()
				fixture.gateway.handleCommand(state, identity, commandEnvelope(t, typ, body))
			}
			dispatch(protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
				RequestID:      "cap",
				AcceptFeatures: []string{string(protocol.FaceFeatureHandsManage)},
			})
			_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, state, protocol.FaceOperationCapabilitiesGet, "")

			localMeta := management.RequestMeta{RequestID: "local-hand-add", Source: management.SourceIPC, Actor: "test"}
			hand, err := mgmt.AddHand(localMeta, "original-hand")
			if err != nil {
				t.Fatal(err)
			}
			localMeta.RequestID = "local-face-change"
			switch change {
			case "scope downgraded":
				if _, err := mgmt.UpdateFace(localMeta, "id", identity.ID, []protocol.FaceScope{protocol.FaceScopeHandsRead}); err != nil {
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

			// 模拟网关先前已通过 scope 检查、随后等待管理写入的请求。
			dispatch(protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "stale-add", Label: "new-hand"})
			if got := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); got.Code != protocol.FaceErrorForbidden {
				t.Fatalf("stale add error = %+v, want forbidden", got)
			}
			dispatch(protocol.TypeFaceHandRemove, protocol.FaceHandRemove{RequestID: "stale-remove", ID: hand.ID})
			if got := nextPayload[protocol.FaceError](t, state, protocol.TypeFaceError); got.Code != protocol.FaceErrorForbidden {
				t.Fatalf("stale remove error = %+v, want forbidden", got)
			}
			creds, err := mgmt.ListHands()
			if err != nil || len(creds) != 1 || creds[0].ID != hand.ID {
				t.Fatalf("Hands after stale mutations = %+v, %v", creds, err)
			}
		})
	}
}

func TestFaceHandsManageLifecycleErrorsDisconnectAndAudit(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	mgmt := management.New(fixture.store, fixture.hub, management.Runtime{
		Mode:       "test",
		HubEnabled: true,
		HandURL:    "grpcs://127.0.0.1:15708",
	})
	fixture.gateway.SetManagementService(mgmt)

	adminID := registerTestChatIdentity(t, fixture, "hand-operator", protocol.FaceScopeHandsManage)
	admin := newGatewayTestConnection(32, adminID)
	dispatch := func(typ string, body any) {
		t.Helper()
		env := commandEnvelope(t, typ, body)
		if err := protocol.ValidateFacePayload(typ, env.Payload); err != nil {
			t.Fatal(err)
		}
		fixture.gateway.handleCommand(admin, adminID, env)
	}
	expectError := func(code protocol.FaceErrorCode) {
		t.Helper()
		if got := nextPayload[protocol.FaceError](t, admin, protocol.TypeFaceError); got.Code != code {
			t.Fatalf("error = %+v, want %s", got, code)
		}
	}

	dispatch(protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{
		RequestID:      "cap",
		AcceptFeatures: []string{string(protocol.FaceFeatureHandsManage)},
	})
	_ = modelCommandResult[protocol.FaceCapabilitiesResult](t, admin, protocol.FaceOperationCapabilitiesGet, "")

	// 1. 初始列表为空且返回 hand_url。
	dispatch(protocol.TypeFaceHandCredentialList, protocol.FaceHandCredentialList{RequestID: "list-0"})
	list0 := modelCommandResult[protocol.FaceHandCredentialListResult](t, admin, protocol.FaceOperationHandCredentialList, "")
	if len(list0.Credentials) != 0 || list0.HandURL != "grpcs://127.0.0.1:15708" {
		t.Fatalf("initial list = %+v", list0)
	}

	// 2. 添加 Hand 凭据，返回一次性 token 与 application_key。
	dispatch(protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "add-gpu", Label: "  gpu-box  "})
	added := modelCommandResult[protocol.FaceHandAddResult](t, admin, protocol.FaceOperationHandAdd, "")
	if added.ID <= 0 || added.Label != "gpu-box" || added.Token == "" || added.ApplicationKey == "" || added.HandURL != "grpcs://127.0.0.1:15708" {
		t.Fatalf("added = %+v", added)
	}
	if _, err := time.Parse(time.RFC3339, added.CreatedAt); err != nil {
		t.Fatalf("invalid created_at %q: %v", added.CreatedAt, err)
	}

	// 3. 重复 label 返回 conflict；非法 label 格式返回 invalid_request。
	dispatch(protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "add-dup", Label: "gpu-box"})
	expectError(protocol.FaceErrorConflict)
	dispatch(protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "add-bad", Label: "bad label!"})
	expectError(protocol.FaceErrorInvalidRequest)

	// 4. 添加第二个 Hand（保持离线）并让第一个 Hand 通过 ServeTransport 上线，检查 list 中的 connected 标记。
	dispatch(protocol.TypeFaceHandAdd, protocol.FaceHandAdd{RequestID: "add-cpu", Label: "cpu-box"})
	addedCPU := modelCommandResult[protocol.FaceHandAddResult](t, admin, protocol.FaceOperationHandAdd, "")

	fixture.hub.OnHandshake(func(key hub.PeerKey) (hub.Authentication, error) {
		cred, err := fixture.store.AuthenticateHandCredential(key.Label, added.Token)
		if err != nil {
			return hub.Authentication{}, err
		}
		return hub.Authentication{
			PrincipalID:    strconv.FormatInt(cred.ID, 10),
			Token:          cred.Token,
			ApplicationKey: cred.ApplicationKey,
		}, nil
	})
	transport := newMockHandTransport()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- fixture.hub.ServeTransport(
			t.Context(),
			hub.PeerKey{Type: hub.PeerHand, Label: "gpu-box"},
			added.Token,
			added.ApplicationKey,
			&protocol.HandInfo{Hostname: "gpu-host", OS: "linux", Arch: "amd64"},
			transport,
		)
	}()
	select {
	case <-transport.ready:
	case err := <-serveDone:
		t.Fatalf("ServeTransport exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for mock hand transport ready")
	}

	dispatch(protocol.TypeFaceHandCredentialList, protocol.FaceHandCredentialList{RequestID: "list-1"})
	list1 := modelCommandResult[protocol.FaceHandCredentialListResult](t, admin, protocol.FaceOperationHandCredentialList, "")
	if len(list1.Credentials) != 2 {
		t.Fatalf("list-1 len = %d, want 2: %+v", len(list1.Credentials), list1.Credentials)
	}
	if list1.Credentials[0].Label != "gpu-box" || !list1.Credentials[0].Connected {
		t.Fatalf("gpu-box should be connected: %+v", list1.Credentials[0])
	}
	if list1.Credentials[1].Label != "cpu-box" || list1.Credentials[1].Connected {
		t.Fatalf("cpu-box should be offline: %+v", list1.Credentials[1])
	}

	// 5. 移除在线 Hand（按 label），应断开在线 peer 且 disconnected=true。
	dispatch(protocol.TypeFaceHandRemove, protocol.FaceHandRemove{RequestID: "rm-gpu", Label: "gpu-box"})
	rmGPU := modelCommandResult[protocol.FaceHandRemoveResult](t, admin, protocol.FaceOperationHandRemove, "")
	if rmGPU.ID != added.ID || rmGPU.Label != "gpu-box" || !rmGPU.Disconnected {
		t.Fatalf("rm-gpu = %+v", rmGPU)
	}
	if fixture.hub.PeerByType(hub.PeerHand, "gpu-box") != nil {
		t.Fatal("gpu-box peer should have been disconnected from hub")
	}
	select {
	case <-serveDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for disconnected hand ServeTransport to exit")
	}

	// 6. 移除离线 Hand（按 ID），disconnected=false。
	dispatch(protocol.TypeFaceHandRemove, protocol.FaceHandRemove{RequestID: "rm-cpu", ID: addedCPU.ID})
	rmCPU := modelCommandResult[protocol.FaceHandRemoveResult](t, admin, protocol.FaceOperationHandRemove, "")
	if rmCPU.ID != addedCPU.ID || rmCPU.Label != "cpu-box" || rmCPU.Disconnected {
		t.Fatalf("rm-cpu = %+v", rmCPU)
	}

	// 7. 移除不存在的 Hand 返回 hand_not_found。
	dispatch(protocol.TypeFaceHandRemove, protocol.FaceHandRemove{RequestID: "rm-missing", Label: "missing-box"})
	expectError(protocol.FaceErrorHandNotFound)

	// 8. 校验审计日志：source="face"、actor=identity.Label、不包含任何秘密。
	rawDB, err := sql.Open("sqlite", fixture.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	for _, want := range []struct {
		reqID, op, targetLabel string
	}{
		{"add-gpu", "hand.add", "gpu-box"},
		{"rm-gpu", "hand.remove", "gpu-box"},
		{"rm-cpu", "hand.remove", "cpu-box"},
	} {
		var source, actor, op, targetLabel, status, message string
		err := rawDB.QueryRow(
			`SELECT source, actor, operation, target_label, status, message FROM management_audits WHERE request_id = ?`,
			want.reqID,
		).Scan(&source, &actor, &op, &targetLabel, &status, &message)
		if err != nil {
			t.Fatalf("query audit for %s: %v", want.reqID, err)
		}
		if source != management.SourceFace || actor != adminID.Label || op != want.op || targetLabel != want.targetLabel || status != "succeeded" {
			t.Fatalf("audit(%s) = source=%q actor=%q op=%q label=%q status=%q", want.reqID, source, actor, op, targetLabel, status)
		}
		if strings.Contains(message, added.Token) || strings.Contains(message, added.ApplicationKey) {
			t.Fatalf("audit(%s) leaked secret in message", want.reqID)
		}
	}
}

type mockHandTransport struct {
	ready     chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func newMockHandTransport() *mockHandTransport {
	return &mockHandTransport{
		ready:  make(chan struct{}),
		closed: make(chan struct{}),
	}
}

func (m *mockHandTransport) Read() (protocol.Envelope, error) {
	<-m.closed
	return protocol.Envelope{}, io.EOF
}

func (m *mockHandTransport) SendContext(context.Context, protocol.Envelope) error {
	return nil
}

func (m *mockHandTransport) Ready(string) error {
	close(m.ready)
	return nil
}

func (m *mockHandTransport) Close() error {
	m.closeOnce.Do(func() { close(m.closed) })
	return nil
}
