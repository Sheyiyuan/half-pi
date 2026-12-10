package handgrpc

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ArtifactTransferIdentity 标识当前凭据绑定的在线 Hand 控制连接。
type ArtifactTransferIdentity struct {
	HandID    string
	SessionID string
}

// ArtifactTransferAuthenticator 核对 Hand 标签和凭据，并解析其在线控制连接。
type ArtifactTransferAuthenticator func(context.Context, Credentials) (ArtifactTransferIdentity, error)

func authenticateArtifactTransfer(ctx context.Context, authenticate ArtifactTransferAuthenticator, cred Credentials, failure string) (ArtifactTransferIdentity, error) {
	identity, err := authenticate(ctx, cred)
	if ctx.Err() != nil {
		return ArtifactTransferIdentity{}, status.FromContextError(ctx.Err()).Err()
	}
	if err != nil || !validID(identity.HandID) || !validID(identity.SessionID) {
		return ArtifactTransferIdentity{}, status.Error(codes.Unauthenticated, failure)
	}
	return identity, nil
}

func artifactTransferError(err error, failure string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	var grpcError interface{ GRPCStatus() *status.Status }
	if errors.As(err, &grpcError) {
		if s := grpcError.GRPCStatus(); s != nil {
			return s.Err()
		}
	}
	return status.Error(codes.Internal, failure)
}
