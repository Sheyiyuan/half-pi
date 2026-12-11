package tools

import (
	"io"
	"os"
	"unicode/utf8"
)

const maxWorkspaceInstructionsBytes = 16 << 10

const workspaceInstructionsName = "AGENTS.md"
const workspaceInstructionsTruncated = "\n[… AGENTS.md 已截断]"

// ReadWorkspaceInstructions 读取工作区根目录中的普通 AGENTS.md 文件。
func ReadWorkspaceInstructions(workDir string) string {
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return ""
	}
	defer root.Close()
	info, err := root.Lstat(workspaceInstructionsName)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	file, err := openWorkspaceFile(root, workspaceInstructionsName)
	if err != nil {
		return ""
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) || isExecSecretInfo(current) {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, maxWorkspaceInstructionsBytes+1))
	if err != nil {
		return ""
	}
	return BoundWorkspaceInstructions(string(data))
}

// BoundWorkspaceInstructions 在 UTF-8 边界截断工作区说明并添加标记。
func BoundWorkspaceInstructions(content string) string {
	if len(content) <= maxWorkspaceInstructionsBytes {
		if utf8.ValidString(content) {
			return content
		}
		return ""
	}
	end := maxWorkspaceInstructionsBytes - len(workspaceInstructionsTruncated)
	for end > 0 && !utf8.RuneStart(content[end]) {
		end--
	}
	if !utf8.ValidString(content[:end]) {
		return ""
	}
	return content[:end] + workspaceInstructionsTruncated
}
