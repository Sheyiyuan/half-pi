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
	if strings.Contains(model.request.System, "<available_secrets>") || strings.Contains(model.request.System, plaintext) {
		t.Fatalf("static system prompt must never contain available_secrets or plaintext")
	}
	last := model.request.Messages[len(model.request.Messages)-1].Content
	if !strings.Contains(last, "<available_secrets>") {
		t.Fatalf("runtime_context missing <available_secrets>:\n%s", last)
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
