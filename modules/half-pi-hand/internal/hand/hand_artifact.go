package hand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/config"
)

const artifactTransferArg = "_artifact_transfer"

type artifactTransfer struct {
	Ticket   string `json:"ticket"`
	MaxBytes int64  `json:"max_bytes"`
}

type artifactUploader interface {
	UploadArtifact(context.Context, handgrpc.ArtifactUploadHeader, io.Reader) (handgrpc.ArtifactUploadResult, error)
}

// takeArtifactTransfer 取出仅用于传输的票据，使工具参数校验和审批摘要都保持原样。
func takeArtifactTransfer(rpc *protocol.RPC) (*artifactTransfer, error) {
	value, present := rpc.Args[artifactTransferArg]
	if rpc.Tool != "publish_file" && rpc.Tool != "fetch_artifact" {
		if present {
			return nil, errors.New("artifact transfer is only valid for artifact tools")
		}
		return nil, nil
	}
	if rpc.Background != nil {
		return nil, fmt.Errorf("%s requires a foreground run", rpc.Tool)
	}
	if !present {
		return nil, fmt.Errorf("%s requires an artifact transfer ticket", rpc.Tool)
	}
	delete(rpc.Args, artifactTransferArg)
	data, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("invalid artifact transfer ticket")
	}
	transfer, err := protocol.StrictDecode[artifactTransfer](data)
	if err != nil || transfer.MaxBytes <= 0 || len(transfer.Ticket) == 0 || len(transfer.Ticket) > 512 ||
		strings.IndexFunc(transfer.Ticket, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return nil, errors.New("invalid artifact transfer ticket")
	}
	return &transfer, nil
}

func (h *Hand) artifactPublisher(transfer artifactTransfer) tools.FilePublisher {
	return func(ctx context.Context, request tools.PublishFileRequest) (executor.ArtifactPublication, error) {
		var publication executor.ArtifactPublication
		uploader, ok := h.conn.(artifactUploader)
		if !ok {
			return publication, errors.New("当前连接不支持产物上传")
		}
		if err := ctx.Err(); err != nil {
			return publication, err
		}
		workDir, limit := h.artifactWorkspace()
		file, info, err := tools.OpenArtifactSource(workDir, request.Path)
		if err != nil {
			return publication, err
		}
		defer file.Close()
		limit = min(limit, transfer.MaxBytes)
		if info.Size() > limit {
			return publication, fmt.Errorf("文件超过上传上限（%d 字节）", limit)
		}

		uploadCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		stop := context.AfterFunc(uploadCtx, func() { _ = file.Close() })
		defer stop()
		filename := tools.ArtifactFilename(request.Path, request.DisplayName)
		result, err := uploader.UploadArtifact(uploadCtx, handgrpc.ArtifactUploadHeader{
			Ticket: transfer.Ticket, Filename: filename, DeclaredSize: info.Size(),
		}, file)
		if err != nil {
			return publication, fmt.Errorf("Mind 未接收产物: %w", err)
		}
		return executor.ArtifactPublication{
			ArtifactID: result.ArtifactID, Filename: filename, MediaType: result.MediaType,
			SizeBytes: result.SizeBytes, SHA256: result.SHA256,
		}, nil
	}
}

func (h *Hand) artifactWorkspace() (workDir string, limit int64) {
	limit = config.DefaultMaxArtifactBytes
	if h.cfg != nil {
		workDir = h.cfg.Hand.WorkDir
		if configured := h.cfg.Hand.Limits.MaxArtifactBytes; configured > 0 {
			limit = configured
		}
	}
	return workDir, limit
}
