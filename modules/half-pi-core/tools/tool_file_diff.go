package tools

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hexops/gotextdiff"
	"github.com/hexops/gotextdiff/myers"
	"github.com/hexops/gotextdiff/span"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

const (
	maxDiffInputBytes = 8 << 20
	maxDiffTraceBytes = 32 << 20
)

func buildFileDiff(path string, before, after []byte, existed bool) (executor.ResultBlock, bool) {
	if bytes.Equal(before, after) {
		return executor.ResultBlock{}, false
	}
	cleanPath := filepath.ToSlash(filepath.Clean(path))
	from := cleanPath
	if !existed {
		from = "/dev/null"
	}
	block := executor.ResultBlock{Kind: executor.ResultBlockDiff, Title: cleanPath}
	if bytes.IndexByte(before, 0) >= 0 || bytes.IndexByte(after, 0) >= 0 || !utf8.Valid(before) || !utf8.Valid(after) {
		block.Content = "Binary files differ\n"
		return block, true
	}
	if len(before) == 0 || len(after) == 0 {
		block.Content, block.Truncated = buildWholeFileDiff(from, cleanPath, before, after)
		if block.Truncated {
			block.Warnings = append(block.Warnings, "diff_truncated")
		}
		return block, true
	}
	oldText := string(before)
	newText := string(after)
	if diffTooLarge(oldText, newText) {
		block.Content = fmt.Sprintf("--- %s\n+++ %s\n@@ -0,0 +0,0 @@\n diff omitted: changed region is too large\n", from, cleanPath)
		block.Truncated = true
		block.Warnings = append(block.Warnings, "diff_truncated")
		return block, true
	}
	edits := myers.ComputeEdits(span.URIFromPath(cleanPath), oldText, newText)
	block.Content = fmt.Sprint(gotextdiff.ToUnified(from, cleanPath, oldText, edits))
	if len(block.Content) > executor.MaxResultBlockBytes {
		block.Content = prefixValidUTF8(block.Content, executor.MaxResultBlockBytes)
		block.Truncated = true
		block.Warnings = append(block.Warnings, "diff_truncated")
	}
	return block, true
}

func buildWholeFileDiff(from, to string, before, after []byte) (string, bool) {
	content, prefix := after, byte('+')
	hunk := fmt.Sprintf("@@ -0,0 +1,%d @@\n", textLineCount(after))
	if len(after) == 0 {
		content, prefix = before, '-'
		hunk = fmt.Sprintf("@@ -1,%d +0,0 @@\n", textLineCount(before))
	}
	var builder strings.Builder
	builder.Grow(min(executor.MaxResultBlockBytes, len(content)+len(from)+len(to)+len(hunk)+64))
	builder.WriteString("--- ")
	builder.WriteString(from)
	builder.WriteString("\n+++ ")
	builder.WriteString(to)
	builder.WriteByte('\n')
	builder.WriteString(hunk)
	truncated := appendPrefixedText(&builder, string(content), prefix)
	return prefixValidUTF8(builder.String(), executor.MaxResultBlockBytes), truncated
}

func appendPrefixedText(builder *strings.Builder, content string, prefix byte) bool {
	for len(content) > 0 {
		if builder.Len() >= executor.MaxResultBlockBytes {
			return true
		}
		end := strings.IndexByte(content, '\n')
		if end < 0 {
			end = len(content)
		} else {
			end++
		}
		builder.WriteByte(prefix)
		remaining := executor.MaxResultBlockBytes - builder.Len()
		if end > remaining {
			builder.WriteString(prefixValidUTF8(content[:end], remaining))
			return true
		}
		builder.WriteString(content[:end])
		content = content[end:]
	}
	return false
}

func textLineCount(content []byte) int {
	if len(content) == 0 {
		return 0
	}
	count := bytes.Count(content, []byte{'\n'})
	if content[len(content)-1] != '\n' {
		count++
	}
	return count
}

func diffTooLarge(before, after string) bool {
	if len(before)+len(after) > maxDiffInputBytes {
		return true
	}
	beforeLines := strings.SplitAfter(before, "\n")
	afterLines := strings.SplitAfter(after, "\n")
	prefix := 0
	for prefix < len(beforeLines) && prefix < len(afterLines) && beforeLines[prefix] == afterLines[prefix] {
		prefix++
	}
	beforeEnd, afterEnd := len(beforeLines), len(afterLines)
	for beforeEnd > prefix && afterEnd > prefix && beforeLines[beforeEnd-1] == afterLines[afterEnd-1] {
		beforeEnd--
		afterEnd--
	}
	changedLines := beforeEnd - prefix + afterEnd - prefix
	totalLines := len(beforeLines) + len(afterLines)
	estimatedTraceBytes := uint64(changedLines+1) * uint64(2*totalLines+1) * 8
	return estimatedTraceBytes > maxDiffTraceBytes
}

func unavailableDiffBlock(path string) executor.ResultBlock {
	return executor.ResultBlock{
		Kind: executor.ResultBlockDiff, Title: filepath.ToSlash(filepath.Clean(path)),
		Content: "diff unavailable\n", Warnings: []string{"diff_unavailable"},
	}
}

func prefixValidUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.ValidString(value[:limit]) {
		limit--
	}
	return value[:limit]
}
