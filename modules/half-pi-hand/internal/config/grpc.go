package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// GRPCTarget 解析 Mind 地址并构建验证服务端证书的 TLS 配置。
func (c ServerConfig) GRPCTarget() (string, *tls.Config, error) {
	address := c.URL
	if strings.Contains(address, "://") {
		endpoint, err := url.Parse(address)
		if err != nil || endpoint.Scheme != "grpcs" || endpoint.User != nil ||
			endpoint.Path != "" || endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(address, "#") {
			return "", nil, fmt.Errorf("server.url must be grpcs://host:port or host:port")
		}
		address = endpoint.Host
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || strings.ContainsAny(host, " /@?#\t\r\n") {
		return "", nil, fmt.Errorf("server.url must be grpcs://host:port or host:port")
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return "", nil, fmt.Errorf("server.url port must be between 1 and 65535")
	}
	// IPv6 地址可能含有接口区域，证书验证使用区域前的 IP。
	serverName, _, _ := strings.Cut(host, "%")
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS13, ServerName: serverName}
	caFile := c.CAFile
	if caFile == "" && (net.ParseIP(serverName).IsLoopback() || strings.EqualFold(serverName, "localhost")) {
		caFile = localMindCAFile()
	}
	if caFile == "" {
		return address, tlsConfig, nil
	}
	ca, err := os.ReadFile(caFile)
	if c.CAFile == "" && errors.Is(err, os.ErrNotExist) {
		return address, tlsConfig, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("read server.ca_file: %w", err)
	}
	rootCAs := x509.NewCertPool()
	if !rootCAs.AppendCertsFromPEM(ca) {
		return "", nil, fmt.Errorf("server.ca_file must contain a PEM certificate")
	}
	tlsConfig.RootCAs = rootCAs
	return address, tlsConfig, nil
}
