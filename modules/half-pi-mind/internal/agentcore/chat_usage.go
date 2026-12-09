package agentcore

import (
	"context"
	"log/slog"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func (c *Core) recordChatUsage(ctx context.Context, turn llm.Usage, recorded func(ChatUsage)) {
	if turn.InputTokens <= 0 && turn.CacheReadTokens <= 0 && turn.CacheWriteTokens <= 0 && turn.OutputTokens <= 0 {
		return
	}
	runtime, _, _ := c.modelConfig(ctx)
	c.stateMu.RLock()
	db, sessionID := c.store, c.sessionID
	c.stateMu.RUnlock()
	usage := ChatUsage{Turn: turn, ContextWindow: int(runtime.MainContextWindow)}
	if db != nil {
		persisted, err := db.RecordSessionUsage(ctx, sessionID, turn, usage.ContextWindow)
		if err != nil {
			slog.Warn("could not record chat token usage", "session_id", sessionID, "error", err)
			return
		}
		usage.Turns, usage.Cumulative = persisted.Turns, llmUsage(persisted.Cumulative)
	} else {
		// Chat 在同一 Core 上串行执行。
		usage.Turns = c.sessionUsage.Turns + 1
		usage.Cumulative = llm.Usage{
			InputTokens:      c.sessionUsage.Cumulative.InputTokens + turn.InputTokens,
			CacheReadTokens:  c.sessionUsage.Cumulative.CacheReadTokens + turn.CacheReadTokens,
			CacheWriteTokens: c.sessionUsage.Cumulative.CacheWriteTokens + turn.CacheWriteTokens,
			OutputTokens:     c.sessionUsage.Cumulative.OutputTokens + turn.OutputTokens,
		}
		c.sessionUsage = usage
	}
	if recorded != nil {
		recorded(usage)
	}
}

func llmUsage(usage protocol.FaceUsage) llm.Usage {
	return llm.Usage{
		InputTokens: usage.InputTokens, CacheReadTokens: usage.CacheReadTokens,
		CacheWriteTokens: usage.CacheWriteTokens, OutputTokens: usage.OutputTokens,
	}
}
