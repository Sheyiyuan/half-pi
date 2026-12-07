package reports

import (
	"encoding/hex"
	"strings"
)

// ModelContextVersion 是发送给模型的结构化会话报告格式版本。
const ModelContextVersion = 1

// MaxModelContextReports 限制一次模型请求附带的会话报告数。
const MaxModelContextReports = 8

// ChatQuery 查找一次用户 Chat 接纳前已经存在的可见报告。
type ChatQuery struct {
	ConversationID string
	Watermark      int64
	VisibleKinds   []SubjectKind
	ActiveHand     string
	MentionedIDs   []string
}

// ContextReportRef 是送模报告投影的稳定标识与摘要。
type ContextReportRef struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

// ContextAudit 记录模型请求实际携带的报告投影，不保存正文。
type ContextAudit struct {
	Version int                `json:"version"`
	Digest  string             `json:"digest"`
	Reports []ContextReportRef `json:"reports"`
}

// Valid 检查审计只含可核对的报告标识和规范 SHA-256 摘要。
func (a ContextAudit) Valid() bool {
	if a.Version != ModelContextVersion || !validContextDigest(a.Digest) || len(a.Reports) == 0 || len(a.Reports) > MaxModelContextReports {
		return false
	}
	for _, report := range a.Reports {
		if len(report.ID) != 16 || !validContextDigest(report.Digest) {
			return false
		}
		if _, err := hex.DecodeString(report.ID); err != nil {
			return false
		}
	}
	return true
}

func validContextDigest(digest string) bool {
	encoded, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(encoded) != 64 {
		return false
	}
	_, err := hex.DecodeString(encoded)
	return err == nil
}
