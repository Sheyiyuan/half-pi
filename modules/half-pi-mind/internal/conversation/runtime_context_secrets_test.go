package conversation

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func TestRuntimeContextProjectsAvailableSecrets(t *testing.T) {
	const handID = "secret-ctx-hand"
	const plaintext = "ghp_super_secret_plaintext_value_12345"
	m, db := newTestManager(t)
	credential, err := db.AddHandCredential(handID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddHandCredential("other-hand"); err != nil {
		t.Fatal(err)
	}
	v, err := vault.NewFromKeyPath(db, filepath.Join(t.TempDir(), "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	if _, err := v.Set(vault.SetInput{
		Name:         "github_token",
		Kind:         vault.KindEnv,
		Description:  `Token for "repo" & <ci>`,
		Value:        []byte(plaintext),
		AllowedHands: []string{handID},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Set(vault.SetInput{
		Name:         "other_hand_key",
		Kind:         vault.KindFile,
		Description:  "should not appear for secret-ctx-hand",
		Value:        []byte("other-hand-secret-99999"),
		AllowedHands: []string{"other-hand"},
	}); err != nil {
		t.Fatal(err)
	}
	m.config.Vault = v

	model := &recordingProvider{content: "done"}
	m.config.Provider = model
	actor, err := m.Create("secret runtime context test")
	if err != nil {
		t.Fatal(err)
	}
	if err := actor.SetActiveHand(handID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const token = "11111111111111111111111111111111"
	const key = "22222222222222222222222222222222"
	authority := m.config.Authority
	authority.Hub.OnHandshake(func(keyInfo hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: strconv.FormatInt(credential.ID, 10)}, nil
	})
	authority.Hub.OnMessage(authority.HandleHandMessage)
	online := make(chan struct{})
	authority.Hub.OnConnect(func(*hub.Peer) { close(online) })
	dir := t.TempDir()
	transport := &runtimeContextTransport{ctx: ctx, payloads: make(chan protocol.Envelope, 2), workDir: dir, handID: handID}
	stopped := make(chan error, 1)
	go func() {
		stopped <- authority.Hub.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: handID}, token, key,
			&protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "fixture", WorkDir: dir}, transport)
	}()
	select {
	case <-online:
	case err := <-stopped:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		cancel()
		if err := <-stopped; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()

	if _, err := actor.Core().Chat(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(model.request.System, "<available_secrets") || strings.Contains(model.request.System, plaintext) {
		t.Fatalf("static system prompt must never contain available_secrets or plaintext")
	}
	last := model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(last, `<available_secrets rule="Do not print, slice, encode, or probe injected secret values`) {
		t.Fatalf("runtime_context missing <available_secrets> with anti-probe rule:\n%s", last)
	}
	if !strings.Contains(last, `name="github_token" kind="env" description="Token for &#34;repo&#34; &amp; &lt;ci&gt;"`) {
		t.Fatalf("runtime_context missing escaped secret entry:\n%s", last)
	}
	if strings.Contains(last, "other_hand_key") {
		t.Fatalf("runtime_context leaked secret restricted to other hand:\n%s", last)
	}
	if strings.Contains(last, plaintext) {
		t.Fatalf("runtime_context leaked plaintext secret!")
	}
}

func TestRuntimeContextProjectsGlobalSecretsWhenNoActiveHand(t *testing.T) {
	const handID = "online-unselected-hand"
	const globalPlaintext = "global_secret_plaintext_value_11111"
	const restrictedPlaintext = "restricted_secret_plaintext_value_22222"

	m, db := newTestManager(t)
	credential, err := db.AddHandCredential(handID)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.NewFromKeyPath(db, filepath.Join(t.TempDir(), "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)

	// 先只写入受限密钥：未选定 Hand 时不得泄露，且不应输出空 <available_secrets>。
	if _, err := v.Set(vault.SetInput{
		Name:         "restricted_ssh_key",
		Kind:         vault.KindFile,
		Description:  "Hand-restricted SSH key",
		Value:        []byte(restrictedPlaintext),
		AllowedHands: []string{handID},
	}); err != nil {
		t.Fatal(err)
	}
	m.config.Vault = v

	model := &recordingProvider{content: "done"}
	m.config.Provider = model
	actor, err := m.Create("global secret fallback test")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const token = "11111111111111111111111111111111"
	const key = "22222222222222222222222222222222"
	authority := m.config.Authority
	authority.Hub.OnHandshake(func(hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: strconv.FormatInt(credential.ID, 10)}, nil
	})
	authority.Hub.OnMessage(authority.HandleHandMessage)
	online := make(chan struct{})
	authority.Hub.OnConnect(func(*hub.Peer) { close(online) })
	dir := t.TempDir()
	transport := &runtimeContextTransport{ctx: ctx, payloads: make(chan protocol.Envelope, 2), workDir: dir, handID: handID}
	stopped := make(chan error, 1)
	go func() {
		stopped <- authority.Hub.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: handID}, token, key,
			&protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "fixture", WorkDir: dir}, transport)
	}()
	select {
	case <-online:
	case err := <-stopped:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		cancel()
		if err := <-stopped; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()

	// 第 1 轮：active_hand == "" 且仅有受限密钥 -> 不得暴露任何密钥。
	if _, err := actor.Core().Chat(ctx, "turn without global secrets"); err != nil {
		t.Fatal(err)
	}
	turn1 := model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(turn1, `<active_hand id="" status="none">`) {
		t.Fatalf("expected active_hand none in turn 1:\n%s", turn1)
	}
	if strings.Contains(turn1, "available_secrets") || strings.Contains(turn1, "restricted_ssh_key") || strings.Contains(turn1, restrictedPlaintext) {
		t.Fatalf("turn 1 leaked restricted secret when active_hand is empty:\n%s", turn1)
	}

	// 写入全局密钥后，第 2 轮仍保持 active_hand == "" -> 投影全局密钥与防探测规则，但绝不暴露受限密钥。
	if _, err := v.Set(vault.SetInput{
		Name:        "global_api_token",
		Kind:        vault.KindEnv,
		Description: "Global API token",
		Value:       []byte(globalPlaintext),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Core().Chat(ctx, "turn with global secret"); err != nil {
		t.Fatal(err)
	}
	turn2 := model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(turn2, `<active_hand id="" status="none">`) {
		t.Fatalf("expected active_hand none in turn 2:\n%s", turn2)
	}
	if !strings.Contains(turn2, `<available_secrets rule="Do not print, slice, encode, or probe injected secret values (e.g. echo/printf/head/cut/base64); pass handles strictly to target commands.">`) {
		t.Fatalf("turn 2 missing <available_secrets> anti-probe rule:\n%s", turn2)
	}
	if !strings.Contains(turn2, `name="global_api_token" kind="env" description="Global API token"`) {
		t.Fatalf("turn 2 missing global secret when active_hand is empty:\n%s", turn2)
	}
	if strings.Contains(turn2, "restricted_ssh_key") {
		t.Fatalf("turn 2 leaked hand-restricted secret when active_hand is empty:\n%s", turn2)
	}
	if strings.Contains(turn2, globalPlaintext) || strings.Contains(turn2, restrictedPlaintext) {
		t.Fatalf("turn 2 leaked plaintext secret!")
	}

	// 第 3 轮：选定在线 Hand 后 -> 同时投影全局密钥与该 Hand 绑定的受限密钥。
	if err := actor.SetActiveHand(handID); err != nil {
		t.Fatal(err)
	}
	if _, err := actor.Core().Chat(ctx, "turn after selecting hand"); err != nil {
		t.Fatal(err)
	}
	turn3 := model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(turn3, "global_api_token") || !strings.Contains(turn3, "restricted_ssh_key") {
		t.Fatalf("turn 3 missing global or hand-scoped secret after selecting hand:\n%s", turn3)
	}
	if strings.Contains(turn3, globalPlaintext) || strings.Contains(turn3, restrictedPlaintext) {
		t.Fatalf("turn 3 leaked plaintext secret!")
	}
}
