package protocol

import "fmt"

// FaceFeatureChatUsage 协商实时模型用量和快照恢复。
const FaceFeatureChatUsage FaceFeature = "chat_usage.v1"

// FaceEventChatUsage 发布单次模型响应及其累计用量。
const FaceEventChatUsage FaceEventType = "chat.usage"

// FaceUsage 记录真实 token 用量，输入总数包含缓存读取和写入。
type FaceUsage struct {
	InputTokens      int `json:"input_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	OutputTokens     int `json:"output_tokens"`
	ContextWindow    int `json:"context_window,omitempty"`
}

// FaceSessionUsage 是会话最近一次模型响应和累计用量。
type FaceSessionUsage struct {
	LastTurn   FaceUsage `json:"last_turn"`
	Cumulative FaceUsage `json:"cumulative"`
	Turns      int       `json:"turns"`
}

// ChatUsageEventData 是 chat.usage 的结构化数据。
type ChatUsageEventData struct {
	RequestID     string    `json:"request_id"`
	Turn          FaceUsage `json:"turn"`
	Cumulative    FaceUsage `json:"cumulative"`
	Turns         int       `json:"turns"`
	ContextWindow int       `json:"context_window,omitempty"`
}

func validateFaceUsage(v FaceUsage) error {
	if v.InputTokens < 0 || v.CacheReadTokens < 0 || v.CacheWriteTokens < 0 || v.OutputTokens < 0 || v.ContextWindow < 0 ||
		v.CacheReadTokens > v.InputTokens || v.CacheWriteTokens > v.InputTokens-v.CacheReadTokens {
		return fmt.Errorf("invalid token usage")
	}
	return nil
}

func validateFaceSessionUsage(v FaceSessionUsage) error {
	if err := validateFaceUsage(v.LastTurn); err != nil {
		return err
	}
	if err := validateFaceUsage(v.Cumulative); err != nil {
		return err
	}
	if v.Turns < 0 || v.Cumulative.InputTokens < v.LastTurn.InputTokens ||
		v.Cumulative.CacheReadTokens < v.LastTurn.CacheReadTokens || v.Cumulative.CacheWriteTokens < v.LastTurn.CacheWriteTokens ||
		v.Cumulative.OutputTokens < v.LastTurn.OutputTokens {
		return fmt.Errorf("invalid cumulative token usage")
	}
	return nil
}
