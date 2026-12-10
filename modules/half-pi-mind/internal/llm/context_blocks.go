package llm

import "strings"

// MaterializeContextBlocks 将本地上下文并入同一条模型消息，并清除已应用的块。
func MaterializeContextBlocks(messages []Message) {
	for i := range messages {
		message := &messages[i]
		if message.ContextBlocks == "" {
			continue
		}
		if message.Content != "" {
			message.Content += "\n\n"
		}
		message.Content += message.ContextBlocks
		message.ContextBlocks = ""
	}
}

var materializedContextMarkers = []string{
	"\n\n<runtime_context>",
	"\n\n<workspace_instructions",
	"\n\n<explicit_references>",
	"\n\n<attached_artifacts>",
	"\n\n<session_reports ",
}

// StripContextBlocks 从已物化的模型用户消息中剥离尾部注入的上下文 XML 块，供确定性测试夹具比对原始输入。
func StripContextBlocks(content string) string {
	cut := len(content)
	for _, marker := range materializedContextMarkers {
		if idx := strings.Index(content, marker); idx >= 0 && idx < cut {
			cut = idx
		}
	}
	return content[:cut]
}
