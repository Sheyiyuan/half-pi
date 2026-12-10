package hub_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
)

const (
	token = "00112233445566778899aabbccddeeff"
	key   = "ffeeddccbbaa99887766554433221100"
)

func server(t *testing.T, h *hub.Hub) (string, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			_ = h.ServeWS(conn)
		}
	}))
	return "ws" + strings.TrimPrefix(srv.URL, "http"), func() { h.Close(); srv.Close() }
}

func credentials(label string, peerType protocol.PeerType) wss.Credentials {
	c := wss.Credentials{Label: label, Type: peerType, Token: token, ApplicationKey: key}
	if peerType == protocol.PeerHand {
		c.Info = &protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "test"}
	}
	return c
}

func authenticatedHub() *hub.Hub {
	h := hub.New()
	h.OnHandshake(func(peerKey hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: peerKey.Label}, nil
	})
	return h
}

func TestCompoundPeerKeyAllowsSameLabelAcrossTypes(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	face, err := wss.NewClient(url).ConnectAndRegister(credentials("shared", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}
	defer face.Conn.Close()
	hand, err := wss.NewClient(url).ConnectAndRegister(credentials("shared", protocol.PeerHand))
	if err != nil {
		t.Fatal(err)
	}
	defer hand.Conn.Close()
	deadline := time.Now().Add(time.Second)
	for h.PeerByType(hub.PeerFace, "shared") == nil || h.PeerByType(hub.PeerHand, "shared") == nil {
		if time.Now().After(deadline) {
			t.Fatalf("compound peers not retained: %+v", h.Peers())
		}
		time.Sleep(time.Millisecond)
	}
	if info := h.PeerByType(hub.PeerHand, "shared").Info; info == nil || info.Hostname != "test" {
		t.Fatalf("encrypted Hand info was not retained: %+v", info)
	}
	h.RemoveByType(hub.PeerFace, "shared")
	if h.PeerByType(hub.PeerFace, "shared") != nil || h.PeerByType(hub.PeerHand, "shared") == nil {
		t.Fatal("typed removal affected wrong peer")
	}
}

func TestConnectCallbackRunsAfterPeerPromotion(t *testing.T) {
	h := authenticatedHub()
	connected := make(chan *hub.Peer, 1)
	h.OnConnect(func(peer *hub.Peer) {
		if h.PeerByType(peer.Type, peer.ID) != peer {
			t.Errorf("connect callback ran before peer promotion")
		}
		connected <- peer
	})
	url, closeServer := server(t, h)
	defer closeServer()
	client, err := wss.NewClient(url).ConnectAndRegister(credentials("connected", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Conn.Close()
	select {
	case peer := <-connected:
		if peer.ID != "connected" || peer.Type != hub.PeerFace || peer.PrincipalID != "connected" {
			t.Fatalf("connected peer = %+v", peer.Key())
		}
	case <-time.After(time.Second):
		t.Fatal("connect callback was not called")
	}
}

func TestCloseClearsPeersAndNotifiesDisconnect(t *testing.T) {
	h := authenticatedHub()
	disconnected := make(chan hub.PeerKey, 2)
	h.OnDisconnect(func(peer *hub.Peer) {
		disconnected <- peer.Key()
	})
	url, closeServer := server(t, h)
	defer closeServer()
	client, err := wss.NewClient(url).ConnectAndRegister(credentials("closing", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Conn.Close()

	h.Close()
	if h.Count() != 0 || h.PeerByType(hub.PeerFace, "closing") != nil || len(h.Peers()) != 0 {
		t.Fatalf("closed Hub retained peers: %+v", h.Peers())
	}
	deadline := time.Now().Add(3 * time.Second)
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	var key hub.PeerKey
	for {
		timer.Reset(time.Second)
		select {
		case key = <-disconnected:
		case <-timer.C:
			t.Fatal("Hub close did not notify disconnect")
		}
		if key == (hub.PeerKey{Type: hub.PeerFace, Label: "closing"}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("disconnect key = %+v, want closing", key)
		}
	}
}

func TestDuplicateRejectsNewAndPreservesOld(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	old, err := wss.NewClient(url).ConnectAndRegister(credentials("duplicate", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Conn.Close()
	deadline := time.Now().Add(time.Second)
	oldPeer := h.PeerByType(hub.PeerFace, "duplicate")
	for oldPeer == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		oldPeer = h.PeerByType(hub.PeerFace, "duplicate")
	}
	if oldPeer == nil {
		t.Fatalf("original peer was not promoted: %+v", h.Peers())
	}
	_, err = wss.NewClient(url).ConnectAndRegister(credentials("duplicate", protocol.PeerFace))
	var handshakeErr *wss.HandshakeError
	if !errors.As(err, &handshakeErr) || handshakeErr.Code != "duplicate_peer" || handshakeErr.Permanent() || !handshakeErr.Retryable() {
		t.Fatalf("duplicate error = %v", err)
	}
	if h.PeerByType(hub.PeerFace, "duplicate") != oldPeer {
		t.Fatal("duplicate replaced old peer")
	}
	if err := old.SendPayload("still-live", protocol.TypePing, protocol.Ping{Timestamp: 1}); err != nil {
		t.Fatalf("old peer was disrupted: %v", err)
	}
}

func TestProofStagePeerIsNotVisible(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, clientShare, err := wss.NewEphemeralShare()
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := protocol.NewEnvelope("r", protocol.TypeRegister, protocol.Register{ProtocolVersion: protocol.ProtocolVersion, ClientID: "pending", Type: protocol.PeerFace, ClientShare: clientShare})
	if err := conn.WriteJSON(reg); err != nil {
		t.Fatal(err)
	}
	var challenge protocol.Envelope
	if err := conn.ReadJSON(&challenge); err != nil {
		t.Fatal(err)
	}
	if challenge.Type != protocol.TypeRegisterChallenge || h.Count() != 0 || h.PeerByType(hub.PeerFace, "pending") != nil {
		t.Fatal("peer became visible before proof")
	}
}

func TestRemoveByTypeRevokesAuthenticatedHandshake(t *testing.T) {
	h := hub.New()
	authenticated := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	h.OnHandshake(func(peerKey hub.PeerKey) (hub.Authentication, error) {
		once.Do(func() { close(authenticated) })
		<-release
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: peerKey.Label}, nil
	})
	url, closeServer := server(t, h)
	defer closeServer()

	done := make(chan error, 1)
	go func() {
		_, err := wss.NewClient(url).ConnectAndRegister(credentials("revoked", protocol.PeerFace))
		done <- err
	}()
	select {
	case <-authenticated:
	case <-time.After(2 * time.Second):
		t.Fatal("authentication did not start")
	}
	h.RemoveByType(hub.PeerFace, "revoked")
	close(release)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("revoked handshake succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked handshake did not stop")
	}
	if h.PeerByType(hub.PeerFace, "revoked") != nil {
		t.Fatal("revoked handshake became routable")
	}
}

func TestPostRegistrationPlaintextClosesConnection(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	client, err := wss.NewClient(url).ConnectAndRegister(credentials("plaintext", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := client.Session.Stamp(protocol.Envelope{Type: protocol.TypePing, Payload: []byte(`{"ts":1}`)})
	if err := client.Conn.WriteJSON(plain); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.PeerByType(hub.PeerFace, "plaintext") != nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.PeerByType(hub.PeerFace, "plaintext") != nil {
		t.Fatal("plaintext business message did not close peer")
	}
}

func TestOversizedFrameClosesConnection(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	client, err := wss.NewClient(url).ConnectAndRegister(credentials("oversized", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Conn.WriteMessage(websocket.TextMessage, make([]byte, wss.MaxFrameSize+1)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.PeerByType(hub.PeerFace, "oversized") != nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.PeerByType(hub.PeerFace, "oversized") != nil {
		t.Fatal("oversized frame did not close peer")
	}
}

func TestRegisterStrictDecodeAndVersion(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	for _, payload := range []string{
		`{"protocol_version":1,"client_id":"bad","type":"face"}`,
		`{"protocol_version":2,"client_id":"bad","type":"face","unknown":1}`,
		`{"protocol_version":2,"client_id":"bad","type":"face","token":"` + token + `"}`,
		`{"protocol_version":2,"client_id":"bad","type":"hand","info":null}`,
	} {
		conn, _, err := websocket.DefaultDialer.Dial(url, nil)
		if err != nil {
			t.Fatal(err)
		}
		env := protocol.Envelope{MsgID: "r", Type: protocol.TypeRegister, Payload: []byte(payload)}
		if err := conn.WriteJSON(env); err != nil {
			t.Fatal(err)
		}
		var response protocol.Envelope
		if err := conn.ReadJSON(&response); err != nil || response.Type != protocol.TypeError {
			t.Fatalf("strict register response = %+v, %v", response, err)
		}
		conn.Close()
	}
}

func TestServerSendFailureAfterStampClosesConnection(t *testing.T) {
	h := authenticatedHub()
	url, closeServer := server(t, h)
	defer closeServer()
	client, err := wss.NewClient(url).ConnectAndRegister(credentials("send-failure", protocol.PeerFace))
	if err != nil {
		t.Fatal(err)
	}

	oversized := protocol.Envelope{Type: protocol.TypePong, Payload: []byte(`"` + strings.Repeat("x", wss.MaxPlaintextPayload) + `"`)}
	if err := h.SendToType(hub.PeerFace, "send-failure", oversized); err == nil {
		t.Fatal("oversized payload send succeeded")
	}
	client.Conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := client.Conn.ReadMessage(); err == nil {
		t.Fatal("connection remained readable after stamped send failure")
	}
}

func TestFaceTransportSharesCredentialAcrossSessions(t *testing.T) {
	h := authenticatedHub()
	t.Cleanup(h.Close)
	connected := make(chan *hub.Peer, 2)
	h.OnConnect(func(peer *hub.Peer) { connected <- peer })
	commands := make(chan protocol.Envelope, 2)
	h.OnMessage(func(_ *hub.Peer, env protocol.Envelope) { commands <- env })
	face := hub.PeerKey{Type: hub.PeerFace, Label: "shared"}
	first, second := newTestTransport(t), newTestTransport(t)
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() { firstDone <- h.ServeTransport(t.Context(), face, token, "", nil, first) }()
	go func() { secondDone <- h.ServeTransport(t.Context(), face, token, "", nil, second) }()
	firstID, secondID := receiveTransportValue(t, first.ready), receiveTransportValue(t, second.ready)
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("invalid transport session IDs %q and %q", firstID, secondID)
	}
	peers := make(map[string]*hub.Peer)
	for range 2 {
		peer := receiveTransportValue(t, connected)
		if peer.ID != face.Label || peer.Key() != face || peer.PrincipalID != face.Label {
			t.Fatalf("peer identity = %+v (principal %q)", peer.Key(), peer.PrincipalID)
		}
		peers[peer.SessionID()] = peer
	}
	if h.Count() != 2 || len(h.Peers()) != 1 || len(h.PeersByType(hub.PeerFace)) != 2 {
		t.Fatalf("registry returned %d connections and %v identities", h.Count(), h.Peers())
	}
	for _, sessionID := range []string{firstID, secondID} {
		if !h.AuthorizeTransport(face, token, "", sessionID) || !h.AuthorizeTransport(face, token, key, sessionID) {
			t.Fatalf("session %q rejected valid credentials", sessionID)
		}
		if h.AuthorizeTransport(face, token, token, sessionID) || h.AuthorizeTransport(face, key, "", sessionID) {
			t.Fatalf("session %q accepted invalid credentials", sessionID)
		}
	}
	if err := h.SendToType(face.Type, face.Label, protocol.Envelope{Type: protocol.TypePong}); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []*testTransport{first, second} {
		if env := receiveTransportValue(t, stream.outgoing); env.Type != protocol.TypePong {
			t.Fatalf("label fanout = %+v", env)
		}
	}
	if err := h.SendPeerContext(t.Context(), peers[secondID], protocol.Envelope{MsgID: "second-only"}); err != nil {
		t.Fatal(err)
	}
	if env := receiveTransportValue(t, second.outgoing); env.MsgID != "second-only" || len(first.outgoing) != 0 {
		t.Fatalf("targeted event = %+v, first queue length = %d", env, len(first.outgoing))
	}
	first.incoming <- protocol.Envelope{Type: protocol.TypePing, MsgID: firstID}
	second.incoming <- protocol.Envelope{Type: protocol.TypePing, MsgID: secondID}
	for range 2 {
		env := receiveTransportValue(t, commands)
		if env.SessionID != env.MsgID || peers[env.SessionID] == nil || env.From != face.Label || env.To != h.ID {
			t.Fatalf("command routed incorrectly: %+v", env)
		}
	}
	h.RemoveByType(face.Type, face.Label)
	if err := receiveTransportValue(t, firstDone); err != nil {
		t.Fatal(err)
	}
	if err := receiveTransportValue(t, secondDone); err != nil {
		t.Fatal(err)
	}
	if h.Count() != 0 || h.AuthorizeTransport(face, token, "", firstID) || h.AuthorizeTransport(face, token, "", secondID) {
		t.Fatal("removed label retained an authorized connection")
	}
}

func TestHandTransportRequiresBothSecretsAndExclusiveConnection(t *testing.T) {
	h := authenticatedHub()
	t.Cleanup(h.Close)
	connected := make(chan *hub.Peer, 1)
	h.OnConnect(func(peer *hub.Peer) { connected <- peer })
	hand := hub.PeerKey{Type: hub.PeerHand, Label: "device"}
	info := credentials(hand.Label, hand.Type).Info
	attempt := func(token, key string) error {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		return h.ServeTransport(ctx, hand, token, key, info, newTestTransport(t))
	}
	if err := attempt(token, ""); !errors.Is(err, hub.ErrTransportUnauthenticated) {
		t.Fatalf("Hand without application key = %v", err)
	}
	if err := attempt("", key); !errors.Is(err, hub.ErrTransportUnauthenticated) {
		t.Fatalf("Hand without token = %v", err)
	}
	first := newTestTransport(t)
	done := make(chan error, 1)
	go func() { done <- h.ServeTransport(t.Context(), hand, token, key, info, first) }()
	peer := receiveTransportValue(t, connected)
	if err := attempt(token, key); !errors.Is(err, hub.ErrTransportDuplicate) {
		t.Fatalf("duplicate Hand = %v", err)
	}
	if h.PeerByType(hand.Type, hand.Label) != peer || !h.AuthorizeTransport(hand, token, key, peer.SessionID()) ||
		h.AuthorizeTransport(hand, token, "", peer.SessionID()) || h.AuthorizeTransport(hand, "", key, peer.SessionID()) {
		t.Fatal("Hand transport authentication changed")
	}
	h.RemoveByType(hand.Type, hand.Label)
	if err := receiveTransportValue(t, done); err != nil {
		t.Fatal(err)
	}
}

type testTransport struct {
	context  context.Context
	cancel   context.CancelFunc
	ready    chan string
	incoming chan protocol.Envelope
	outgoing chan protocol.Envelope
}

func newTestTransport(t *testing.T) *testTransport {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &testTransport{
		context: ctx, cancel: cancel, ready: make(chan string, 1),
		incoming: make(chan protocol.Envelope, 1), outgoing: make(chan protocol.Envelope, 1),
	}
}

func (s *testTransport) Ready(sessionID string) error {
	s.ready <- sessionID
	return nil
}

func (s *testTransport) Read() (protocol.Envelope, error) {
	select {
	case env := <-s.incoming:
		return env, nil
	case <-s.context.Done():
		return protocol.Envelope{}, io.EOF
	}
}

func (s *testTransport) SendContext(ctx context.Context, env protocol.Envelope) error {
	select {
	case s.outgoing <- env:
		return nil
	case <-s.context.Done():
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *testTransport) Close() error {
	s.cancel()
	return nil
}

func receiveTransportValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("transport did not respond")
		var zero T
		return zero
	}
}
