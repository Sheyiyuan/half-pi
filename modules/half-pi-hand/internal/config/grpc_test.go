package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGRPCTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	for _, test := range []struct {
		url, address, serverName string
	}{
		{DefaultServerURL, "127.0.0.1:15708", "127.0.0.1"},
		{"grpcs://mind.example:444", "mind.example:444", "mind.example"},
		{"mind.example:444", "mind.example:444", "mind.example"},
		{"grpcs://[fe80::1%25eth0]:444", "[fe80::1%eth0]:444", "fe80::1"},
	} {
		t.Run(test.url, func(t *testing.T) {
			address, tlsConfig, err := (ServerConfig{URL: test.url}).GRPCTarget()
			if err != nil {
				t.Fatal(err)
			}
			if address != test.address || tlsConfig.ServerName != test.serverName || tlsConfig.InsecureSkipVerify || tlsConfig.MinVersion != tls.VersionTLS13 {
				t.Fatalf("target = %q, name = %q, skip verify = %t, minimum TLS = %d", address, tlsConfig.ServerName, tlsConfig.InsecureSkipVerify, tlsConfig.MinVersion)
			}
		})
	}
	for _, endpoint := range []string{"ws://localhost:15707/ws", "grpc://localhost:15708", "grpcs://localhost:15708/", "grpcs://localhost:15708?", "grpcs://localhost:15708#", "grpcs://user:example-secret@localhost:15708", "localhost", ":444", "localhost:0", "localhost:65536"} {
		t.Run(endpoint, func(t *testing.T) {
			if _, _, err := (ServerConfig{URL: endpoint}).GRPCTarget(); err == nil || strings.Contains(err.Error(), "example-secret") {
				t.Fatalf("invalid target error = %v", err)
			}
		})
	}
}

func TestGRPCTargetCAFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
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
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	caFile := localMindCAFile()
	if err := os.MkdirAll(filepath.Dir(caFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	_, loopbackTLS, err := (ServerConfig{URL: DefaultServerURL}).GRPCTarget()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{DNSName: loopbackTLS.ServerName, Roots: loopbackTLS.RootCAs}); err != nil {
		t.Fatalf("loopback local CA: %v", err)
	}
	_, remoteTLS, err := (ServerConfig{URL: "mind.example:444"}).GRPCTarget()
	if err != nil || remoteTLS.RootCAs != nil {
		t.Fatalf("remote endpoints should use system roots, error = %v", err)
	}
	_, explicitTLS, err := (ServerConfig{URL: DefaultServerURL, CAFile: caFile}).GRPCTarget()
	if err != nil || explicitTLS.RootCAs == nil {
		t.Fatalf("explicit CA should supply its own roots, error = %v", err)
	}
	missing := filepath.Join(home, "missing.pem")
	if _, _, err := (ServerConfig{URL: DefaultServerURL, CAFile: missing}).GRPCTarget(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing explicit CA error = %v", err)
	}
}
