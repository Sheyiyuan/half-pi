package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

// SaveSession 将当前对话历史持久化到数据库。
func (c *Core) SaveSession() error {
	c.chatMu.Lock()
	defer c.chatMu.Unlock()
	return c.saveSessionLocked()
}

func (c *Core) saveSessionLocked(batch ...llm.Message) error {
	return c.saveSessionLockedWithCheckpoint(batch, nil, "", "", nil)
}

func (c *Core) saveFinalReplyLocked(ctx context.Context, reply llm.Message) error {
	return c.saveReplyBatchLocked(ctx, []llm.Message{reply}, nil)
}

func (c *Core) saveReplyBatchLocked(ctx context.Context, batch []llm.Message, evidence map[int]*pendingToolOutput) error {
	var principalID string
	if requestID := requestctx.FaceChatCheckpoint(ctx); requestID != "" {
		principalID = requestctx.PrincipalID(ctx)
		if principalID == "" {
			return fmt.Errorf("Face Chat checkpoint requires a principal and request ID")
		}
		return c.saveSessionLockedWithCheckpoint(batch, nil, principalID, requestID, evidence)
	}
	return c.saveSessionLockedWithCheckpoint(batch, nil, "", "", evidence)
}

// saveSessionLockedWithCheckpoint 在事务提交后才把暂存批次加入历史，证据按批次内下标绑定。
func (c *Core) saveSessionLockedWithCheckpoint(batch []llm.Message, pending *ToolBatchPending, principalID, requestID string, evidence map[int]*pendingToolOutput) error {
	c.stateMu.RLock()
	storage, sessionID := c.store, c.sessionID
	c.stateMu.RUnlock()
	if storage == nil || sessionID == "" {
		c.history = append(c.history, batch...)
		return nil
	}
	// 自动命名只处理仍未命名的会话，显式名称始终优先。
	sess, err := storage.GetSession(sessionID)
	if err != nil {
		return fmt.Errorf("save session: get session: %w", err)
	}
	if sess != nil && sess.Name == "" {
		if content, ok := firstUserContent(c.history, batch); ok {
			if err := storage.UpdateSessionName(sessionID, automaticConversationName(content)); err != nil {
				return fmt.Errorf("save session: auto-name: %w", err)
			}
		}
	}
	if c.persistedMessages > len(c.history) {
		return fmt.Errorf("save session: persisted message count exceeds history")
	}
	newMessages := llmMsgToStore(c.history[c.persistedMessages:])
	batchStart := len(newMessages)
	newMessages = append(newMessages, llmMsgToStore(batch)...)
	for i := range newMessages {
		newMessages[i].Seq = c.persistedSeq + i + 1
	}
	for index, output := range evidence {
		newMessages[batchStart+index].ToolOutput = output.output
	}
	var appendErr error
	var appendResult store.CompactPendingResult
	switch {
	case principalID != "":
		appendErr = storage.AppendMessagesWithFaceChatReply(sessionID, c.persistedSeq, newMessages, principalID, requestID)
	case pending != nil:
		appendResult, appendErr = storage.AppendMessagesWithCompactPending(sessionID, c.persistedSeq, newMessages, pending.ID, pending.Event)
	default:
		appendErr = storage.AppendMessages(sessionID, c.persistedSeq, newMessages)
	}
	if appendErr != nil {
		return fmt.Errorf("save session: append messages: %w", appendErr)
	}
	c.history = append(c.history, batch...)
	c.persistedMessages = len(c.history)
	c.persistedSeq += len(newMessages)
	c.notifySessionChanged()
	if pending != nil && appendResult.Created {
		c.stateMu.RLock()
		coordinator := c.compaction
		c.stateMu.RUnlock()
		if observer, ok := coordinator.(ToolBatchPendingObserver); ok {
			observer.ToolBatchPendingCommitted(pending, appendResult)
		}
	}
	return nil
}

func firstUserContent(batches ...[]llm.Message) (string, bool) {
	for _, messages := range batches {
		for _, message := range messages {
			if message.Role == llm.RoleUser {
				return message.Content, true
			}
		}
	}
	return "", false
}

func automaticConversationName(content string) string {
	name := []rune(strings.Join(strings.Fields(content), " "))
	if len(name) <= 48 {
		return string(name)
	}
	return string(name[:48]) + "..."
}

// llmMsgToStore 将 LLM 消息转为持久化格式，ToolCalls 序列化为 JSON。
func llmMsgToStore(msgs []llm.Message) []store.Message {
	result := make([]store.Message, len(msgs))
	for i, m := range msgs {
		tcJSON, _ := json.Marshal(m.ToolCalls)
		result[i] = store.Message{
			Role:              string(m.Role),
			ReasoningContent:  m.ReasoningContent,
			Content:           m.Content,
			ContextBlocks:     m.ContextBlocks,
			RequestID:         m.RequestID,
			ToolID:            m.ToolID,
			ToolCalls:         string(tcJSON),
			CompactProjection: m.CompactProjection,
			Aborted:           m.Aborted,
			Seq:               i + 1,
		}
	}
	return result
}

// storeMsgToLLM 将持久化消息还原为 LLM 消息，ToolCalls 反序列化。
func storeMsgToLLM(msgs []store.Message) []llm.Message {
	result := make([]llm.Message, len(msgs))
	for i, m := range msgs {
		var toolCalls []llm.ToolCall
		if m.ToolCalls != "" {
			json.Unmarshal([]byte(m.ToolCalls), &toolCalls)
		}
		result[i] = llm.Message{
			Role:              llm.Role(m.Role),
			Content:           m.Content,
			ContextBlocks:     m.ContextBlocks,
			RequestID:         m.RequestID,
			ToolID:            m.ToolID,
			ToolCalls:         toolCalls,
			CompactProjection: m.CompactProjection,
			Aborted:           m.Aborted,
		}
	}
	return result
}

// reanchorUserContext 在首个模型请求前的自动压缩折叠旧锚点时，更新未派发的用户轮次。
func (c *Core) reanchorUserContext(ctx context.Context) error {
	turn, ok := ctx.Value(frozenReportTurnKey{}).(frozenReportTurn)
	if !ok {
		return nil
	}
	view, _, _, err := c.rawContextView(ctx)
	if err != nil {
		return err
	}
	last := len(view) - 1
	if last < 0 || view[last].Role != llm.RoleUser {
		return fmt.Errorf("当前用户轮次未保留在压缩后的上下文中")
	}
	blocks := environmentContextBlocks(turn.runtimeSnapshot, view[:last])
	if blocks == turn.environmentBlocks {
		return nil
	}
	previous := view[last].ContextBlocks
	tail := strings.TrimPrefix(strings.TrimPrefix(previous, turn.environmentBlocks), "\n\n")
	appendModelContextBlock(&blocks, tail)
	c.stateMu.RLock()
	storage, sessionID := c.store, c.sessionID
	c.stateMu.RUnlock()
	if storage != nil && sessionID != "" {
		if err := storage.ReanchorPendingUserContext(ctx, sessionID, c.persistedSeq, view[last].RequestID, previous, blocks); err != nil {
			return err
		}
	}
	c.history[len(c.history)-1].ContextBlocks = blocks
	return nil
}
