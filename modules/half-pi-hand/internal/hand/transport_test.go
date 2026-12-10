package hand

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const (
	testToken          = "11111111111111111111111111111111"
	testApplicationKey = "22222222222222222222222222222222"
)

func testHandDialer(t *testing.T, h *hub.Hub, options ...handgrpc.ServerOption) func(string) Connection {
	t.Helper()
	h.OnHandshake(func(key hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: testToken, ApplicationKey: testApplicationKey, PrincipalID: key.Label}, nil
	})
	serverTLS, clientTLS := testHandTLS(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := handgrpc.NewServer(serverTLS, func(ctx context.Context, cred handgrpc.Credentials, stream handgrpc.Stream) error {
		return h.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: cred.Label}, cred.Token, cred.ApplicationKey, &cred.Info, stream)
	}, options...)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return func(label string) Connection {
		t.Helper()
		client, err := handgrpc.Dial(t.Context(), listener.Addr().String(), clientTLS, handgrpc.Credentials{
			Label: label, Token: testToken, ApplicationKey: testApplicationKey,
			Info: protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "test"},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if peer := h.PeerByType(hub.PeerHand, label); peer != nil && peer.SessionID() == client.SessionID() {
				return client
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("Hand %q did not become ready", label)
		return nil
	}
}

func testHandTLS(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, root, root, public, private)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}},
		&tls.Config{MinVersion: tls.VersionTLS13, ServerName: "127.0.0.1", RootCAs: pool}
}
