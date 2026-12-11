package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

const (
	grepMaxLineBytes = 1 << 20
	grepMaxOutput    = 256 << 10
)

func init() {
	executor.Register(executor.Tool{
		Name:        "grep",
		Description: "在文本文件中搜索字面量或正则表达式，遵循 .gitignore。默认只列出匹配的文件。",
		Annotations: executor.ToolAnnotations{Group: "fs", WorkspaceBound: true, ReadOnly: true, Idempotent: true},
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "pattern", Type: "string", Description: "搜索模式"},
				{Name: "path", Type: "string", Description: "搜索目录或文件，默认当前目录"},
				{Name: "regex", Type: "boolean", Description: "使用 Go 正则表达式，默认按字面量匹配"},
				{Name: "case_insensitive", Type: "boolean", Description: "忽略大小写"},
				{Name: "include", Type: "string", Description: "文件 glob，例如 *.go"},
				{Name: "output_mode", Type: "string", Description: "files_with_matches（默认）、content 或 count"},
				{Name: "context_lines", Type: "number", Description: "content 模式显示的上下文行数，默认 1，最多 10"},
				{Name: "head_limit", Type: "number", Description: "最多返回的匹配文件或匹配行数，默认 100，content 默认 200"},
				{Name: "offset", Type: "number", Description: "跳过的匹配文件或匹配行数，默认 0"},
			},
			Required: []string{"pattern"},
		},
		Execute: grepExecute,
	})
}

type grepOptions struct {
	Pattern         string   `json:"pattern"`
	Path            string   `json:"path"`
	Regex           bool     `json:"regex"`
	CaseInsensitive bool     `json:"case_insensitive"`
	Include         string   `json:"include"`
	OutputMode      string   `json:"output_mode"`
	ContextLines    *float64 `json:"context_lines"`
	HeadLimit       float64  `json:"head_limit"`
	Offset          float64  `json:"offset"`
}

func grepExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var p grepOptions
	if err := json.Unmarshal(args, &p); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("解析搜索参数失败: %v", err)}
	}
	if p.Pattern == "" {
		return &executor.ToolResult{Error: "pattern is required"}
	}
	if p.Path == "" {
		p.Path = "."
	}
	if p.OutputMode == "" {
		p.OutputMode = "files_with_matches"
	}
	if p.OutputMode != "files_with_matches" && p.OutputMode != "content" && p.OutputMode != "count" {
		return &executor.ToolResult{Error: "output_mode 必须为 files_with_matches、content 或 count"}
	}
	pattern := p.Pattern
	if !p.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if p.CaseInsensitive {
		pattern = "(?i:" + pattern + ")"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("无效的搜索正则: %v", err)}
	}
	if _, err := filepath.Match(p.Include, ""); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("无效的 include glob: %v", err)}
	}
	limit := int(p.HeadLimit)
	if limit <= 0 {
		limit = 100
		if p.OutputMode == "content" {
			limit = 200
		}
	}
	contextLines := 1
	if p.ContextLines != nil {
		contextLines = min(10, max(0, int(*p.ContextLines)))
	}
	page := grepPage{mode: p.OutputMode, limit: limit, offset: max(0, int(p.Offset)), contextLines: contextLines}
	err = walkGrepFiles(ctx, p.Path, p.Include, func(path string, reader *bufio.Reader) error {
		if err := page.scanFile(ctx, path, reader, re); err != nil {
			return fmt.Errorf("搜索文件 %s: %w", path, err)
		}
		if page.more {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return &executor.ToolResult{Error: err.Error()}
	}
	if page.out.Len() == 0 {
		page.out.WriteString("(no matches)\n")
	}
	if page.more {
		fmt.Fprintf(&page.out, "[仍有匹配，用 offset=%d 继续]\n", page.offset+page.emitted)
	}
	return &executor.ToolResult{Success: true, Output: page.out.String()}
}

type grepPage struct {
	mode         string
	limit        int
	offset       int
	contextLines int
	seen         int
	emitted      int
	more         bool
	out          strings.Builder
}

type grepLine struct {
	number int
	text   string
}

func (p *grepPage) scanFile(ctx context.Context, path string, reader *bufio.Reader, re *regexp.Regexp) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, binaryProbeBytes), grepMaxLineBytes)
	count, contextThrough, displayedThrough := 0, 0, 0
	history := make([]grepLine, 0, p.contextLines)
	for number := 1; scanner.Scan(); number++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		matched := re.Match(scanner.Bytes())
		if matched {
			count++
		}
		switch p.mode {
		case "files_with_matches":
			if matched {
				if p.admitEntry() {
					fmt.Fprintln(&p.out, path)
				}
				return nil
			}
		case "content":
			value := prefixValidUTF8(scanner.Text(), maxReadLineChars)
			if len(value) != len(scanner.Bytes()) {
				value += "…[行截断]"
			}
			current := grepLine{number: number, text: value}
			if matched && p.admitEntry() {
				for _, previous := range history {
					if previous.number > displayedThrough {
						p.printLine(path, "-", previous)
					}
				}
				p.printLine(path, ":", current)
				displayedThrough, contextThrough = number, number+p.contextLines
			} else if number <= contextThrough {
				p.printLine(path, "-", current)
				displayedThrough = number
			}
			if p.more && number >= contextThrough {
				return nil
			}
			if p.contextLines > 0 {
				if len(history) == p.contextLines {
					copy(history, history[1:])
					history = history[:len(history)-1]
				}
				history = append(history, current)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if p.mode == "count" && count > 0 && p.admitEntry() {
		fmt.Fprintf(&p.out, "%s:%d\n", path, count)
	}
	return nil
}

func (p *grepPage) printLine(path, separator string, line grepLine) {
	fmt.Fprintf(&p.out, "%s%s%d%s%s\n", path, separator, line.number, separator, line.text)
}

func (p *grepPage) admitEntry() bool {
	p.seen++
	if p.seen <= p.offset || p.more {
		return false
	}
	if p.emitted >= p.limit || p.out.Len() >= grepMaxOutput {
		p.more = true
		return false
	}
	p.emitted++
	return true
}

func walkGrepFiles(ctx context.Context, root, include string, visit func(string, *bufio.Reader) error) error {
	if isExecSecretPath(root) {
		return errExecSecretPath
	}
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("检查搜索路径: %w", err)
	}
	if isExecSecretInfo(info) {
		return errExecSecretPath
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("解析搜索路径: %w", err)
	}
	for _, component := range strings.Split(filepath.ToSlash(absolute), "/") {
		if skipGrepName(component) {
			return nil
		}
	}
	base := absolute
	if !info.IsDir() {
		base = filepath.Dir(absolute)
	}
	var ancestors []string
	ignoreRoot := grepIgnoreRoot(base)
	for dir := base; dir != ignoreRoot; dir = filepath.Dir(dir) {
		ancestors = append(ancestors, dir)
	}
	dirs := []ignoreDirectory{readIgnoreDirectory(ignoreRoot)}
	for i := len(ancestors) - 1; i >= 0; i-- {
		if ignoredPath(dirs, ancestors[i], true) {
			return nil
		}
		dirs = append(dirs, readIgnoreDirectory(ancestors[i]))
	}
	search := func(path, display string, followExplicitPath bool) error {
		if include != "" {
			name := filepath.Base(path)
			if strings.ContainsRune(include, filepath.Separator) {
				name, _ = filepath.Rel(base, path)
			}
			if ok, _ := filepath.Match(include, name); !ok {
				return nil
			}
		}
		if followExplicitPath {
			path = canonicalFilePath(path)
		}
		file, _, err := openRegularFile(path)
		if err != nil {
			return fmt.Errorf("打开搜索文件: %w", err)
		}
		defer file.Close()
		reader := bufio.NewReaderSize(file, binaryProbeBytes)
		sample, err := reader.Peek(binaryProbeBytes)
		if err != nil && err != io.EOF {
			return fmt.Errorf("读取搜索文件: %w", err)
		}
		if isBinary(sample, err == nil) {
			return nil
		}
		return visit(display, reader)
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() || ignoredPath(dirs, absolute, false) {
			return nil
		}
		err := search(absolute, root, true)
		if err == filepath.SkipAll {
			return nil
		}
		return err
	}
	return filepath.WalkDir(absolute, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if path == absolute {
				return walkErr
			}
			return nil
		}
		if path == absolute {
			return nil
		}
		for len(dirs) > 0 && !withinIgnoreDirectory(dirs[len(dirs)-1].path, path) {
			dirs = dirs[:len(dirs)-1]
		}
		if skipGrepName(entry.Name()) || ignoredPath(dirs, path, entry.IsDir()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			info, err := entry.Info()
			if isExecSecretPath(path) || err == nil && isExecSecretInfo(info) {
				return filepath.SkipDir
			}
			dirs = append(dirs, readIgnoreDirectory(path))
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		relative, _ := filepath.Rel(absolute, path)
		err := search(path, filepath.Join(root, relative), false)
		if err == filepath.SkipAll || ctx.Err() != nil {
			return err
		}
		if err != nil && !errors.Is(err, os.ErrPermission) && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errExecSecretPath) {
			return err
		}
		return nil
	})
}

func skipGrepName(name string) bool {
	return name == ".git" || name == "node_modules"
}
