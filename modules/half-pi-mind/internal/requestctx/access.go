package requestctx

import (
	"context"
	"slices"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// Access 是当前 Chat 发起者在原会话内仍然拥有的权限。
type Access struct {
	ConversationID string
	GroupID        string
	PrincipalID    string
	FaceScopes     []protocol.FaceScope
	ToolDetailMode protocol.FaceDetailMode
	Local          bool
	RuleAnalysis   bool
	// CheckRuleAnalysisDevice 复核当前 Hand、来源工具和已持久的工作区及契约摘要。
	CheckRuleAnalysisDevice func(ctx context.Context, handID, tool, workspaceDigest, contractDigest string) bool
}

// Allows 检查访问范围是否属于指定会话和工作区并包含所需权限。
func (a Access) Allows(conversationID, groupID string, scopes ...protocol.FaceScope) bool {
	if a.ConversationID == "" || a.ConversationID != conversationID || a.GroupID == "" || a.GroupID != groupID {
		return false
	}
	if a.Local {
		return true
	}
	if a.PrincipalID == "" {
		return false
	}
	for _, scope := range scopes {
		if !slices.Contains(a.FaceScopes, scope) {
			return false
		}
	}
	return true
}

// AccessLookup 在读取受保护信息前重新解析发起者的当前权限。
type AccessLookup func(context.Context) (Access, error)

type accessKey struct{}

// WithAccess 绑定可信入口提供的权限复核函数。
func WithAccess(ctx context.Context, lookup AccessLookup) context.Context {
	return context.WithValue(ctx, accessKey{}, lookup)
}

// CurrentAccess 返回当前权限及上下文是否绑定了权限来源。
func CurrentAccess(ctx context.Context) (Access, bool, error) {
	lookup, _ := ctx.Value(accessKey{}).(AccessLookup)
	if lookup == nil {
		return Access{}, false, nil
	}
	access, err := lookup(ctx)
	return access, true, err
}

// AllowsArtifactFetch 复核 Face 发起者当前仍有会话 Chat 权限。本机调用由会话与产物服务约束。
func AllowsArtifactFetch(ctx context.Context, conversationID, principalID string) bool {
	if ctx.Err() != nil {
		return false
	}
	if Source(ctx) != "face" {
		return true
	}
	access, bound, err := CurrentAccess(ctx)
	return err == nil && bound && principalID != "" && access.PrincipalID == principalID &&
		access.Allows(conversationID, access.GroupID, protocol.FaceScopeChat)
}
