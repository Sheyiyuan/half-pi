package protocol

import "fmt"

const (
	// FaceFeatureHistoryPaging 协商快照续页位置与独立工具历史分页。
	FaceFeatureHistoryPaging FaceFeature = "history_pagination.v1"
	// TypeFaceConversationToolHistory 请求对话的工具展示历史。
	TypeFaceConversationToolHistory = "face.conversation.tool_history"
	// FaceOperationConversationToolHistory 标识工具历史分页响应。
	FaceOperationConversationToolHistory FaceOperation = "conversation.tool_history"
	// DefaultFaceToolHistoryLimit 是工具历史默认分页条数。
	DefaultFaceToolHistoryLimit = 32
	// MaxFaceToolHistoryLimit 是工具历史单页条数的硬上限。
	MaxFaceToolHistoryLimit = 128
	// FaceToolHistorySummary 是普通消息时间线中的工具结果摘要。
	FaceToolHistorySummary = "Tool result recorded. See tool history for available details."
)

// ConversationHistoryWindow 是快照中两种历史各自的向前翻页位置。
type ConversationHistoryWindow struct {
	NextBeforeSeq  int    `json:"next_before_seq,omitempty"`
	ToolNextCursor string `json:"tool_next_cursor,omitempty"`
}

// FaceConversationToolHistory 请求按游标读取工具展示历史。
type FaceConversationToolHistory struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	Cursor         string `json:"cursor,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// ConversationToolHistoryResult 按时间升序返回工具展示记录。
type ConversationToolHistoryResult struct {
	ToolHistory []ToolHistoryProjection `json:"tool_history"`
	NextCursor  string                  `json:"next_cursor,omitempty"`
}

func validateFaceConversationToolHistory(v FaceConversationToolHistory) error {
	if err := requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id"); err != nil {
		return err
	}
	if v.Limit < 0 || v.Limit > MaxFaceToolHistoryLimit {
		return fmt.Errorf("limit must be zero or between 1 and %d", MaxFaceToolHistoryLimit)
	}
	return nil
}

func validateConversationToolHistoryResult(v ConversationToolHistoryResult) error {
	if v.ToolHistory == nil || len(v.ToolHistory) > MaxFaceToolHistoryLimit {
		return fmt.Errorf("tool_history is required and must contain at most %d items", MaxFaceToolHistoryLimit)
	}
	if len(v.ToolHistory) == 0 && v.NextCursor != "" {
		return fmt.Errorf("next_cursor requires a nonempty tool page")
	}
	for index, tool := range v.ToolHistory {
		if err := validateToolHistoryProjection(tool); err != nil {
			return fmt.Errorf("tool_history[%d]: %w", index, err)
		}
		if index > 0 && !toolHistoryBefore(v.ToolHistory[index-1], tool) {
			return fmt.Errorf("tool_history must be in strictly ascending order")
		}
	}
	return nil
}

func toolHistoryBefore(a, b ToolHistoryProjection) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	if a.Ordinal != b.Ordinal {
		return a.Ordinal < b.Ordinal
	}
	return a.RequestID < b.RequestID
}
