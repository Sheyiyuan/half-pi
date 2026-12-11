package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// ArtifactFilename 返回 Mind 与 Hand 一致的安全下载文件名。
func ArtifactFilename(sourcePath, displayName string) string {
	if security.ValidArtifactFilename(displayName) {
		return displayName
	}
	name := path.Base(strings.ReplaceAll(sourcePath, `\`, "/"))
	if security.ValidArtifactFilename(name) {
		return name
	}
	return "artifact"
}

// OpenArtifactSource 打开真实路径严格位于指定工作区内的普通文件。调用方负责关闭文件。
func OpenArtifactSource(workDir, sourcePath string) (*os.File, os.FileInfo, error) {
	risk, reason := security.ClassifyArtifactPath(sourcePath)
	if risk == security.RiskForbidden {
		return nil, nil, errors.New(reason)
	}
	workspace, err := filepath.Abs(workDir)
	if err != nil {
		return nil, nil, artifactSourceError("解析工作区", err)
	}
	realWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, nil, artifactSourceError("解析工作区", err)
	}
	source := sourcePath
	if !filepath.IsAbs(source) {
		if !filepath.IsLocal(source) {
			return nil, nil, errors.New("发布路径必须位于工作区内")
		}
		source = filepath.Join(workspace, source)
	}
	if _, ok := artifactRelativePath(workspace, source); !ok {
		if _, ok := artifactRelativePath(realWorkspace, source); !ok {
			return nil, nil, errors.New("发布路径必须位于工作区内")
		}
	}
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return nil, nil, artifactSourceError("解析发布文件", err)
	}
	relative, ok := artifactRelativePath(realWorkspace, resolved)
	if !ok {
		return nil, nil, errors.New("发布路径必须位于工作区内")
	}
	realRisk, reason := security.ClassifyArtifactPath(resolved)
	if realRisk == security.RiskForbidden {
		return nil, nil, errors.New(reason)
	}
	if realRisk == security.RiskSensitive && risk == security.RiskSafe {
		return nil, nil, errors.New("请使用敏感文件的实际路径申请发布审批")
	}
	parent, err := openArtifactParent(realWorkspace, filepath.Dir(relative))
	if err != nil {
		return nil, nil, err
	}
	defer parent.Close()
	name := filepath.Base(relative)
	entry, err := parent.Lstat(name)
	if err != nil {
		return nil, nil, artifactSourceError("检查发布文件", err)
	}
	if !entry.Mode().IsRegular() {
		return nil, nil, errors.New("发布路径必须是普通文件")
	}
	info, err := parent.Stat(name)
	if err != nil {
		return nil, nil, artifactSourceError("检查发布文件", err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(entry, info) {
		return nil, nil, errors.New("发布路径在检查期间发生变化")
	}
	file, err := openWorkspaceFile(parent, name)
	if err != nil {
		return nil, nil, artifactSourceError("打开发布文件", err)
	}
	current, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, artifactSourceError("检查已打开的发布文件", err)
	}
	if !current.Mode().IsRegular() || !os.SameFile(info, current) {
		file.Close()
		return nil, nil, errors.New("发布路径在打开期间发生变化")
	}
	if isExecSecretInfo(current) {
		file.Close()
		return nil, nil, errExecSecretPath
	}
	return file, current, nil
}

func artifactRelativePath(workspace, source string) (string, bool) {
	relative, err := filepath.Rel(workspace, source)
	return relative, err == nil && relative != "." && filepath.IsLocal(relative)
}

// 逐级固定真实目录，避免检查后替换父目录为其他工作区内路径的符号链接。
func openArtifactParent(workspace, relative string) (*os.Root, error) {
	entry, err := os.Lstat(workspace)
	if err != nil {
		return nil, artifactSourceError("检查工作区", err)
	}
	if !entry.IsDir() {
		return nil, errors.New("工作区在打开期间发生变化")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, artifactSourceError("打开工作区", err)
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(entry, info) {
		root.Close()
		return nil, errors.New("工作区在打开期间发生变化")
	}
	if relative == "." {
		return root, nil
	}
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		entry, err := root.Lstat(part)
		if err != nil || !entry.IsDir() {
			root.Close()
			return nil, errors.New("文件父目录不存在或在打开期间发生变化")
		}
		next, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, artifactSourceError("打开文件父目录", err)
		}
		info, err := next.Stat(".")
		if err != nil || !os.SameFile(entry, info) {
			next.Close()
			return nil, errors.New("文件父目录在打开期间发生变化")
		}
		root = next
	}
	return root, nil
}

func artifactSourceError(operation string, err error) error {
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		err = pathError.Err
	}
	return fmt.Errorf("%s: %w", operation, err)
}
