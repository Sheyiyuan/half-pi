package handgrpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// MaxArtifactDownloadChunkBytes 是下载流单个数据帧允许携带的最大字节数。
const MaxArtifactDownloadChunkBytes = 256 << 10

const artifactDownloadTimeout = 5 * time.Minute

// ArtifactDownloadRequest 是目标产物及其一次性下载票据。
type ArtifactDownloadRequest struct {
	Ticket     string
	ArtifactID string
}

// ArtifactDownloadHeader 描述提交后的产物和它的预期大小、摘要。
type ArtifactDownloadHeader struct {
	ArtifactID string
	Filename   string
	MediaType  string
	TotalBytes int64
	SHA256     string
}

// ArtifactDownloadHandler 校验当前 Hand、控制连接、run 和产物，原子消费票据，
// 并返回不超过票据大小限制的文件。传输层负责关闭返回的文件。若返回 gRPC
// status，其消息必须适合发给 Hand。文件读取须响应 ctx 取消。
type ArtifactDownloadHandler func(context.Context, ArtifactTransferIdentity, ArtifactDownloadRequest) (ArtifactDownloadHeader, io.ReadCloser, error)

// WithArtifactDownload 为独立下载 RPC 安装认证和票据接纳回调。两个回调均须提供。
func WithArtifactDownload(authenticate ArtifactTransferAuthenticator, begin ArtifactDownloadHandler) ServerOption {
	return func(server *handServer) {
		server.artifactDownloadAuth = authenticate
		server.beginArtifactDownload = begin
	}
}

// DownloadArtifact 验证 Hand 的在线身份并将产物分帧传输。
func (h *handServer) DownloadArtifact(first *wire.ArtifactDownloadRequest, rpc wire.HandGateway_DownloadArtifactServer) error {
	if h.artifactDownloadAuth == nil || h.beginArtifactDownload == nil {
		return status.Error(codes.Unimplemented, "artifact download is unavailable")
	}
	cred := Credentials{Label: first.GetHandLabel(), Token: first.GetToken(), ApplicationKey: first.GetApplicationKey()}
	if err := validateCredentials(cred); err != nil {
		return err
	}
	request := ArtifactDownloadRequest{Ticket: first.GetTicket(), ArtifactID: first.GetArtifactId()}
	if err := validateArtifactDownloadRequest(request); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(rpc.Context(), artifactDownloadTimeout)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- h.streamArtifactDownload(ctx, rpc, cred, request) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

func (h *handServer) streamArtifactDownload(ctx context.Context, rpc wire.HandGateway_DownloadArtifactServer, cred Credentials, request ArtifactDownloadRequest) error {
	identity, err := authenticateArtifactTransfer(ctx, h.artifactDownloadAuth, cred, "Hand download authentication failed")
	if err != nil {
		return err
	}
	header, source, err := h.beginArtifactDownload(ctx, identity, request)
	if source != nil {
		defer source.Close()
	}
	if err != nil {
		return artifactTransferError(err, "artifact download failed")
	}
	if source == nil || !validArtifactDownloadHeader(header, request.ArtifactID) {
		return status.Error(codes.Internal, "invalid artifact download source")
	}
	first := &wire.ArtifactDownloadChunk{Part: &wire.ArtifactDownloadChunk_Header{Header: &wire.ArtifactDownloadHeader{
		ArtifactId: header.ArtifactID, Filename: header.Filename, MediaType: header.MediaType,
		TotalBytes: header.TotalBytes, Sha256: header.SHA256,
	}}}
	if err := rpc.Send(first); err != nil {
		return err
	}
	if err := sendArtifactDownloadData(ctx, rpc, source, header); err != nil {
		return err
	}
	current, err := authenticateArtifactTransfer(ctx, h.artifactDownloadAuth, cred, "Hand download authentication failed")
	if err != nil {
		return err
	}
	if current != identity {
		return status.Error(codes.Unauthenticated, "Hand download connection changed")
	}
	return rpc.Send(&wire.ArtifactDownloadChunk{Part: &wire.ArtifactDownloadChunk_Commit{Commit: &wire.ArtifactDownloadCommit{
		TotalBytes: header.TotalBytes, Sha256: header.SHA256,
	}}})
}

func sendArtifactDownloadData(ctx context.Context, rpc wire.HandGateway_DownloadArtifactServer, source io.Reader, header ArtifactDownloadHeader) error {
	digest := sha256.New()
	for remaining := header.TotalBytes; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}
		data := make([]byte, min(remaining, MaxArtifactDownloadChunkBytes))
		if _, err := io.ReadFull(source, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return status.Error(codes.DataLoss, "artifact download source is smaller than declared")
			}
			return artifactTransferError(err, "artifact download failed")
		}
		digest.Write(data)
		if err := rpc.Send(&wire.ArtifactDownloadChunk{Part: &wire.ArtifactDownloadChunk_Data{Data: data}}); err != nil {
			return err
		}
		remaining -= int64(len(data))
	}
	var extra [1]byte
	_, err := io.ReadFull(source, extra[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return artifactTransferError(err, "artifact download failed")
	}
	if err == nil || hex.EncodeToString(digest.Sum(nil)) != header.SHA256 {
		return status.Error(codes.DataLoss, "artifact download source does not match its size or digest")
	}
	return nil
}

func validateArtifactDownloadRequest(request ArtifactDownloadRequest) error {
	if !validID(request.Ticket) || !protocol.ValidArtifactID(request.ArtifactID) {
		return status.Error(codes.InvalidArgument, "invalid artifact download request")
	}
	return nil
}

func validArtifactDownloadHeader(header ArtifactDownloadHeader, artifactID string) bool {
	return header.ArtifactID == artifactID &&
		protocol.ValidArtifactMetadata(header.ArtifactID, header.Filename, header.MediaType, header.TotalBytes, header.SHA256)
}
