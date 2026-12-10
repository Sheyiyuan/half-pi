package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

type artifactPublisher struct {
	service *artifact.Service
	workDir string
}

// SetArtifactService 将本机文件传输工具绑定到会话工作区及 Mind 产物服务。
func (c *Core) SetArtifactService(service *artifact.Service, workDir string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.artifactPublisher = artifactPublisher{service: service, workDir: workDir}
}

func (p artifactPublisher) publish(ctx context.Context, request tools.PublishFileRequest) (executor.ArtifactPublication, error) {
	meta, ok := executor.LifecycleMetaFromContext(ctx)
	if !ok || meta.ConversationID == "" || requestctx.Auxiliary(ctx) {
		return executor.ArtifactPublication{}, fmt.Errorf("publish_file 只支持会话内前台执行")
	}
	return p.service.PublishLocal(ctx, artifact.Binding{
		ConversationID: meta.ConversationID, PrincipalID: artifactPrincipal(ctx),
		RequestID: requestctx.RequestID(ctx), Path: request.Path, Title: request.Title, DisplayName: request.DisplayName,
	}, p.workDir)
}

func (p artifactPublisher) fetch(ctx context.Context, request tools.FetchArtifactRequest) (executor.ArtifactPublication, error) {
	meta, ok := executor.LifecycleMetaFromContext(ctx)
	principalID := artifactPrincipal(ctx)
	if !ok || meta.ConversationID == "" || requestctx.Auxiliary(ctx) ||
		!requestctx.AllowsArtifactFetch(ctx, meta.ConversationID, principalID) {
		return executor.ArtifactPublication{}, fmt.Errorf("fetch_artifact 需要当前会话的前台执行权限")
	}
	return tools.WriteArtifactDestination(ctx, p.workDir, request.Path, request.ArtifactID, p.service.MaxFileBytes(), func(dst io.Writer) (executor.ArtifactPublication, error) {
		file, record, err := p.service.OpenForConversation(ctx, meta.ConversationID, principalID, request.ArtifactID)
		if err != nil {
			return executor.ArtifactPublication{}, fmt.Errorf("打开会话附件: %w", err)
		}
		defer file.Close()
		if _, err := io.Copy(dst, file); err != nil {
			return executor.ArtifactPublication{}, fmt.Errorf("写入会话附件: %w", err)
		}
		if !requestctx.AllowsArtifactFetch(ctx, meta.ConversationID, principalID) {
			return executor.ArtifactPublication{}, fmt.Errorf("会话附件权限已失效")
		}
		if _, err := p.service.GetForConversation(ctx, meta.ConversationID, principalID, request.ArtifactID); err != nil {
			return executor.ArtifactPublication{}, fmt.Errorf("会话附件已失效: %w", err)
		}
		return executor.ArtifactPublication{
			ArtifactID: record.ID, Filename: record.Filename, MediaType: record.MediaType, SizeBytes: record.SizeBytes, SHA256: record.SHA256,
		}, nil
	})
}

func artifactPrincipal(ctx context.Context) string {
	if id := requestctx.PrincipalID(ctx); id != "" {
		return id
	}
	return artifact.LocalPrincipalID
}

// artifactDisplayBlocks 将运行时回执替换为正式 Face 元数据，且仅投影本次会话和请求拥有的产物。
func (c *Core) artifactDisplayBlocks(ctx context.Context, name string, result *executor.ToolResult) []executor.ResultBlock {
	c.stateMu.RLock()
	publisher, sessionID := c.artifactPublisher, c.sessionID
	c.stateMu.RUnlock()
	blocks := make([]executor.ResultBlock, 0, len(result.Blocks))
	for _, block := range result.Blocks {
		if block.Kind != executor.ResultBlockArtifact {
			blocks = append(blocks, block)
			continue
		}
		if !result.Success || publisher.service == nil || (name != "publish_file" && name != "use_hand") {
			continue
		}
		receipt, err := executor.ParseArtifactBlock(block)
		if err != nil {
			continue
		}
		record, err := publisher.service.Get(ctx, receipt.ArtifactID)
		if err != nil || record.ConversationID != sessionID || record.PrincipalID != artifactPrincipal(ctx) ||
			record.RequestID != requestctx.RequestID(ctx) || record.SHA256 != receipt.SHA256 ||
			record.SizeBytes != receipt.SizeBytes {
			continue
		}
		body, err := json.Marshal(record.Ref())
		if err != nil {
			continue
		}
		blocks = append(blocks, executor.ResultBlock{
			Kind: executor.ResultBlockArtifact, Title: record.Title, Content: string(body),
		})
	}
	return blocks
}
