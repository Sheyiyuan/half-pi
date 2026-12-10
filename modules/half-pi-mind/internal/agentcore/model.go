package agentcore

import (
	"context"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
)

type chatModelKey struct{}

type chatModel struct {
	resolution modelregistry.Resolved
	runtime    compact.RuntimeConfig
}

type turnReasoningKey struct{}

// SetModelRegistry 为持久会话安装每轮 Chat 使用的模型解析器。
func (c *Core) SetModelRegistry(registry *modelregistry.Registry) {
	c.stateMu.Lock()
	c.modelRegistry = registry
	c.stateMu.Unlock()
}

func (c *Core) resolveChatModel(ctx context.Context, requireProvider bool) (context.Context, error) {
	if _, ok := ctx.Value(chatModelKey{}).(chatModel); ok {
		return ctx, nil
	}
	c.stateMu.RLock()
	registry, runtime, sessionID := c.modelRegistry, c.compactRuntime, c.sessionID
	provider := c.llm
	c.stateMu.RUnlock()
	if registry == nil {
		if requireProvider && provider == nil {
			return ctx, fmt.Errorf("LLM provider is unavailable")
		}
		return ctx, nil
	}
	resolved, err := registry.Resolve(ctx, sessionID, requireProvider)
	if err != nil {
		return ctx, err
	}
	m := resolved.Model
	runtime = runtime.ForMainModel(m.Provider, m.ID, resolved.ContextWindow, m.MaxTokens)
	return context.WithValue(ctx, chatModelKey{}, chatModel{resolution: resolved, runtime: runtime}), nil
}

func (c *Core) modelConfig(ctx context.Context) (compact.RuntimeConfig, string, string) {
	if model, ok := ctx.Value(chatModelKey{}).(chatModel); ok {
		return model.runtime, model.resolution.Model.Provider, model.resolution.Model.ID
	}
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.compactRuntime, c.providerID, c.modelID
}

func (c *Core) modelSupportsVision(ctx context.Context) bool {
	if model, ok := ctx.Value(chatModelKey{}).(chatModel); ok {
		return model.resolution.SupportsVision
	}
	c.stateMu.RLock()
	providerID, modelID := c.providerID, c.modelID
	c.stateMu.RUnlock()
	return modelregistry.SupportsVision(protocol.FaceModelView{ID: modelID, Name: modelID, Provider: providerID})
}

func selectTurnReasoning(messages []llm.Message) {
	turn := llm.CurrentUserTurn(messages)
	for i := range messages[:turn] {
		messages[i].ReasoningContent = ""
		messages[i].ReasoningSignature = ""
		messages[i].ReasoningBlocks = nil
		for j := range messages[i].ToolCalls {
			messages[i].ToolCalls[j].ReasoningSignature = ""
		}
	}
}
