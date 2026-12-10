package agentcore

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

type attachedArtifactsKey struct{}

type turnVisionCacheKey struct{}

type turnVisionCache struct {
	loaded bool
	images []llm.ImageAttachment
}

func withTurnVisionCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnVisionCacheKey{}, &turnVisionCache{})
}

// WithAttachedArtifacts 仅在当前用户轮次的模型请求中提供已验证的产物元数据。
func WithAttachedArtifacts(ctx context.Context, refs []protocol.ArtifactRef) context.Context {
	if len(refs) == 0 {
		return ctx
	}
	return context.WithValue(ctx, attachedArtifactsKey{}, refs)
}

func (c *Core) artifactService() *artifact.Service {
	if c == nil {
		return nil
	}
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.artifactPublisher.service
}

func (c *Core) projectAttachedArtifacts(ctx context.Context, messages []llm.Message) error {
	refs, _ := ctx.Value(attachedArtifactsKey{}).([]protocol.ArtifactRef)
	if len(refs) == 0 {
		return nil
	}
	requestID := requestctx.RequestID(ctx)
	conversationID := refs[0].ConversationID
	if requestID == "" || !requestctx.AllowsArtifactFetch(ctx, conversationID, requestctx.PrincipalID(ctx)) {
		return fmt.Errorf("chat attachment access is no longer authorized")
	}
	for _, ref := range refs[1:] {
		if ref.ConversationID != conversationID {
			return fmt.Errorf("chat attachment access is no longer authorized")
		}
	}
	for i := range messages {
		if messages[i].Role == llm.RoleUser && messages[i].RequestID == requestID {
			appendModelContextBlock(&messages[i].ContextBlocks, attachedArtifactPrompt(refs))
			if c != nil && c.modelSupportsVision(ctx) {
				if images := c.resolveTurnVisionImages(ctx, refs); len(images) > 0 {
					messages[i].Images = slices.Clone(images)
				}
			}
			return nil
		}
	}
	return fmt.Errorf("current user message for chat attachments is unavailable")
}

func (c *Core) resolveTurnVisionImages(ctx context.Context, refs []protocol.ArtifactRef) []llm.ImageAttachment {
	if cache, ok := ctx.Value(turnVisionCacheKey{}).(*turnVisionCache); ok && cache != nil {
		if !cache.loaded {
			cache.images = c.loadVisionImages(ctx, refs)
			cache.loaded = true
		}
		return cache.images
	}
	return c.loadVisionImages(ctx, refs)
}

func (c *Core) loadVisionImages(ctx context.Context, refs []protocol.ArtifactRef) []llm.ImageAttachment {
	service := c.artifactService()
	if service == nil {
		return nil
	}
	principalID := artifactPrincipal(ctx)
	maxSource := visionMaxSourceBytes
	if limit := service.MaxFileBytes(); limit > 0 && limit < maxSource {
		maxSource = limit
	}

	var images []llm.ImageAttachment
	var totalBytes int64
	for _, ref := range refs {
		if !isSupportedVisionMediaType(ref.MediaType) || ref.SizeBytes <= 0 || ref.SizeBytes > maxSource {
			continue
		}
		download, record, err := service.OpenForConversation(ctx, ref.ConversationID, principalID, ref.ArtifactID)
		if err != nil {
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(download, maxSource+1))
		_ = download.Close()
		if readErr != nil || int64(len(raw)) != record.SizeBytes || int64(len(raw)) > maxSource {
			continue
		}
		payload, mediaType, ok := prepareVisionImage(raw, record.MediaType)
		if !ok {
			continue
		}
		payloadSize := int64(len(payload))
		if payloadSize <= 0 || payloadSize > visionMaxImageBytes || totalBytes+payloadSize > visionMaxTurnImageBytes {
			continue
		}
		totalBytes += payloadSize
		images = append(images, llm.ImageAttachment{
			MediaType:  mediaType,
			Base64Data: base64.StdEncoding.EncodeToString(payload),
			Filename:   record.Filename,
		})
	}
	return images
}

func attachedArtifactPrompt(refs []protocol.ArtifactRef) string {
	var prompt strings.Builder
	prompt.WriteString("<attached_artifacts>\n")
	for _, ref := range refs {
		prompt.WriteString("<artifact")
		writeXMLAttr(&prompt, "artifact_id", ref.ArtifactID)
		writeXMLAttr(&prompt, "filename", ref.Filename)
		writeXMLAttr(&prompt, "media_type", ref.MediaType)
		writeXMLAttr(&prompt, "size_bytes", strconv.FormatInt(ref.SizeBytes, 10))
		writeXMLAttr(&prompt, "sha256", ref.SHA256)
		writeXMLAttr(&prompt, "direction", string(ref.Direction))
		writeXMLAttr(&prompt, "expires_at", ref.ExpiresAt)
		prompt.WriteString(" />\n")
	}
	prompt.WriteString("</attached_artifacts>")
	return prompt.String()
}
