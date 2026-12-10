package remoteexec

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

// ArtifactTransferArgument 是仅由 Mind 注入的 RPC 传输字段，在 Hand 审批前移除。
const ArtifactTransferArgument = "_artifact_transfer"

// ArtifactTransferIssuer 为已审批的 run 签发一次性上传票据。
type ArtifactTransferIssuer func(ctx context.Context, run Run, request tools.PublishFileRequest, validate func() bool) (ticket string, maxBytes int64, revoke func(), err error)

// ArtifactDownloadIssuer 为已审批的 run 签发指定附件的一次性下载票据。
type ArtifactDownloadIssuer func(ctx context.Context, run Run, artifactID string, validate func() bool) (ticket string, maxBytes int64, revoke func(), err error)

// SetArtifactService 在开始接收 Hand 连接前绑定票据签发和产物查询。
func (a *Authority) SetArtifactService(issue ArtifactTransferIssuer, read func(context.Context, string) (protocol.ArtifactRef, error)) {
	a.issueArtifact, a.readArtifact = issue, read
}

// SetArtifactDownloadIssuer 在开始接收 Hand 连接前绑定下载票据签发。
func (a *Authority) SetArtifactDownloadIssuer(issue ArtifactDownloadIssuer) {
	a.issueDownload = issue
}

// PrepareArtifactTransfer 为已审批的前台文件传输 run 签发票据，并返回撤销函数。
func (a *Authority) PrepareArtifactTransfer(ctx context.Context, peer *hub.Peer, rpc *protocol.RPC) (func(), error) {
	run, ok := a.Registry.Snapshot(rpc.RunID)
	if !ok || run.Status != protocol.RunApproved || run.Tool != rpc.Tool ||
		run.DurableTask || run.HandID != peer.ID || run.ConnectionID != peer.SessionID() ||
		a.Hub.PeerByType(hub.PeerHand, peer.ID) != peer {
		return nil, fmt.Errorf("传输文件需要当前 Hand 连接的已审批执行")
	}
	args, err := json.Marshal(rpc.Args)
	if err != nil {
		return nil, fmt.Errorf("编码文件传输参数: %w", err)
	}
	active := func() bool {
		if ctx.Err() != nil || a.Hub.PeerByType(hub.PeerHand, peer.ID) != peer {
			return false
		}
		current, ok := a.Registry.Snapshot(run.ID)
		return ok && (current.Status == protocol.RunSent || current.Status == protocol.RunAccepted ||
			current.Status == protocol.RunRunning)
	}
	var ticket string
	var maxBytes int64
	var revoke func()
	switch run.Tool {
	case "publish_file":
		if a.issueArtifact == nil {
			return nil, fmt.Errorf("产物上传服务未配置")
		}
		var request tools.PublishFileRequest
		if err := json.Unmarshal(args, &request); err != nil {
			return nil, fmt.Errorf("读取发布参数: %w", err)
		}
		ticket, maxBytes, revoke, err = a.issueArtifact(ctx, run, request, active)
	case "fetch_artifact":
		if a.issueDownload == nil {
			return nil, fmt.Errorf("产物下载服务未配置")
		}
		if !requestctx.AllowsArtifactFetch(ctx, run.SessionID, run.Metadata.PrincipalID) {
			return nil, fmt.Errorf("会话附件权限已失效")
		}
		var request tools.FetchArtifactRequest
		if err := json.Unmarshal(args, &request); err != nil {
			return nil, fmt.Errorf("读取下载参数: %w", err)
		}
		ticket, maxBytes, revoke, err = a.issueDownload(ctx, run, request.ArtifactID, func() bool {
			return active() && requestctx.AllowsArtifactFetch(ctx, run.SessionID, run.Metadata.PrincipalID)
		})
	default:
		return nil, fmt.Errorf("该工具不支持产物传输")
	}
	if err != nil {
		return nil, fmt.Errorf("签发文件传输票据: %w", err)
	}
	rpc.Args[ArtifactTransferArgument] = map[string]any{"ticket": ticket, "max_bytes": maxBytes}
	return revoke, nil
}

// AuthenticateArtifactUpload 验证当前凭据并绑定已在线的控制连接。
func (a *Authority) AuthenticateArtifactUpload(ctx context.Context, cred handgrpc.Credentials) (handgrpc.ArtifactUploadIdentity, error) {
	if err := ctx.Err(); err != nil {
		return handgrpc.ArtifactUploadIdentity{}, err
	}
	peer := a.Hub.PeerByType(hub.PeerHand, cred.Label)
	if peer == nil || !a.Hub.AuthorizeTransport(hub.PeerKey{Type: hub.PeerHand, Label: cred.Label},
		cred.Token, cred.ApplicationKey, peer.SessionID()) || a.Hub.PeerByType(hub.PeerHand, cred.Label) != peer {
		return handgrpc.ArtifactUploadIdentity{}, hub.ErrTransportUnauthenticated
	}
	return handgrpc.ArtifactUploadIdentity{HandID: peer.ID, SessionID: peer.SessionID()}, nil
}

func (a *Authority) verifyArtifactResult(peer *hub.Peer, result *protocol.RPCResult) {
	run, ok := a.Registry.Snapshot(result.RunID)
	if !ok || run.HandID != peer.ID || run.ConnectionID != peer.SessionID() {
		return
	}
	if run.Tool != "publish_file" || !result.Success {
		blocks := result.Blocks[:0]
		for _, block := range result.Blocks {
			if block.Kind != protocol.ToolResultBlockArtifact {
				blocks = append(blocks, block)
			}
		}
		result.Blocks = blocks
		return
	}
	if a.readArtifact != nil && len(result.Blocks) == 1 && result.Blocks[0].Kind == protocol.ToolResultBlockArtifact {
		block := result.Blocks[0]
		receipt, err := executor.ParseArtifactBlock(executor.ResultBlock{
			Kind: executor.ResultBlockArtifact, Content: block.Content, Truncated: block.Truncated,
		})
		if err == nil {
			record, err := a.readArtifact(context.Background(), receipt.ArtifactID)
			if err == nil && record.SHA256 == receipt.SHA256 && record.SizeBytes == receipt.SizeBytes &&
				record.ConversationID == run.SessionID && record.RunID == run.ID && record.HandID == peer.ID {
				receipt.Filename, receipt.MediaType = record.Filename, record.MediaType
				body, _ := json.Marshal(receipt)
				result.Blocks[0] = protocol.ToolResultBlock{
					Kind: protocol.ToolResultBlockArtifact, Title: record.Title, Content: string(body), Bytes: len(body),
				}
				result.Output = fmt.Sprintf("已将文件发送给用户：%s (%s, %d 字节, artifact_id=%s, sha256=%s)",
					receipt.Filename, receipt.MediaType, receipt.SizeBytes, receipt.ArtifactID, receipt.SHA256)
				return
			}
		}
	}
	result.Success, result.Output, result.Blocks = false, "", nil
	result.Error = "Hand 返回的文件回执与 Mind 已提交的产物不匹配"
}
