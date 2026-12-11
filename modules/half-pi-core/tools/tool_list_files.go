// 列出目录内容，支持递归遍历和 glob 过滤。
// 输出格式：权限 大小  路径。按名称排序，目录末尾带 /。
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func init() {
	executor.Register(executor.Tool{
		Name:        "list_files",
		Annotations: executor.ToolAnnotations{Group: "fs", WorkspaceBound: true, ReadOnly: true, Idempotent: true},
		Description: "列出文件和目录，支持递归遍历和 glob 过滤",
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "path", Type: "string", Description: "目录路径，默认为当前目录"},
				{Name: "recursive", Type: "boolean", Description: "是否递归列出子目录，默认 false"},
				{Name: "pattern", Type: "string", Description: "glob 过滤模式，如 \"*.go\"。默认不过滤"},
				{Name: "prefix", Type: "string", Description: "仅保留名称具有此前缀的条目"},
				{Name: "limit", Type: "integer", Description: "最多返回的条目数，默认 200，硬上限 200"},
				{Name: "structured", Type: "boolean", Description: "同时返回严格的工作区相对 file_list 语义结果块；目录必须位于当前工作目录内"},
				{Name: "workspace_only", Type: "boolean", Description: "将 path 限制在当前工作目录内并阻止符号链接越界"},
				{Name: "include_hidden", Type: "boolean", Description: "是否包含名称以点开头的条目"},
			},
		},
		Execute: listFilesExecute,
	})
}

func listFilesExecute(ctx context.Context, args json.RawMessage) *executor.ToolResult {
	var p struct {
		Path          string `json:"path"`
		Recursive     bool   `json:"recursive"`
		Pattern       string `json:"pattern"`
		Prefix        string `json:"prefix"`
		Limit         int    `json:"limit"`
		Structured    bool   `json:"structured"`
		WorkspaceOnly bool   `json:"workspace_only"`
		IncludeHidden bool   `json:"include_hidden"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("failed to parse args: %v", err)}
	}
	if p.Path == "" {
		p.Path = "."
	}
	if isExecSecretPath(p.Path) {
		return &executor.ToolResult{Error: errExecSecretPath.Error()}
	}
	if info, err := os.Stat(p.Path); err == nil && isExecSecretInfo(info) {
		return &executor.ToolResult{Error: errExecSecretPath.Error()}
	}
	if p.Limit <= 0 {
		p.Limit = 200
	}
	if p.Limit > 200 {
		return &executor.ToolResult{Error: "limit cannot exceed 200"}
	}
	if p.Structured && p.Limit > 50 {
		p.Limit = 50
	}
	// structured 结果块的路径必须相对工作区，因此始终按 workspace_only 解析。
	if p.Structured {
		p.WorkspaceOnly = true
	}
	workspaceRoot := ""
	if p.WorkspaceOnly {
		root, err := workspaceListRoot(p.Path)
		if err != nil {
			return &executor.ToolResult{Error: fmt.Sprintf("invalid workspace path: %v", err)}
		}
		p.Path, workspaceRoot = root, root
	}

	var entries []fileEntry
	var err error
	if p.Recursive {
		entries, err = walkFiles(p.Path, p.Pattern)
	} else {
		entries, err = readDir(p.Path, p.Pattern)
	}
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("failed to read directory: %v", err)}
	}
	entries = filterFileEntries(entries, p.Prefix, p.IncludeHidden)

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		return entries[i].path < entries[j].path
	})
	total := len(entries)
	limited := total > p.Limit
	if limited {
		entries = entries[:p.Limit]
	}

	var buf strings.Builder
	buf.WriteString(fmt.Sprintf("[目录: %s  文件数: %d", p.Path, total))
	if p.Recursive {
		buf.WriteString("  recursive")
	}
	if p.Pattern != "" {
		buf.WriteString(fmt.Sprintf("  pattern: %s", p.Pattern))
	}
	buf.WriteString("]\n")
	if limited {
		buf.WriteString(fmt.Sprintf("[仅显示前 %d 项]\n", p.Limit))
	}

	if len(entries) == 0 {
		buf.WriteString("(无匹配文件)\n")
	} else {
		sep := strings.Repeat("-", 60)
		buf.WriteString(sep + "\n")
		for _, e := range entries {
			name := e.path
			if e.isDir {
				name += "/"
			}
			buf.WriteString(fmt.Sprintf("%s %8d  %s\n", e.mode, e.size, name))
		}
		buf.WriteString(sep + "\n")
	}

	result := &executor.ToolResult{Success: true, Output: buf.String()}
	if p.Structured {
		candidates := make([]fileListCandidate, 0, len(entries))
		for _, entry := range entries {
			relative, err := filepath.Rel(workspaceRoot, entry.path)
			if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				return &executor.ToolResult{Error: "structured listing must stay inside the workspace"}
			}
			candidates = append(candidates, fileListCandidate{
				Path: filepath.ToSlash(relative), Name: filepath.Base(entry.path), IsDir: entry.isDir, Size: entry.size,
			})
		}
		// Face 协议要求候选按目录优先、名称升序排列；与文本输出的 path 排序不同。
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].IsDir != candidates[j].IsDir {
				return candidates[i].IsDir
			}
			return candidates[i].Name < candidates[j].Name
		})
		encoded, err := json.Marshal(candidates)
		if err != nil {
			return &executor.ToolResult{Error: fmt.Sprintf("failed to encode structured entries: %v", err)}
		}
		block := executor.ResultBlock{Kind: executor.ResultBlockFileList, Title: filepath.ToSlash(p.Path), Content: string(encoded)}
		if limited {
			block.Warnings = append(block.Warnings, "file_list_truncated")
		}
		result.Blocks = []executor.ResultBlock{block}
	}
	return result
}

type fileListCandidate struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size,omitempty"`
}

type fileEntry struct {
	path  string
	size  int64
	mode  string
	isDir bool
}

func readDir(root string, pattern string) ([]fileEntry, error) {
	dirEntries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var entries []fileEntry
	for _, de := range dirEntries {
		info, err := de.Info()
		name := filepath.Join(root, de.Name())
		if err != nil || isExecSecretInfo(info) || de.Type()&os.ModeSymlink != 0 && isExecSecretPath(name) {
			continue
		}
		if pattern != "" {
			if !de.IsDir() {
				matched, _ := filepath.Match(pattern, de.Name())
				if !matched {
					continue
				}
			}
		}
		entries = append(entries, fileEntry{
			path:  name,
			size:  info.Size(),
			mode:  info.Mode().String(),
			isDir: de.IsDir(),
		})
	}
	return entries, nil
}

func filterFileEntries(entries []fileEntry, prefix string, includeHidden bool) []fileEntry {
	filtered := entries[:0]
	for _, entry := range entries {
		name := filepath.Base(entry.path)
		if !includeHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(name), strings.ToLower(prefix)) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func workspaceListRoot(root string) (string, error) {
	if root == "" {
		root = "."
	}
	if filepath.IsAbs(root) || bytes.IndexByte([]byte(root), 0) >= 0 {
		return "", fmt.Errorf("path must be relative")
	}
	clean := filepath.Clean(root)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the workspace")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	workspace, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(workspace, clean))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(workspace, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the workspace")
	}
	return resolved, nil
}

func walkFiles(root string, pattern string) ([]fileEntry, error) {
	var entries []fileEntry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 跳过无法访问的目录
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if isExecSecretInfo(info) || d.Type()&os.ModeSymlink != 0 && isExecSecretPath(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		if pattern != "" {
			if !d.IsDir() {
				matched, _ := filepath.Match(pattern, d.Name())
				if !matched {
					return nil
				}
			}
		}
		entries = append(entries, fileEntry{
			path:  path,
			size:  info.Size(),
			mode:  info.Mode().String(),
			isDir: d.IsDir(),
		})
		return nil
	})
	return entries, err
}
