package handgrpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
)

// DownloadArtifact 使用当前 Hand 的注册凭据下载产物，校验分帧、大小和 SHA-256。
// dst 可能在校验完成前收到部分数据，调用方应在成功后才发布文件。
func (c *Client) DownloadArtifact(ctx context.Context, request ArtifactDownloadRequest, maxBytes int64, dst io.Writer) (ArtifactDownloadHeader, error) {
	var zero ArtifactDownloadHeader
	if err := validateArtifactDownloadRequest(request); err != nil {
		return zero, err
	}
	if maxBytes < 0 || dst == nil {
		return zero, status.Error(codes.InvalidArgument, "artifact download requires a size limit and destination")
	}
	ctx, cancel := context.WithTimeout(ctx, artifactDownloadTimeout)
	defer cancel()
	stop := context.AfterFunc(c.writer.ctx, cancel)
	defer stop()
	stream, err := wire.NewHandGatewayClient(c.conn).DownloadArtifact(ctx, &wire.ArtifactDownloadRequest{
		HandLabel: c.cred.Label, Token: c.cred.Token, ApplicationKey: c.cred.ApplicationKey,
		Ticket: request.Ticket, ArtifactId: request.ArtifactID,
	}, grpc.MaxCallRecvMsgSize(MaxArtifactDownloadChunkBytes+1024))
	if err != nil {
		return zero, err
	}
	first, err := receiveArtifactDownloadFrame(stream)
	if err != nil {
		return zero, err
	}
	initial := first.GetHeader()
	header := ArtifactDownloadHeader{
		ArtifactID: initial.GetArtifactId(), Filename: initial.GetFilename(), MediaType: initial.GetMediaType(),
		TotalBytes: initial.GetTotalBytes(), SHA256: initial.GetSha256(),
	}
	if !validArtifactDownloadHeader(header, request.ArtifactID) {
		return zero, status.Error(codes.DataLoss, "invalid initial artifact download header")
	}
	if header.TotalBytes > maxBytes {
		return zero, status.Error(codes.ResourceExhausted, "artifact exceeds download limit")
	}
	if err := receiveArtifactDownloadData(stream, header, dst); err != nil {
		return zero, err
	}
	return header, nil
}

func receiveArtifactDownloadData(stream wire.HandGateway_DownloadArtifactClient, header ArtifactDownloadHeader, dst io.Writer) error {
	digest := sha256.New()
	var size int64
	for {
		frame, err := receiveArtifactDownloadFrame(stream)
		if err != nil {
			return err
		}
		switch part := frame.GetPart().(type) {
		case *wire.ArtifactDownloadChunk_Data:
			data := part.Data
			if len(data) == 0 || len(data) > MaxArtifactDownloadChunkBytes || int64(len(data)) > header.TotalBytes-size {
				return status.Error(codes.DataLoss, "invalid artifact download data size")
			}
			n, err := dst.Write(data)
			if err != nil {
				return fmt.Errorf("write artifact download destination: %w", err)
			}
			if n != len(data) {
				return fmt.Errorf("write artifact download destination: %w", io.ErrShortWrite)
			}
			digest.Write(data)
			size += int64(n)
		case *wire.ArtifactDownloadChunk_Commit:
			if part.Commit == nil || part.Commit.GetTotalBytes() != size || size != header.TotalBytes ||
				part.Commit.GetSha256() != header.SHA256 || hex.EncodeToString(digest.Sum(nil)) != header.SHA256 {
				return status.Error(codes.DataLoss, "artifact download size or digest does not match")
			}
			if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
				if err != nil {
					return err
				}
				return status.Error(codes.DataLoss, "artifact download commit must be the final frame")
			}
			return nil
		default:
			return status.Error(codes.DataLoss, "unexpected artifact download frame")
		}
	}
}

func receiveArtifactDownloadFrame(stream wire.HandGateway_DownloadArtifactClient) (*wire.ArtifactDownloadChunk, error) {
	frame, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return nil, status.Error(codes.DataLoss, "artifact download ended before commit")
	}
	return frame, err
}
