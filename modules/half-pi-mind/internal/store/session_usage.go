package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

const sessionUsageColumns = `last_input_tokens, last_cache_read_tokens, last_cache_write_tokens, last_output_tokens,
	last_context_window, cum_input_tokens, cum_cache_read_tokens, cum_cache_write_tokens, cum_output_tokens, usage_turns`

// RecordSessionUsage 原子保存单次模型用量并返回更新后的累积快照。
func (s *Store) RecordSessionUsage(ctx context.Context, sessionID string, turn llm.Usage, contextWindow int) (protocol.FaceSessionUsage, error) {
	if turn.InputTokens < 0 || turn.CacheReadTokens < 0 || turn.CacheWriteTokens < 0 || turn.OutputTokens < 0 ||
		contextWindow < 0 || turn.CacheReadTokens > turn.InputTokens || turn.CacheWriteTokens > turn.InputTokens-turn.CacheReadTokens {
		return protocol.FaceSessionUsage{}, fmt.Errorf("invalid model token usage")
	}
	row := s.db.QueryRowContext(ctx, `UPDATE session_runtime SET
		last_input_tokens = ?, last_cache_read_tokens = ?, last_cache_write_tokens = ?, last_output_tokens = ?, last_context_window = ?,
		cum_input_tokens = cum_input_tokens + ?, cum_cache_read_tokens = cum_cache_read_tokens + ?,
		cum_cache_write_tokens = cum_cache_write_tokens + ?, cum_output_tokens = cum_output_tokens + ?,
		usage_turns = usage_turns + 1, snapshot_version = snapshot_version + 1, updated_at = ?
		WHERE session_id = ? RETURNING `+sessionUsageColumns,
		turn.InputTokens, turn.CacheReadTokens, turn.CacheWriteTokens, turn.OutputTokens, contextWindow,
		turn.InputTokens, turn.CacheReadTokens, turn.CacheWriteTokens, turn.OutputTokens, time.Now().UnixMilli(), sessionID)
	return scanSessionUsage(row)
}

// GetSessionUsage 读取会话最后一次模型用量和跨重启累计值。
func (s *Store) GetSessionUsage(sessionID string) (protocol.FaceSessionUsage, error) {
	return scanSessionUsage(s.db.QueryRow(`SELECT `+sessionUsageColumns+` FROM session_runtime WHERE session_id = ?`, sessionID))
}

func scanSessionUsage(row *sql.Row) (protocol.FaceSessionUsage, error) {
	var usage protocol.FaceSessionUsage
	last, cumulative := &usage.LastTurn, &usage.Cumulative
	if err := row.Scan(&last.InputTokens, &last.CacheReadTokens, &last.CacheWriteTokens, &last.OutputTokens, &last.ContextWindow,
		&cumulative.InputTokens, &cumulative.CacheReadTokens, &cumulative.CacheWriteTokens, &cumulative.OutputTokens, &usage.Turns); err != nil {
		return protocol.FaceSessionUsage{}, fmt.Errorf("read session usage: %w", err)
	}
	return usage, nil
}
