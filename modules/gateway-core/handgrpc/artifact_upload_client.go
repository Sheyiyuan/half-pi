package handgrpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
)

// UploadArtifact 使用当前 Hand 的注册凭据和独立 gRPC 流上传一个文件。src
// 必须提供恰好 DeclaredSize 字节后返回 EOF。调用方负责关闭 src；若读取
// 可能阻塞，调用方须让 src 响应 ctx 取消。
func (c *Client) UploadArtifact(ctx context.Context, header ArtifactUploadHeader, src io.Reader) (ArtifactUploadResult, error) {
	var zero ArtifactUploadResult
	if err := validateArtifactUploadHeader(header); err != nil {
		return zero, err
	}
	if src == nil {
		return zero, status.Error(codes.InvalidArgument, "artifact upload source is required")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.writer.ctx, cancel)
	defer stop()
	stream, err := wire.NewHandGatewayClient(c.conn).UploadArtifact(ctx)
	if err != nil {
		return zero, err
	}

	first := &wire.ArtifactUploadChunk{Part: &wire.ArtifactUploadChunk_Header{Header: &wire.ArtifactUploadHeader{
		HandLabel: c.cred.Label, Token: c.cred.Token, ApplicationKey: c.cred.ApplicationKey,
		Ticket: header.Ticket, Filename: header.Filename, DeclaredSize: header.DeclaredSize,
	}}}
	if err := sendArtifactFrame(stream, first); err != nil {
		return zero, err
	}
	digest := sha256.New()
	for remaining := header.DeclaredSize; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return zero, status.FromContextError(err).Err()
		}
		data := make([]byte, min(remaining, MaxArtifactUploadChunkBytes))
		if _, err := io.ReadFull(src, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return zero, status.Error(codes.InvalidArgument, "artifact upload source is smaller than declared")
			}
			return zero, fmt.Errorf("read artifact upload source: %w", err)
		}
		digest.Write(data)
		if err := sendArtifactFrame(stream, &wire.ArtifactUploadChunk{Part: &wire.ArtifactUploadChunk_Data{Data: data}}); err != nil {
			return zero, err
		}
		remaining -= int64(len(data))
	}
	if err := ctx.Err(); err != nil {
		return zero, status.FromContextError(err).Err()
	}
	var extra [1]byte
	if _, err := io.ReadFull(src, extra[:]); !errors.Is(err, io.EOF) {
		if err != nil {
			return zero, fmt.Errorf("read artifact upload source: %w", err)
		}
		return zero, status.Error(codes.InvalidArgument, "artifact upload source is larger than declared")
	}

	commit := ArtifactUploadCommit{TotalBytes: header.DeclaredSize, SHA256: hex.EncodeToString(digest.Sum(nil))}
	last := &wire.ArtifactUploadChunk{Part: &wire.ArtifactUploadChunk_Commit{Commit: &wire.ArtifactUploadCommit{
		TotalBytes: commit.TotalBytes, Sha256: commit.SHA256,
	}}}
	if err := sendArtifactFrame(stream, last); err != nil {
		return zero, err
	}
	reply, err := stream.CloseAndRecv()
	if err != nil {
		return zero, err
	}
	result := ArtifactUploadResult{
		ArtifactID: reply.GetArtifactId(), SizeBytes: reply.GetSizeBytes(), SHA256: reply.GetSha256(), MediaType: reply.GetMediaType(),
	}
	if !validArtifactUploadResult(result, commit) {
		return zero, status.Error(codes.DataLoss, "invalid artifact upload response")
	}
	return result, nil
}

func sendArtifactFrame(stream wire.HandGateway_UploadArtifactClient, frame *wire.ArtifactUploadChunk) error {
	err := stream.Send(frame)
	if !errors.Is(err, io.EOF) {
		return err
	}
	// Send 可能只收到 EOF，须读取终态才能得到服务端拒绝原因。
	_, err = stream.CloseAndRecv()
	if err != nil {
		return err
	}
	return status.Error(codes.DataLoss, "artifact upload ended before all frames were sent")
}
