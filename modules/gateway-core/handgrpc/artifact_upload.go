package handgrpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// MaxArtifactUploadChunkBytes 是上传流单个数据帧允许携带的最大字节数。
const MaxArtifactUploadChunkBytes = 256 << 10

// ArtifactUploadHeader 是一个上传的票据、展示文件名和声明大小。
type ArtifactUploadHeader struct {
	Ticket       string
	Filename     string
	DeclaredSize int64
}

// ArtifactUploadIdentity 是上传回调使用的 Hand 控制连接身份。
type ArtifactUploadIdentity = ArtifactTransferIdentity

// ArtifactUploadCommit 是已验证的文件总字节数和小写十六进制 SHA-256。
type ArtifactUploadCommit struct {
	TotalBytes int64
	SHA256     string
}

// ArtifactUploadResult 是 Mind 提交产物后返回的回执。
type ArtifactUploadResult struct {
	ArtifactID string
	SizeBytes  int64
	SHA256     string
	MediaType  string
}

// ArtifactUploadAuthenticator 核对当前 Hand 的标签及两项秘密，并解析其在线控制连接。
// 开始接收和提交前均会调用它。失败时传输层返回统一的认证错误。
type ArtifactUploadAuthenticator = ArtifactTransferAuthenticator

// ArtifactUploadHandler 在身份验证后校验并原子消费一次性票据。实现必须核对票据
// 所属 Hand、原控制连接和 run，并在接受前检查声明大小及存储配额。
// 若返回 gRPC status，其消息必须适合发给 Hand。
type ArtifactUploadHandler func(context.Context, ArtifactUploadIdentity, ArtifactUploadHeader) (ArtifactUploadSink, error)

// ArtifactUploadSink 接收已通过帧和大小检查的数据。MaxBytes 返回票据的上传上限。
// Commit 在全部数据及摘要验证后提交产物。Close 释放资源并丢弃未提交的数据。
// 若返回 gRPC status，其消息必须适合发给 Hand。
type ArtifactUploadSink interface {
	io.WriteCloser
	MaxBytes() int64
	Commit(context.Context, ArtifactUploadCommit) (ArtifactUploadResult, error)
}

// WithArtifactUpload 为独立上传 RPC 安装认证和票据接纳回调。两个回调均须提供。
func WithArtifactUpload(authenticate ArtifactUploadAuthenticator, begin ArtifactUploadHandler) ServerOption {
	return func(server *handServer) {
		server.artifactUploadAuth = authenticate
		server.beginArtifactUpload = begin
	}
}

// UploadArtifact 验证上传身份和消息帧，将校验后的数据流交给文件存储实现。
func (h *handServer) UploadArtifact(rpc wire.HandGateway_UploadArtifactServer) error {
	if h.artifactUploadAuth == nil || h.beginArtifactUpload == nil {
		return status.Error(codes.Unimplemented, "artifact upload is unavailable")
	}
	ctx := rpc.Context()
	first, err := readFirstFrame(ctx, rpc.Recv)
	if errors.Is(err, io.EOF) {
		return status.Error(codes.InvalidArgument, "missing artifact upload header")
	}
	if err != nil {
		return err
	}
	initial := first.GetHeader()
	if initial == nil {
		return status.Error(codes.InvalidArgument, "first artifact upload frame must be a header")
	}
	cred := Credentials{
		Label: initial.GetHandLabel(), Token: initial.GetToken(), ApplicationKey: initial.GetApplicationKey(),
	}
	if err := validateCredentials(cred); err != nil {
		return err
	}
	header := ArtifactUploadHeader{
		Ticket: initial.GetTicket(), Filename: initial.GetFilename(), DeclaredSize: initial.GetDeclaredSize(),
	}
	if err := validateArtifactUploadHeader(header); err != nil {
		return err
	}

	identity, err := h.authenticateArtifactUpload(ctx, cred)
	if err != nil {
		return err
	}
	sink, err := h.beginArtifactUpload(ctx, identity, header)
	if err != nil {
		return artifactUploadError(err)
	}
	if sink == nil {
		return status.Error(codes.Internal, "artifact upload sink is unavailable")
	}
	defer sink.Close()
	if header.DeclaredSize > sink.MaxBytes() {
		return status.Error(codes.ResourceExhausted, "artifact exceeds upload limit")
	}

	commit, err := receiveArtifact(rpc, sink, header.DeclaredSize)
	if err != nil {
		return err
	}
	current, err := h.authenticateArtifactUpload(ctx, cred)
	if err != nil {
		return err
	}
	if current != identity {
		return status.Error(codes.Unauthenticated, "Hand upload connection changed")
	}
	result, err := sink.Commit(ctx, commit)
	if err != nil {
		return artifactUploadError(err)
	}
	if !validArtifactUploadResult(result, commit) {
		return status.Error(codes.Internal, "invalid artifact upload result")
	}
	return rpc.SendAndClose(&wire.ArtifactUploadResult{
		ArtifactId: result.ArtifactID, SizeBytes: result.SizeBytes, Sha256: result.SHA256, MediaType: result.MediaType,
	})
}

func (h *handServer) authenticateArtifactUpload(ctx context.Context, cred Credentials) (ArtifactUploadIdentity, error) {
	return authenticateArtifactTransfer(ctx, h.artifactUploadAuth, cred, "Hand upload authentication failed")
}

func receiveArtifact(rpc wire.HandGateway_UploadArtifactServer, dst io.Writer, declaredSize int64) (ArtifactUploadCommit, error) {
	var commit ArtifactUploadCommit
	digest := sha256.New()
	for {
		frame, err := rpc.Recv()
		if errors.Is(err, io.EOF) {
			return commit, status.Error(codes.InvalidArgument, "missing artifact upload commit")
		}
		if err != nil {
			return commit, err
		}
		switch part := frame.GetPart().(type) {
		case *wire.ArtifactUploadChunk_Data:
			data := part.Data
			if len(data) == 0 {
				return commit, status.Error(codes.InvalidArgument, "empty artifact upload data frame")
			}
			if len(data) > MaxArtifactUploadChunkBytes || int64(len(data)) > declaredSize-commit.TotalBytes {
				return commit, status.Error(codes.ResourceExhausted, "artifact upload data exceeds size limit")
			}
			n, err := dst.Write(data)
			if err != nil {
				return commit, artifactUploadError(err)
			}
			if n != len(data) {
				return commit, artifactUploadError(io.ErrShortWrite)
			}
			digest.Write(data)
			commit.TotalBytes += int64(len(data))
		case *wire.ArtifactUploadChunk_Commit:
			commit.SHA256 = hex.EncodeToString(digest.Sum(nil))
			if part.Commit == nil || part.Commit.GetTotalBytes() != commit.TotalBytes ||
				declaredSize != commit.TotalBytes || part.Commit.GetSha256() != commit.SHA256 {
				return commit, status.Error(codes.InvalidArgument, "artifact upload size or digest does not match")
			}
			// 客户端必须关闭发送端，确保提交帧后没有额外数据。
			if _, err := rpc.Recv(); !errors.Is(err, io.EOF) {
				if err != nil {
					return commit, err
				}
				return commit, status.Error(codes.InvalidArgument, "artifact upload commit must be the final frame")
			}
			return commit, nil
		default:
			return commit, status.Error(codes.InvalidArgument, "unexpected artifact upload frame")
		}
	}
}

func validateArtifactUploadHeader(header ArtifactUploadHeader) error {
	if header.Ticket == "" || header.Filename == "" || header.DeclaredSize < 0 {
		return status.Error(codes.InvalidArgument, "invalid artifact upload header")
	}
	return nil
}

func validArtifactUploadResult(result ArtifactUploadResult, commit ArtifactUploadCommit) bool {
	return protocol.ValidArtifactID(result.ArtifactID) && result.SizeBytes == commit.TotalBytes &&
		result.SHA256 == commit.SHA256 && result.MediaType != ""
}

func artifactUploadError(err error) error {
	return artifactTransferError(err, "artifact upload failed")
}
