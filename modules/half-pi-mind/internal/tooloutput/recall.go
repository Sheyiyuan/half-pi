// Package tooloutput 提供发起者授权和工具证据读取。
package tooloutput

import (
	"context"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

// ReadToolName 标识按授权召回正文的模型工具。
const ReadToolName = "read_tool_output"

// ModelPageBytes 将一页正文限制在模型单条工具结果预算内。
const ModelPageBytes = 512

type recallAccessKey struct{}

type recallAccess struct {
	db      *store.Store
	session string
	group   string
}

// WithStore 绑定 Chat 的证据来源和会话归属。
func WithStore(ctx context.Context, db *store.Store, session, group string) context.Context {
	return context.WithValue(ctx, recallAccessKey{}, recallAccess{db, session, group})
}

// CanRead 检查当前发起者是否拥有会话中的透明证据权限。
func CanRead(ctx context.Context) bool {
	origin, _ := ctx.Value(recallAccessKey{}).(recallAccess)
	access, bound, err := requestctx.CurrentAccess(ctx)
	return origin.db != nil && bound && err == nil &&
		(access.Local || access.ToolDetailMode == protocol.FaceDetailModeTransparent) &&
		access.Allows(origin.session, origin.group, protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeRunsOutput)
}

// Read 复核权限并读取当前 Chat 中的工具证据。
func Read(ctx context.Context, outputID string, offset, limit int) (protocol.ToolOutputPage, error) {
	if !CanRead(ctx) {
		return protocol.ToolOutputPage{}, store.ErrToolOutputNotFound
	}
	origin, _ := ctx.Value(recallAccessKey{}).(recallAccess)
	return origin.db.ReadToolOutput(ctx, origin.group, origin.session, outputID, offset, limit)
}
