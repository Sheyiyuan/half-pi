package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

const (
	defaultReadLines = 200
	maxReadLines     = 2000
	maxReadLineChars = 2000
	maxReadBytes     = 100000
)

func init() {
	executor.Register(executor.Tool{
		Name:        "read_file",
		Description: "读取文本文件，默认 200 行。用 offset 继续读取后续行，用 char_offset 继续读取被截断的行。",
		Annotations: executor.ToolAnnotations{Group: "fs", WorkspaceBound: true, ReadOnly: true, Idempotent: true},
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "path", Type: "string", Description: "要读取的文件路径"},
				{Name: "offset", Type: "number", Description: "起始行号，从 1 开始"},
				{Name: "limit", Type: "number", Description: "读取行数，默认 200，最多 2000"},
				{Name: "char_offset", Type: "number", Description: "起始行的字符偏移，从 0 开始"},
				{Name: "workspace_instructions", Type: "boolean", Description: "仅从工作区根目录读取有界的原始 AGENTS.md", Review: executor.ReviewInclude},
			},
			Required: []string{"path"},
		},
		Execute: readFileExecute,
	})
}

func readFileExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var p struct {
		Path                  string  `json:"path"`
		Offset                float64 `json:"offset"`
		Limit                 float64 `json:"limit"`
		CharOffset            float64 `json:"char_offset"`
		WorkspaceInstructions bool    `json:"workspace_instructions"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("读取参数失败: %v", err)}
	}
	if p.Path == "" {
		return &executor.ToolResult{Error: "path cannot be empty"}
	}
	if p.WorkspaceInstructions {
		if p.Path != workspaceInstructionsName {
			return &executor.ToolResult{Error: "workspace_instructions 仅支持 AGENTS.md"}
		}
		return &executor.ToolResult{Success: true, Output: ReadWorkspaceInstructions(".")}
	}
	path := canonicalFilePath(p.Path)
	info, err := os.Stat(path)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("读取文件失败: %v", err)}
	}
	if !info.Mode().IsRegular() {
		return &executor.ToolResult{Error: "read_file 仅支持普通文件"}
	}
	file, err := os.Open(path)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("打开文件失败: %v", err)}
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return &executor.ToolResult{Error: "无法确认已打开文件为普通文件"}
	}

	reader := bufio.NewReaderSize(file, binaryProbeBytes)
	sample, err := reader.Peek(binaryProbeBytes)
	if err != nil && err != io.EOF {
		return &executor.ToolResult{Error: fmt.Sprintf("读取文件前缀失败: %v", err)}
	}
	if isBinary(sample, info.Size() > int64(len(sample))) {
		return &executor.ToolResult{Error: fmt.Sprintf("无法读取二进制文件 (binary file)，大小 %d 字节", info.Size())}
	}
	var data []byte
	total := -1
	if info.Size() <= MaxObservationHashBytes {
		data, err = io.ReadAll(io.LimitReader(reader, MaxObservationHashBytes+1))
		if err != nil {
			return &executor.ToolResult{Error: fmt.Sprintf("读取文件失败: %v", err)}
		}
		if int64(len(data)) != info.Size() {
			return &executor.ToolResult{Error: "文件在读取期间发生变化，请重试"}
		}
		total = textLineCount(data)
		reader.Reset(bytes.NewReader(data))
	}
	limit := int(p.Limit)
	if limit <= 0 {
		limit = defaultReadLines
	}
	output, err := previewFileLines(ctx, reader, max(1, int(p.Offset)), min(limit, maxReadLines), max(0, int(p.CharOffset)), total)
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return &executor.ToolResult{Error: "文件在读取期间发生变化，请重试"}
	}
	obs := fileObservation(path, info, data)
	return &executor.ToolResult{
		Success: true, Output: fmt.Sprintf("[文件: %s]\n%s", p.Path, output),
		Data: observationData(obs), Blocks: []executor.ResultBlock{executor.NewFileObservationBlock(obs)},
	}
}

func previewFileLines(ctx context.Context, reader *bufio.Reader, offset, limit, charOffset, total int) (string, error) {
	var out strings.Builder
	line := 1
	more := false
	for ; line-offset < limit; line++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, err := reader.Peek(1); err != nil {
			if err == io.EOF {
				total = line - 1
				break
			}
			return "", fmt.Errorf("读取第 %d 行: %w", line, err)
		}
		if line < offset {
			if err := discardReadLine(ctx, reader); err != nil {
				return "", err
			}
			continue
		}
		if out.Len() >= maxReadBytes {
			more = true
			break
		}
		start := 0
		if line == offset {
			start = charOffset
		}
		value, next, err := previewFileLine(ctx, reader, start)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "%6d  %s", line, value)
		if next > 0 {
			fmt.Fprintf(&out, "…[行截断] (offset=%d, char_offset=%d)", line, next)
		}
		out.WriteByte('\n')
	}
	if !more {
		if _, err := reader.Peek(1); err == nil {
			more = true
		} else if err == io.EOF {
			total = line - 1
		} else {
			return "", fmt.Errorf("检查文件末尾: %w", err)
		}
	}
	if offset > max(1, total) && !more {
		return "", fmt.Errorf("offset %d exceeds file length %d", offset, total)
	}
	if total == 0 {
		out.WriteString("(空文件)\n")
	}
	if total >= 0 {
		fmt.Fprintf(&out, "\n[总行数: %d]", total)
	} else {
		out.WriteString("\n[大文件，未统计总行数]")
	}
	if more {
		fmt.Fprintf(&out, " [文件未读完，用 offset=%d 继续]", line)
	}
	return out.String(), nil
}

func previewFileLine(ctx context.Context, reader *bufio.Reader, start int) (string, int, error) {
	var line strings.Builder
	for index := 0; ; index++ {
		if index%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return "", 0, err
			}
		}
		r, _, err := reader.ReadRune()
		if err == io.EOF || err == nil && r == '\n' {
			return line.String(), 0, nil
		}
		if err != nil {
			return "", 0, fmt.Errorf("读取文件行: %w", err)
		}
		if index < start {
			continue
		}
		if index-start >= maxReadLineChars {
			return line.String(), index, discardReadLine(ctx, reader)
		}
		line.WriteRune(r)
	}
}

func discardReadLine(ctx context.Context, reader *bufio.Reader) error {
	for {
		_, err := reader.ReadSlice('\n')
		switch err {
		case nil, io.EOF:
			return nil
		case bufio.ErrBufferFull:
			if err := ctx.Err(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("跳过文件行: %w", err)
		}
	}
}
