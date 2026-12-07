// Package client 提供 Headless 和人类 Face 共用的 HTTPS 连接。
package client

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/config"
)

// Connection 是 Face 入口共用的已注册协议连接。
type Connection interface {
	RegisteredEnvelope() protocol.Envelope
	Send(protocol.Envelope) error
	Read() (protocol.Envelope, error)
	Close() error
}

// Connector 建立一条完成注册的 Face 协议连接。
type Connector interface {
	Connect(context.Context) (Connection, error)
}

// Dialer 保存建立 Face 连接所需的不可变配置。
type Dialer struct {
	serverURL string
	caFile    string
	creds     facehttp.Credentials
}

// Client 是一条已认证的 Face HTTPS 命令和事件连接。
type Client = facehttp.Client

// Dial 连接 Mind 并等待 Face 事件流就绪。
func Dial(cfg *config.Config) (*Client, error) {
	if cfg == nil {
		return nil, fmt.Errorf("Face config is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	connection, err := NewDialer(cfg).Connect(context.Background())
	if err != nil {
		return nil, err
	}
	result, ok := connection.(*Client)
	if !ok {
		return nil, fmt.Errorf("unexpected Face connection type")
	}
	return result, nil
}

// NewDialer 从配置创建可重复使用的 Face Connector。
func NewDialer(cfg *config.Config) *Dialer {
	if cfg == nil {
		return &Dialer{}
	}
	return &Dialer{
		serverURL: cfg.Server.URL, caFile: cfg.Server.TLSCAFile,
		creds: facehttp.Credentials{Label: cfg.Face.ID, Token: cfg.Server.Token, ApplicationKey: cfg.Server.ApplicationKey},
	}
}

// Connect 连接 Mind 并等待 Face 事件流就绪。
func (d *Dialer) Connect(ctx context.Context) (Connection, error) {
	if d == nil {
		return nil, fmt.Errorf("Face Dialer is required")
	}
	transport, err := facehttp.NewHTTPClient(d.caPath())
	if err != nil {
		return nil, err
	}
	session, err := facehttp.Dial(ctx, transport, d.serverURL, d.creds)
	if err != nil {
		return nil, fmt.Errorf("connect Face to Mind: %w", err)
	}
	return session, nil
}

func (d *Dialer) caPath() string {
	if d.caFile != "" {
		return d.caFile
	}
	server, err := facehttp.ParseServerURL(d.serverURL)
	if err != nil {
		return ""
	}
	host := server.Hostname()
	if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, ".half-pi", "run", "gateway-ca.pem")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return path
	}
	return ""
}
