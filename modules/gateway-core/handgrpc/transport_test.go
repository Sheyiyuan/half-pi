package handgrpc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestTLSHandStreamPreservesApprovalAndTaskLog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	call := protocol.RPC{
		RunID: "run-1", Tool: "tool", DeadlineAt: time.Now().Add(time.Minute).UnixMilli(),
		Args: map[string]any{
			"large":  json.Number("9007199254740993"),
			"nested": []any{json.Number("1.20"), nil, map[string]any{"value": "汉字"}},
		},
		Background: &protocol.RPCBackgroundOptions{TaskID: "run-1", MaxRuntimeMS: 1_000},
	}
	digest, err := protocol.RPCApprovalDigest(call, "node")
	if err != nil {
		t.Fatal(err)
	}
	call.Approval = &protocol.Approval{Approved: true, ArgsDigest: digest, Source: "test", OneShot: true}
	request, err := protocol.NewEnvelope("", protocol.TypeRPC, call)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan protocol.Envelope, 1)
	credentials := Credentials{Label: "node", Token: "token", ApplicationKey: "app",
		Info: protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "host", WorkDir: "/work"}}
	attached := make(chan Stream, 1)
	address, tlsClient := startTestServer(t, func(ctx context.Context, cred Credentials, stream Stream) error {
		if cred != credentials {
			return status.Error(codes.Unauthenticated, "invalid Hand credentials")
		}
		if _, err := stream.Read(); status.Code(err) != codes.FailedPrecondition {
			return status.Error(codes.Internal, "Hand read succeeded before Ready")
		}
		if err := stream.Ready("session-1"); err != nil {
			return err
		}
		attached <- stream
		if err := stream.SendContext(ctx, *request); err != nil {
			return err
		}
		event, err := stream.Read()
		if err != nil {
			return err
		}
		events <- event
		_, err = stream.Read()
		return err
	})

	wrong := credentials
	wrong.ApplicationKey = "wrong"
	if client, err := Dial(ctx, address, tlsClient, wrong); status.Code(err) != codes.Unauthenticated || client != nil {
		t.Fatalf("wrong credentials gave client=%p error=%v", client, err)
	}

	client, err := Dial(ctx, address, tlsClient, credentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.LocalID() != credentials.Label || client.SessionID() != "session-1" {
		t.Fatalf("incorrect registration: %q, %q", client.LocalID(), client.SessionID())
	}
	env, err := client.Read()
	if err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodePayload[protocol.RPC](&env)
	if err != nil || env.SessionID != "session-1" || !reflect.DeepEqual(got, call) {
		t.Fatalf("RPC = %#v, session %q, error %v", got, env.SessionID, err)
	}
	gotDigest, err := protocol.RPCApprovalDigest(got, credentials.Label)
	if err != nil || gotDigest != digest {
		t.Fatalf("round-trip digest = %q, want %q, error %v", gotDigest, digest, err)
	}

	log := protocol.TaskLogResp{ID: "query-1", TaskID: call.RunID, NextOffset: 3, Data: []byte{0, 0xff, 0x0a}, EOF: true}
	response, err := protocol.NewEnvelope(log.ID, protocol.TypeTaskLogResp, log)
	if err != nil {
		t.Fatal(err)
	}
	response.SessionID = "should not be sent"
	if err := client.Send(*response); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-events:
		got, err := protocol.DecodePayload[protocol.TaskLogResp](&result)
		if err != nil || result.MsgID != log.ID || result.SessionID != "session-1" || !reflect.DeepEqual(got, log) {
			t.Fatalf("log = %#v, envelope = %#v, error %v", got, result, err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := (<-attached).Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(); status.Code(err) != codes.Canceled {
		t.Fatalf("read after server close = %v", err)
	}
}

func startTestServer(t *testing.T, attach AttachFunc) (string, *tls.Config) {
	t.Helper()
	serverTLS, clientTLS := testTLSConfigs(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(serverTLS, attach)
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-stopped; err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("gRPC server: %v", err)
		}
	})
	return listener.Addr().String(), clientTLS
}

func testTLSConfigs(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Minute),
		DNSNames: []string{"mind.test"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}},
		&tls.Config{RootCAs: roots, ServerName: "mind.test"}
}

func TestTLSHandStreamPreservesSandboxInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	credentials := Credentials{
		Label:          "sandbox-node",
		Token:          "token",
		ApplicationKey: "app",
		Info: protocol.HandInfo{
			OS:       "linux",
			Arch:     "amd64",
			Hostname: "host",
			WorkDir:  "/work",
			Sandbox: &protocol.SandboxInfo{
				Mode:         "workspace-write",
				Backend:      "bwrap",
				AllowNetwork: true,
				Available:    true,
			},
		},
	}

	gotInfo := make(chan protocol.HandInfo, 1)
	address, tlsClient := startTestServer(t, func(ctx context.Context, cred Credentials, stream Stream) error {
		gotInfo <- cred.Info
		if err := stream.Ready("session-sb"); err != nil {
			return err
		}
		_, err := stream.Read()
		return err
	})

	client, err := Dial(ctx, address, tlsClient, credentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	received := <-gotInfo
	if !reflect.DeepEqual(received, credentials.Info) {
		t.Fatalf("received HandInfo = %#v, want %#v", received, credentials.Info)
	}
}
