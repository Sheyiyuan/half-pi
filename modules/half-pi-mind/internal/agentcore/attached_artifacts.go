package agentcore

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

type attachedArtifactsKey struct{}

// WithAttachedArtifacts 仅在当前用户轮次的模型请求中提供已验证的产物元数据。
func WithAttachedArtifacts(ctx context.Context, refs []protocol.ArtifactRef) context.Context {
	if len(refs) == 0 {
		return ctx
	}
	return context.WithValue(ctx, attachedArtifactsKey{}, refs)
}

func projectAttachedArtifacts(ctx context.Context, messages []llm.Message) error {
	refs, _ := ctx.Value(attachedArtifactsKey{}).([]protocol.ArtifactRef)
	if len(refs) == 0 {
		return nil
	}
	requestID := requestctx.RequestID(ctx)
	if requestID == "" || !requestctx.AllowsArtifactFetch(ctx, refs[0].ConversationID, requestctx.PrincipalID(ctx)) {
		return fmt.Errorf("chat attachment access is no longer authorized")
	}
	for i := range messages {
		if messages[i].Role == llm.RoleUser && messages[i].RequestID == requestID {
			appendModelContextBlock(&messages[i].ContextBlocks, attachedArtifactPrompt(refs))
			return nil
		}
	}
	return fmt.Errorf("current user message for chat attachments is unavailable")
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
