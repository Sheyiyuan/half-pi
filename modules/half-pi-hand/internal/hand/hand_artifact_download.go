package hand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

type artifactDownloader interface {
	DownloadArtifact(context.Context, handgrpc.ArtifactDownloadRequest, int64, io.Writer) (handgrpc.ArtifactDownloadHeader, error)
}

func (h *Hand) artifactFetcher(transfer artifactTransfer) tools.FileFetcher {
	return func(ctx context.Context, request tools.FetchArtifactRequest) (executor.ArtifactPublication, error) {
		downloader, ok := h.conn.(artifactDownloader)
		if !ok {
			return executor.ArtifactPublication{}, errors.New("当前连接不支持附件下载")
		}
		workDir, localLimit := h.artifactWorkspace()
		limit := min(localLimit, transfer.MaxBytes)
		downloadCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return tools.WriteArtifactDestination(downloadCtx, workDir, request.Path, request.ArtifactID, limit, func(dst io.Writer) (executor.ArtifactPublication, error) {
			header, err := downloader.DownloadArtifact(downloadCtx, handgrpc.ArtifactDownloadRequest{
				Ticket: transfer.Ticket, ArtifactID: request.ArtifactID,
			}, limit, dst)
			if err != nil {
				return executor.ArtifactPublication{}, fmt.Errorf("从 Mind 下载附件: %w", err)
			}
			return executor.ArtifactPublication{
				ArtifactID: header.ArtifactID, Filename: header.Filename, MediaType: header.MediaType,
				SizeBytes: header.TotalBytes, SHA256: header.SHA256,
			}, nil
		})
	}
}
