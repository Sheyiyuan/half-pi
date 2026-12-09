package reports

import "strings"

// ModelContextBlockStart 标识持久化在模型上下文末尾的低信任报告块。
const ModelContextBlockStart = `<session_reports trust="untrusted_data">`

// SplitModelContextBlock 将报告块与同一条消息的其他上下文分离。
func SplitModelContextBlock(blocks string) (base, report string) {
	if strings.HasPrefix(blocks, ModelContextBlockStart) {
		return "", blocks
	}
	base, tail, found := strings.Cut(blocks, "\n\n"+ModelContextBlockStart)
	if found {
		return base, ModelContextBlockStart + tail
	}
	return blocks, ""
}
