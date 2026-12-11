package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var errExecSecretPath = errors.New("原生文件工具禁止访问执行密钥")

// 文件名用于阻断遍历，文件身份也覆盖硬链接以及打开时发生的路径替换。
var activeExecSecretPaths = struct {
	sync.RWMutex
	dirs  map[string]os.FileInfo
	files map[*os.File]os.FileInfo
}{dirs: make(map[string]os.FileInfo), files: make(map[*os.File]os.FileInfo)}

func registerExecSecretDir(dir string, info os.FileInfo) {
	activeExecSecretPaths.Lock()
	defer activeExecSecretPaths.Unlock()
	activeExecSecretPaths.dirs[dir] = info
}

func unregisterExecSecretDir(dir string) {
	activeExecSecretPaths.Lock()
	defer activeExecSecretPaths.Unlock()
	delete(activeExecSecretPaths.dirs, dir)
}

func openExecSecretFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	activeExecSecretPaths.Lock()
	defer activeExecSecretPaths.Unlock()
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		_ = root.Remove(name)
		return nil, nil, err
	}
	activeExecSecretPaths.files[file] = info
	return file, info, nil
}

func unregisterExecSecretFile(file *os.File) {
	activeExecSecretPaths.Lock()
	defer activeExecSecretPaths.Unlock()
	delete(activeExecSecretPaths.files, file)
}

func isExecSecretPath(path string) bool {
	activeExecSecretPaths.RLock()
	defer activeExecSecretPaths.RUnlock()
	if len(activeExecSecretPaths.dirs) == 0 {
		return false
	}
	canonical := canonicalFilePath(path)
	for dir := range activeExecSecretPaths.dirs {
		rel, err := filepath.Rel(dir, canonical)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func isExecSecretInfo(info os.FileInfo) bool {
	activeExecSecretPaths.RLock()
	defer activeExecSecretPaths.RUnlock()
	if info.IsDir() {
		for _, dir := range activeExecSecretPaths.dirs {
			if os.SameFile(dir, info) {
				return true
			}
		}
		return false
	}
	for _, file := range activeExecSecretPaths.files {
		if os.SameFile(file, info) {
			return true
		}
	}
	return false
}
