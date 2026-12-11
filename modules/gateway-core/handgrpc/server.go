package handgrpc

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// Stream 是服务器端已收到注册消息的 Hand 流。
type Stream interface {
	Read() (protocol.Envelope, error)
	SendContext(context.Context, protocol.Envelope) error
	Ready(sessionID string) error
	Close() error
}

// AttachFunc 在 Hand 提交凭据后验证身份并接管流。认证成功后调用 Ready，
// 然后在回调内读取业务消息，直到收到错误或连接关闭。
type AttachFunc func(ctx context.Context, cred Credentials, stream Stream) error

// NewServer 创建仅提供 HandGateway 服务的 TLS gRPC 服务器。
func NewServer(tlsConfig *tls.Config, attach AttachFunc, options ...ServerOption) *grpc.Server {
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(secureTLS(tlsConfig))),
		grpc.MaxRecvMsgSize(maxMessageBytes), grpc.MaxSendMsgSize(maxMessageBytes),
		grpc.ConnectionTimeout(registrationTimeout),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 30 * time.Second, Timeout: 10 * time.Second}),
	)
	handler := &handServer{attach: attach}
	for _, option := range options {
		option(handler)
	}
	wire.RegisterHandGatewayServer(server, handler)
	return server
}

// ServerOption 配置 HandGateway 的可选功能。
type ServerOption func(*handServer)

type handServer struct {
	wire.UnimplementedHandGatewayServer
	attach                AttachFunc
	artifactUploadAuth    ArtifactUploadAuthenticator
	beginArtifactUpload   ArtifactUploadHandler
	artifactDownloadAuth  ArtifactTransferAuthenticator
	beginArtifactDownload ArtifactDownloadHandler
}

// Connect 处理 Hand 注册和后续业务流。
func (h *handServer) Connect(rpc wire.HandGateway_ConnectServer) error {
	first, err := readHello(rpc)
	if err != nil {
		return err
	}
	hello := first.GetHello()
	info := hello.GetInfo()
	if hello == nil || info == nil {
		return status.Error(codes.InvalidArgument, "first Hand stream message must register")
	}
	cred := Credentials{Label: hello.GetLabel(), Token: hello.GetToken(), ApplicationKey: hello.GetApplicationKey(),
		Info: protocol.HandInfo{
			OS: info.GetOs(), Arch: info.GetArch(), Hostname: info.GetHostname(), WorkDir: info.GetWorkDir(),
			Sandbox: decodeSandboxInfo(info.GetSandbox()),
		},
	}
	if err := validateCredentials(cred); err != nil {
		return err
	}
	if h.attach == nil {
		return status.Error(codes.Unavailable, "Hand registration is unavailable")
	}

	ctx, cancel := context.WithCancel(rpc.Context())
	defer cancel()
	stream := &serverStream{rpc: rpc, writer: newSender(ctx, cancel, rpc.Send), cancel: cancel}
	stream.writer.clear = clearMindMessageSecrets
	result := make(chan error, 1)
	go func() { result <- h.attach(ctx, cred, stream) }()
	select {
	case err := <-result:
		return sessionError(err)
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

func readHello(rpc wire.HandGateway_ConnectServer) (*wire.HandMessage, error) {
	first, err := readFirstFrame(rpc.Context(), rpc.Recv)
	if errors.Is(err, io.EOF) {
		return nil, status.Error(codes.InvalidArgument, "missing Hand registration message")
	}
	return first, err
}

func readFirstFrame[T any](ctx context.Context, recv func() (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, registrationTimeout)
	defer cancel()
	type frame struct {
		message T
		err     error
	}
	result := make(chan frame, 1)
	go func() {
		message, err := recv()
		result <- frame{message: message, err: err}
	}()
	select {
	case received := <-result:
		return received.message, received.err
	case <-ctx.Done():
		var zero T
		return zero, status.FromContextError(ctx.Err()).Err()
	}
}

func sessionError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	if s, ok := status.FromError(err); ok {
		return s.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	return status.Error(codes.Internal, "Hand session failed")
}

type serverStream struct {
	rpc       wire.HandGateway_ConnectServer
	writer    sender[*wire.MindMessage]
	cancel    context.CancelFunc
	readyMu   sync.Mutex
	sessionID string
}

// Ready 将 Mind 分配的连接标识下发给 Hand。
func (s *serverStream) Ready(sessionID string) error {
	if !validID(sessionID) {
		return status.Error(codes.Internal, "invalid Hand session identifier")
	}
	s.readyMu.Lock()
	defer s.readyMu.Unlock()
	if s.sessionID != "" {
		return status.Error(codes.FailedPrecondition, "Hand stream is already registered")
	}
	msg := &wire.MindMessage{Body: &wire.MindMessage_Ready{Ready: &wire.Ready{SessionId: sessionID}}}
	if err := s.writer.send(s.writer.ctx, msg); err != nil {
		return err
	}
	s.sessionID = sessionID
	return nil
}

func (s *serverStream) registeredID() string {
	s.readyMu.Lock()
	defer s.readyMu.Unlock()
	return s.sessionID
}

// Read 读取下一条已经认证的 Hand 业务消息。
func (s *serverStream) Read() (protocol.Envelope, error) {
	id := s.registeredID()
	if id == "" {
		return protocol.Envelope{}, status.Error(codes.FailedPrecondition, "Hand stream is not registered")
	}
	msg, err := s.rpc.Recv()
	if err != nil {
		return protocol.Envelope{}, err
	}
	env, err := decodeHand(msg)
	if err != nil {
		return protocol.Envelope{}, status.Error(codes.InvalidArgument, "invalid Hand stream message")
	}
	env.SessionID = id
	return env, nil
}

// SendContext 在当前认证流上向 Hand 发送业务消息。
func (s *serverStream) SendContext(ctx context.Context, env protocol.Envelope) error {
	if s.registeredID() == "" {
		return status.Error(codes.FailedPrecondition, "Hand stream is not registered")
	}
	msg, err := encodeMind(env)
	if err != nil {
		return err
	}
	return s.writer.send(ctx, msg)
}

// Close 终止服务器侧流并解除未完成的操作。
func (s *serverStream) Close() error {
	s.cancel()
	return nil
}
