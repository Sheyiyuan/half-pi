package handgrpc

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// Client 是完成注册后的 Hand gRPC 流。
type Client struct {
	conn      *grpc.ClientConn
	stream    wire.HandGateway_ConnectClient
	writer    sender[*wire.HandMessage]
	cancel    context.CancelFunc
	cred      Credentials
	sessionID string
	closeOnce sync.Once
	closeErr  error
}

// Dial 建立到 Mind host:port 的 TLS 双向流并完成 Hand 注册。
func Dial(ctx context.Context, address string, tlsConfig *tls.Config, cred Credentials) (*Client, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" || strings.TrimSpace(address) != address || tlsConfig == nil || tlsConfig.InsecureSkipVerify {
		return nil, status.Error(codes.InvalidArgument, "Hand dial requires an address and verified TLS")
	}
	if err := validateCredentials(cred); err != nil {
		return nil, err
	}
	target := (&url.URL{Scheme: "dns", Path: "/" + address}).String()
	conn, err := grpc.NewClient(target,
		grpc.WithTransportCredentials(credentials.NewTLS(secureTLS(tlsConfig))),
		grpc.WithDisableRetry(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMessageBytes), grpc.MaxCallSendMsgSize(maxMessageBytes)),
	)
	if err != nil {
		return nil, err
	}
	return registerClient(ctx, conn, cred)
}

func registerClient(ctx context.Context, conn *grpc.ClientConn, cred Credentials) (*Client, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	helloCtx, stopHelloDeadline := context.WithTimeout(ctx, registrationTimeout)
	defer stopHelloDeadline()
	stopCancel := context.AfterFunc(helloCtx, cancel)
	defer stopCancel()
	registered := false
	defer func() {
		if !registered {
			cancel()
			_ = conn.Close()
		}
	}()

	stream, err := wire.NewHandGatewayClient(conn).Connect(streamCtx)
	if err != nil {
		return nil, registrationError(helloCtx, err)
	}
	hello := &wire.HandMessage{Body: &wire.HandMessage_Hello{Hello: &wire.Hello{
		Label: cred.Label, Token: cred.Token, ApplicationKey: cred.ApplicationKey,
		Info: &wire.DeviceInfo{
			Os: cred.Info.OS, Arch: cred.Info.Arch, Hostname: cred.Info.Hostname, WorkDir: cred.Info.WorkDir,
			Sandbox: encodeSandboxInfo(cred.Info.Sandbox),
		},
	}}}
	if err := stream.Send(hello); err != nil && err != io.EOF {
		return nil, registrationError(helloCtx, err)
	}
	message, err := stream.Recv()
	if err != nil {
		return nil, registrationError(helloCtx, err)
	}
	ready := message.GetReady()
	if ready == nil || !validID(ready.GetSessionId()) {
		return nil, status.Error(codes.DataLoss, "invalid Hand registration response")
	}
	if !stopCancel() {
		return nil, registrationError(helloCtx, streamCtx.Err())
	}

	registered = true
	return &Client{
		conn: conn, stream: stream, writer: newSender(streamCtx, cancel, stream.Send),
		cancel: cancel, cred: cred, sessionID: ready.GetSessionId(),
	}, nil
}

func registrationError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if err == io.EOF {
		return status.Error(codes.Unavailable, "Hand stream closed before registration")
	}
	return err
}

// LocalID 返回 Hand 注册所用的标签。
func (c *Client) LocalID() string { return c.cred.Label }

// SessionID 返回 Mind 为当前认证流签发的连接标识。
func (c *Client) SessionID() string { return c.sessionID }

// Read 读取下一条 Mind 业务消息，供单个接收方调用。
func (c *Client) Read() (protocol.Envelope, error) {
	message, err := c.stream.Recv()
	if err != nil {
		return protocol.Envelope{}, err
	}
	env, err := decodeMind(message)
	if err != nil {
		return protocol.Envelope{}, status.Error(codes.DataLoss, "invalid Mind stream message")
	}
	env.SessionID = c.sessionID
	return env, nil
}

// Send 向 Mind 发送 Hand 业务消息。
func (c *Client) Send(env protocol.Envelope) error {
	message, err := encodeHand(env)
	if err != nil {
		return err
	}
	return c.writer.send(c.writer.ctx, message)
}

// Close 关闭 gRPC 流并解除未完成的读取和写入。
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.cancel()
		c.closeErr = c.conn.Close()
	})
	return c.closeErr
}
