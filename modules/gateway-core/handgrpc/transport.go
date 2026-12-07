// Package handgrpc 提供 Mind 与 Hand 之间经过 TLS 认证的 gRPC 传输。
package handgrpc

import (
	"context"
	"crypto/tls"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const (
	maxMessageBytes     = 10 << 20
	registrationTimeout = 10 * time.Second
	writeTimeout        = 5 * time.Second
)

// Credentials 是 Hand 通过 TLS 提交的注册凭据和静态设备信息。
type Credentials struct {
	Label          string
	Token          string
	ApplicationKey string
	Info           protocol.HandInfo
}

func validateCredentials(cred Credentials) error {
	if !validID(cred.Label) || cred.Token == "" || cred.ApplicationKey == "" ||
		len(cred.Token) > 1024 || len(cred.ApplicationKey) > 1024 {
		return status.Error(codes.InvalidArgument, "invalid Hand registration credentials")
	}
	if len(cred.Info.OS) > 128 || len(cred.Info.Arch) > 128 ||
		len(cred.Info.Hostname) > 1024 || len(cred.Info.WorkDir) > 16<<10 {
		return status.Error(codes.InvalidArgument, "invalid Hand device information")
	}
	return nil
}

func validID(id string) bool {
	return id != "" && len(id) <= 128 && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "\r\n\x00")
}

func secureTLS(config *tls.Config) *tls.Config {
	if config == nil {
		return &tls.Config{MinVersion: tls.VersionTLS12}
	}
	config = config.Clone()
	if config.MinVersion < tls.VersionTLS12 {
		config.MinVersion = tls.VersionTLS12
	}
	return config
}

// sender 在每条流中串行写入。传输阻塞超时后关闭整条流，避免后续
// 消息与已无法确认送达的消息争用写入顺序。
type sender[T any] struct {
	ctx    context.Context
	cancel context.CancelFunc
	gate   chan struct{}
	write  func(T) error
}

func newSender[T any](ctx context.Context, cancel context.CancelFunc, write func(T) error) sender[T] {
	return sender[T]{ctx: ctx, cancel: cancel, gate: make(chan struct{}, 1), write: write}
}

func (s *sender[T]) send(ctx context.Context, message T) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()

	select {
	case s.gate <- struct{}{}:
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case <-s.ctx.Done():
		return status.FromContextError(s.ctx.Err()).Err()
	}
	if err := ctx.Err(); err != nil {
		<-s.gate
		return status.FromContextError(err).Err()
	}
	if err := s.ctx.Err(); err != nil {
		<-s.gate
		return status.FromContextError(err).Err()
	}

	result := make(chan error, 1)
	go func() {
		err := s.write(message)
		<-s.gate
		result <- err
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		s.cancel()
		return status.FromContextError(ctx.Err()).Err()
	case <-s.ctx.Done():
		return status.FromContextError(s.ctx.Err()).Err()
	}
}
