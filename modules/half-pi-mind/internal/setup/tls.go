package setup

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

// ServerTLS 读取配置的证书，或为本机回环监听创建持久 TLS 证书。
// 调用方必须持有 Mind 状态锁。
func ServerTLS(runDir, host, certFile, keyFile string) (*tls.Config, error) {
	var certificate tls.Certificate
	var err error
	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			return nil, fmt.Errorf("server.tls_cert_file and server.tls_key_file are required together")
		}
		certificate, err = tls.LoadX509KeyPair(certFile, keyFile)
	} else {
		if ip := net.ParseIP(host); host != "localhost" && !ip.IsLoopback() {
			return nil, fmt.Errorf("configure server.tls_cert_file and server.tls_key_file for a non-loopback listener")
		}
		certificate, err = localCertificate(runDir)
	}
	if err != nil {
		return nil, fmt.Errorf("load Mind TLS certificate: %w", err)
	}
	return &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS13}, nil
}

// LocalGatewayTLSFile 准备本机演示用的持久证书、私钥和公开信任文件，返回证书与私钥的合并路径。
// 调用方必须持有 Mind 状态锁。
func LocalGatewayTLSFile(runDir string) (string, error) {
	if _, err := localCertificate(runDir); err != nil {
		return "", fmt.Errorf("prepare local gateway certificate: %w", err)
	}
	return filepath.Join(runDir, "gateway-tls.pem"), nil
}

func localCertificate(runDir string) (tls.Certificate, error) {
	privateFile := filepath.Join(runDir, "gateway-tls.pem")
	publicFile := filepath.Join(runDir, "gateway-ca.pem")
	exists, err := secureOptionalRegular(privateFile)
	if err != nil {
		return tls.Certificate{}, err
	}
	if !exists {
		bundle, err := newLocalCertificate()
		if err != nil {
			return tls.Certificate{}, err
		}
		if err := writeTLSFile(privateFile, bundle); err != nil {
			return tls.Certificate{}, err
		}
	}
	certificate, err := tls.LoadX509KeyPair(privateFile, privateFile)
	if err != nil {
		return tls.Certificate{}, err
	}
	publicExists, err := secureOptionalRegular(publicFile)
	if err != nil {
		return tls.Certificate{}, err
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]})
	if publicExists {
		current, err := os.ReadFile(publicFile)
		if err != nil {
			return tls.Certificate{}, err
		}
		if bytes.Equal(current, publicPEM) {
			return certificate, nil
		}
	}
	if err := writeTLSFile(publicFile, publicPEM); err != nil {
		return tls.Certificate{}, err
	}
	return certificate, nil
}

func writeTLSFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tls-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := secureRegular(file.Name()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func newLocalCertificate() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Half-Pi Local Mind"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(5, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return append(certificate, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...), nil
}
