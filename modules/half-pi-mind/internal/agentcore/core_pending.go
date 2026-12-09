package agentcore

import (
	"context"
	"encoding/json"

	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

// ExecuteAuxiliaryTool 通过当前 conversation 的正式 ToolRuntime 执行非 Chat 辅助工具。
func (c *Core) ExecuteAuxiliaryTool(ctx context.Context, name string, args json.RawMessage, purpose string) *coreexec.ToolResult {
	return c.executeToolWithMeta(ctx, name, args, false, purpose, corelifecycle.Meta{})
}

// SetTransientGroup 为不持久化 history 的辅助 Core 绑定 SessionGroup 安全上下文。
func (c *Core) SetTransientGroup(groupID string) {
	c.stateMu.Lock()
	c.groupID = groupID
	c.stateMu.Unlock()
}

// ActiveHand 返回当前会话默认 Hand ID。
func (c *Core) ActiveHand() string {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.activeHand
}

// SetActiveHand 设置当前会话默认 Hand，同时持久化到 DB。
func (c *Core) SetActiveHand(handID string) error {
	c.stateMu.Lock()
	if c.store != nil && c.sessionID != "" {
		if err := c.store.SetActiveHand(c.sessionID, handID); err != nil {
			c.stateMu.Unlock()
			return err
		}
	}
	c.activeHand = handID
	c.stateMu.Unlock()
	c.notifySessionChanged()
	return nil
}

// PrepareRemoteTool 让远程真实工具复用当前会话的 ToolRuntime admission。
func (c *Core) PrepareRemoteTool(ctx context.Context, invocation coreexec.Invocation, definition coreexec.Tool, digest coreexec.ExternalDigestFunc) (*coreexec.PreparedExternal, coreexec.Result) {
	c.stateMu.RLock()
	runtime := c.toolRuntime
	c.stateMu.RUnlock()
	if purpose, incomplete := coreexec.InvocationPurposeFromContext(ctx); purpose != "" || incomplete {
		invocation.Purpose = purpose
		invocation.PurposeIncomplete = invocation.PurposeIncomplete || incomplete
	}
	invocation.ValidateTransformed = bindFileInvocation(invocation.Tool, invocation.Args)
	return runtime.PrepareExternal(ctx, invocation, definition, digest)
}
