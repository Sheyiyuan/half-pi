// Package requestctx 在 Mind 内部传播一次 Face command 的关联标识。
package requestctx

import "context"

type requestIDKey struct{}
type principalIDKey struct{}
type sourceKey struct{}
type toolDetailModeKey struct{}
type auxiliaryKey struct{}
type faceChatCheckpointKey struct{}
type targetHandSandboxedKey struct{}

// WithRequestID 返回绑定稳定 request ID 的子 context。
func WithRequestID(ctx context.Context, requestID string) context.Context {
	if requestID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, requestID)
}

// RequestID 返回 context 中的 request ID；未绑定时返回空字符串。
func RequestID(ctx context.Context) string {
	requestID, _ := ctx.Value(requestIDKey{}).(string)
	return requestID
}

// WithPrincipalID 返回绑定已认证主体 ID 的子 context。
func WithPrincipalID(ctx context.Context, principalID string) context.Context {
	if principalID == "" {
		return ctx
	}
	return context.WithValue(ctx, principalIDKey{}, principalID)
}

// PrincipalID 返回 context 中的已认证主体 ID。
func PrincipalID(ctx context.Context) string {
	principalID, _ := ctx.Value(principalIDKey{}).(string)
	return principalID
}

// WithFaceChatCheckpoint 为已持久接纳的 Face Chat 启用最终消息检查点。
func WithFaceChatCheckpoint(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, faceChatCheckpointKey{}, requestID)
}

// FaceChatCheckpoint 返回已持久接纳的 Face Chat 客户端请求 ID。
func FaceChatCheckpoint(ctx context.Context) string {
	checkpoint, _ := ctx.Value(faceChatCheckpointKey{}).(string)
	return checkpoint
}

// WithSource 返回绑定可信入口类型的子 context。
func WithSource(ctx context.Context, source string) context.Context {
	if source == "" {
		return ctx
	}
	return context.WithValue(ctx, sourceKey{}, source)
}

// Source 返回系统分配的入口类型。
func Source(ctx context.Context) string {
	source, _ := ctx.Value(sourceKey{}).(string)
	return source
}

// WithToolDetailMode 在工具 admission 前绑定用户详情模式。
func WithToolDetailMode(ctx context.Context, mode string) context.Context {
	if mode == "" {
		return ctx
	}
	return context.WithValue(ctx, toolDetailModeKey{}, mode)
}

// ToolDetailMode 返回本次工具 admission 绑定的详情模式。
func ToolDetailMode(ctx context.Context) string {
	mode, _ := ctx.Value(toolDetailModeKey{}).(string)
	return mode
}

// WithAuxiliary 标记一次不面向用户的辅助执行（如补全）。
// 此类执行不创建会话归属的远程 run，也不投影为 EventBus 展示事件。
func WithAuxiliary(ctx context.Context) context.Context {
	return context.WithValue(ctx, auxiliaryKey{}, true)
}

// Auxiliary 报告当前执行是否为不面向用户的辅助执行。
func Auxiliary(ctx context.Context) bool {
	auxiliary, _ := ctx.Value(auxiliaryKey{}).(bool)
	return auxiliary
}

// WithTargetHandSandboxed 标记当前目标 Hand 是否启用了有效的 OS 级沙箱（workspace-write 或 read-only）。
func WithTargetHandSandboxed(ctx context.Context, sandboxed bool) context.Context {
	return context.WithValue(ctx, targetHandSandboxedKey{}, sandboxed)
}

// TargetHandSandboxed 返回当前目标 Hand 是否具备有效的 OS 级沙箱。
func TargetHandSandboxed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	sandboxed, _ := ctx.Value(targetHandSandboxedKey{}).(bool)
	return sandboxed
}
