package protocol

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// FaceFeatureToolOutput 协商工具输出证据分页。
	FaceFeatureToolOutput FaceFeature = "tool_output.v1"
	// TypeFaceToolOutputRead 按稳定引用读取工具输出。
	TypeFaceToolOutputRead = "face.tool_output.read"
	// TypeFaceToolOutputList 列出已经持久化的会话工具输出引用。
	TypeFaceToolOutputList = "face.tool_output.list"
	// FaceOperationToolOutputRead 标识工具输出读取回执。
	FaceOperationToolOutputRead FaceOperation = "tool_output.read"
	// FaceOperationToolOutputList 标识工具输出目录回执。
	FaceOperationToolOutputList FaceOperation = "tool_output.list"
	// FaceErrorToolOutputNotFound 对未知与不可见证据使用同一错误。
	FaceErrorToolOutputNotFound FaceErrorCode = "tool_output_not_found"
	// MaxToolOutputPageBytes 是证据单页的 UTF-8 字节上限。
	MaxToolOutputPageBytes = 16 << 10
	// MaxToolOutputListLimit 限制证据目录每页条目数。
	MaxToolOutputListLimit = 64
)

// ToolOutputStatus 标识当前可见的证据状态。
type ToolOutputStatus string

const (
	ToolOutputAvailable   ToolOutputStatus = "available"
	ToolOutputExpired     ToolOutputStatus = "expired"
	ToolOutputUnavailable ToolOutputStatus = "unavailable"
	ToolOutputUnsupported ToolOutputStatus = "unsupported"
)

// FaceToolOutputRead 请求读取归属会话中的一页工具输出。
type FaceToolOutputRead struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	OutputID       string `json:"output_id"`
	Offset         int    `json:"offset,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// FaceToolOutputList 请求按历史序号分页查询已经提交的证据目录。
type FaceToolOutputList struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	BeforeSeq      int    `json:"before_seq,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// ToolOutputReference 是与已保存消息关联的证据元数据。
type ToolOutputReference struct {
	OutputID   string           `json:"output_id"`
	Status     ToolOutputStatus `json:"status"`
	MessageSeq int              `json:"message_seq"`
	TotalBytes int              `json:"total_bytes"`
	Digest     string           `json:"digest,omitempty"`
}

// FaceToolOutputListResult 返回最新优先的证据目录，零游标表示末页。
type FaceToolOutputListResult struct {
	Outputs       []ToolOutputReference `json:"outputs"`
	NextBeforeSeq int                   `json:"next_before_seq,omitempty"`
}

// ToolOutputPage 携带脱敏正文的一页及不可变证据摘要。
type ToolOutputPage struct {
	OutputID   string           `json:"output_id"`
	Status     ToolOutputStatus `json:"status"`
	Offset     int              `json:"offset"`
	NextOffset int              `json:"next_offset"`
	Details    string           `json:"data,omitempty"`
	TotalBytes int              `json:"total_bytes"`
	Digest     string           `json:"digest,omitempty"`
	EOF        bool             `json:"eof"`
}

// ValidToolOutputID 验证随机工具输出引用的规范形式。
func ValidToolOutputID(id string) bool {
	if len(id) != 32 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func validateFaceToolOutputRead(request FaceToolOutputRead) error {
	if !validFaceReportID(request.RequestID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(request.ConversationID, MaxFaceReportEvidenceIDBytes) ||
		!ValidToolOutputID(request.OutputID) || request.Offset < 0 || request.Limit < 0 ||
		request.Limit > MaxToolOutputPageBytes {
		return fmt.Errorf("invalid tool output query")
	}
	return nil
}

func validateFaceToolOutputList(request FaceToolOutputList) error {
	if !validFaceReportID(request.RequestID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(request.ConversationID, MaxFaceReportEvidenceIDBytes) || request.BeforeSeq < 0 ||
		request.Limit < 0 || request.Limit > MaxToolOutputListLimit {
		return fmt.Errorf("invalid tool output list query")
	}
	return nil
}

func validateFaceToolOutputListResult(result FaceToolOutputListResult) error {
	if result.Outputs == nil || len(result.Outputs) > MaxToolOutputListLimit || result.NextBeforeSeq < 0 ||
		result.NextBeforeSeq != 0 && (len(result.Outputs) == 0 || result.NextBeforeSeq != result.Outputs[len(result.Outputs)-1].MessageSeq) {
		return fmt.Errorf("invalid tool output list page")
	}
	for i, output := range result.Outputs {
		if output.MessageSeq <= 0 || (i > 0 && result.Outputs[i-1].MessageSeq <= output.MessageSeq) ||
			!validToolOutputMetadata(output.OutputID, output.Status, output.TotalBytes, output.Digest) {
			return fmt.Errorf("invalid tool output reference")
		}
	}
	return nil
}

func validateToolOutputPage(page ToolOutputPage) error {
	if !validToolOutputMetadata(page.OutputID, page.Status, page.TotalBytes, page.Digest) || page.Offset < 0 ||
		page.NextOffset < page.Offset || page.NextOffset > page.TotalBytes || !utf8.ValidString(page.Details) ||
		len(page.Details) > MaxToolOutputPageBytes {
		return fmt.Errorf("invalid tool output page")
	}
	switch page.Status {
	case ToolOutputAvailable:
		if page.NextOffset-page.Offset != len(page.Details) ||
			page.EOF != (page.NextOffset == page.TotalBytes) || !page.EOF && page.NextOffset == page.Offset {
			return fmt.Errorf("invalid available tool output page")
		}
	case ToolOutputExpired, ToolOutputUnavailable, ToolOutputUnsupported:
		if page.Offset != 0 || page.NextOffset != 0 || page.Details != "" || !page.EOF {
			return fmt.Errorf("invalid unavailable tool output page")
		}
	default:
		return fmt.Errorf("invalid tool output status")
	}
	return nil
}

func validToolOutputMetadata(id string, status ToolOutputStatus, size int, digest string) bool {
	if !ValidToolOutputID(id) || size < 0 {
		return false
	}
	switch status {
	case ToolOutputAvailable, ToolOutputExpired:
		return validSHA256Digest(digest)
	case ToolOutputUnavailable, ToolOutputUnsupported:
		return size == 0 && digest == ""
	default:
		return false
	}
}
