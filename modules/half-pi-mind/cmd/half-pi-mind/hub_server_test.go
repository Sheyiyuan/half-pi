package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/setup"
)

func TestStartHubServerUsesDynamicPortAndWritesReady(t *testing.T) {
	tlsConfig, _ := testGatewayTLS(t)
	server, err := startHubServer(config.ServerConfig{Host: "127.0.0.1"}, hub.New(), tlsConfig, hubArtifactServices{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := server.shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	ready := server.ready(123)
	parsed, err := url.Parse(ready.FaceURL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port <= 0 || parsed.Hostname() != "127.0.0.1" || parsed.Scheme != "https" || parsed.Path != "" {
		t.Fatalf("ready = %+v", ready)
	}
	hand, err := url.Parse(ready.HandURL)
	if err != nil || hand.Scheme != "grpcs" || hand.Port() == "" || hand.Port() == parsed.Port() {
		t.Fatalf("ready = %+v", ready)
	}
	var output bytes.Buffer
	if err := writeMindReady(&output, ready); err != nil {
		t.Fatal(err)
	}
	var decoded mindReady
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil || decoded != ready {
		t.Fatalf("decoded ready = %+v, %v", decoded, err)
	}
}

func TestStartHubServerReturnsBindFailureSynchronously(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portNumber, _ := strconv.Atoi(port)
	tlsConfig, _ := testGatewayTLS(t)
	_, err = startHubServer(config.ServerConfig{Host: "127.0.0.1", Port: portNumber}, hub.New(), tlsConfig, hubArtifactServices{})
	if err == nil || !strings.Contains(err.Error(), "listen Face HTTPS endpoint") {
		t.Fatalf("startHubServer error = %v", err)
	}
}

func TestStandardGatewayEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tlsConfig, caFile := testGatewayTLS(t)
	h := hub.New()
	const token, appKey = "11111111111111111111111111111111", "22222222222222222222222222222222"
	h.OnHandshake(func(key hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: appKey, PrincipalID: string(key.Type) + "-principal"}, nil
	})
	faceCommand := make(chan protocol.Envelope, 1)
	h.OnMessage(func(peer *hub.Peer, env protocol.Envelope) {
		if peer.Type == hub.PeerFace {
			faceCommand <- env
		}
	})
	server, err := startHubServer(config.ServerConfig{Host: "127.0.0.1"}, h, tlsConfig, hubArtifactServices{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.shutdown(context.Background()) })
	client, err := facehttp.NewHTTPClient(caFile)
	if err != nil {
		t.Fatal(err)
	}
	old, err := client.Get(server.faceURL + "/ws")
	if err != nil {
		t.Fatal(err)
	}
	_ = old.Body.Close()
	if old.StatusCode != http.StatusNotFound {
		t.Fatalf("old endpoint status = %d", old.StatusCode)
	}
	face, err := facehttp.Dial(ctx, client, server.faceURL, facehttp.Credentials{Label: "terminal", Token: token, ApplicationKey: appKey})
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	cmd, err := protocol.NewEnvelope("", protocol.TypeFaceCapabilitiesGet, protocol.FaceCapabilitiesGet{RequestID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := face.Send(*cmd); err != nil {
		t.Fatal(err)
	}
	select {
	case received := <-faceCommand:
		if received.Type != cmd.Type || received.From != "terminal" || received.SessionID == "" || !bytes.Equal(received.Payload, cmd.Payload) {
			t.Fatalf("received command = %+v", received)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cert, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("missing test trust anchor")
	}
	handAddress := strings.TrimPrefix(server.handURL, "grpcs://")
	handTLS := &tls.Config{RootCAs: roots}
	handCredentials := handgrpc.Credentials{
		Label: "device", Token: token, ApplicationKey: appKey, Info: protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "device"},
	}
	wrongKey := handCredentials
	wrongKey.ApplicationKey = strings.Repeat("3", 32)
	if rejected, err := handgrpc.Dial(ctx, handAddress, handTLS, wrongKey); rejected != nil || status.Code(err) != codes.Unauthenticated {
		if rejected != nil {
			_ = rejected.Close()
		}
		t.Fatalf("Hand authentication with an incorrect application key: %v", err)
	}
	hand, err := handgrpc.Dial(ctx, handAddress, handTLS, handCredentials)
	if err != nil {
		t.Fatal(err)
	}
	defer hand.Close()
	deadline := time.Now().Add(time.Second)
	for h.PeerByType(hub.PeerHand, "device") == nil {
		if time.Now().After(deadline) {
			t.Fatal("Hand was not promoted")
		}
		time.Sleep(time.Millisecond)
	}
	if duplicate, err := handgrpc.Dial(ctx, handAddress, handTLS, handCredentials); duplicate != nil || status.Code(err) != codes.AlreadyExists {
		if duplicate != nil {
			_ = duplicate.Close()
		}
		t.Fatalf("duplicate Hand connection: %v", err)
	}
	info, err := protocol.NewEnvelope("", protocol.TypeHandInfoReq, protocol.HandInfoReq{ID: "still-connected"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SendToTypeContext(ctx, hub.PeerHand, handCredentials.Label, *info); err != nil {
		t.Fatal(err)
	}
	if received, err := hand.Read(); err != nil || received.Type != info.Type || received.SessionID != hand.SessionID() {
		t.Fatalf("existing Hand connection after duplicate registration: %+v, %v", received, err)
	}
	h.RemoveByType(hub.PeerHand, "device")
	if _, err := hand.Read(); err == nil {
		t.Fatal("revoked Hand stream still readable")
	}
	h.RemoveByType(hub.PeerFace, "terminal")
	if _, err := face.Read(); err == nil {
		t.Fatal("revoked Face stream still readable")
	}
}

func TestGatewayReadyRequiresBothVerifiedEndpoints(t *testing.T) {
	tlsConfig, caFile := testGatewayTLS(t)
	server, err := startHubServer(config.ServerConfig{Host: "127.0.0.1"}, hub.New(), tlsConfig, hubArtifactServices{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := checkGatewayReady(ctx, server.faceURL, server.handURL, caFile); err != nil {
		t.Fatal(err)
	}
	if err := checkGatewayReady(ctx, server.faceURL, server.handURL, ""); err == nil || !strings.Contains(err.Error(), "probe Face HTTPS") {
		t.Fatalf("readiness accepted an untrusted Face certificate: %v", err)
	}
	server.handServer.Stop()
	if err := checkGatewayReady(ctx, server.faceURL, server.handURL, caFile); err == nil || !strings.Contains(err.Error(), "probe Hand gRPC") {
		t.Fatalf("readiness accepted a stopped Hand endpoint: %v", err)
	}
}

func TestComposeLocalServerPinsPersistentCertificate(t *testing.T) {
	runDir := t.TempDir()
	cfg := config.ServerConfig{Enabled: true, Host: "127.0.0.1", Port: 15707, HandGRPCPort: 15708}
	restarted := cfg
	if err := configureComposeLocalServer(runDir, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "0.0.0.0" || cfg.TLSCertFile == "" || cfg.TLSKeyFile != cfg.TLSCertFile {
		t.Fatalf("invalid Compose listener config: %+v", cfg)
	}
	caFile := filepath.Join(runDir, "gateway-ca.pem")
	before, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := configureComposeLocalServer(runDir, &restarted); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(caFile)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("Compose restart changed the trust anchor: %v", err)
	}
	if _, err := setup.ServerTLS(runDir, cfg.Host, cfg.TLSCertFile, cfg.TLSKeyFile); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.ServerTLS(runDir, cfg.Host, "", ""); err == nil {
		t.Fatal("ordinary non-loopback listener accepted automatic TLS")
	}
}

func testGatewayTLS(t *testing.T) (*tls.Config, string) {
	t.Helper()
	runDir := t.TempDir()
	tlsConfig, err := setup.ServerTLS(runDir, "127.0.0.1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return tlsConfig, filepath.Join(runDir, "gateway-ca.pem")
}
