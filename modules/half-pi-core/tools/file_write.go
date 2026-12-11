package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

var (
	errFileChanged = errors.New("文件自上次读取后已被外部修改，请重新调用 read_file")
	errUnreadFile  = errors.New("文件已存在且本会话尚未读取，请先调用 read_file 查看后再覆写或改用 edit_file")
	errFileTooBig  = errors.New("文件超过 16 MiB 完整摘要上限，拒绝覆写或追加")
	fileWriteMu    sync.Mutex // 串行化本进程内的最终 SHA-256 复核与替换。
)

type writeSnapshot struct {
	path string
	info os.FileInfo
	data []byte
	mode os.FileMode
}

func readWriteSnapshot(path, expected string, requireAbsent bool) (writeSnapshot, error) {
	snapshot := writeSnapshot{path: canonicalFilePath(path), mode: 0644}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		if expected != "" {
			return snapshot, errFileChanged
		}
		// 不把悬空的符号链接当作可覆写的不存在路径。
		if _, linkErr := os.Lstat(path); !os.IsNotExist(linkErr) {
			return snapshot, errUnreadFile
		}
		dir := canonicalFilePath(filepath.Dir(path))
		snapshot.path = filepath.Join(dir, filepath.Base(path))
		return snapshot, nil
	}
	if err != nil {
		return snapshot, fmt.Errorf("检查文件: %w", err)
	}
	if requireAbsent {
		return snapshot, errUnreadFile
	}
	if !info.Mode().IsRegular() {
		return snapshot, fmt.Errorf("仅支持写入普通文件")
	}
	if info.Size() > MaxObservationHashBytes {
		return snapshot, errFileTooBig
	}
	data, opened, err := readWriteBytes(snapshot.path)
	if err != nil {
		if expected != "" && errors.Is(err, os.ErrNotExist) {
			return snapshot, errFileChanged
		}
		return snapshot, err
	}
	if !os.SameFile(info, opened) || expected != "" && fileDigest(data) != expected {
		return snapshot, errFileChanged
	}
	snapshot.info, snapshot.data, snapshot.mode = opened, data, opened.Mode().Perm()
	return snapshot, nil
}

func readWriteBytes(path string) ([]byte, os.FileInfo, error) {
	file, info, err := openRegularFile(path)
	if err != nil {
		if errors.Is(err, errNotRegularFile) {
			return nil, nil, fmt.Errorf("仅支持写入普通文件")
		}
		if errors.Is(err, errFileChanged) {
			return nil, nil, errFileChanged
		}
		return nil, nil, fmt.Errorf("打开写入目标: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxObservationHashBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("读取写入目标: %w", err)
	}
	if len(data) > MaxObservationHashBytes {
		return nil, nil, errFileTooBig
	}
	after, err := file.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("复核写入目标: %w", err)
	}
	if int64(len(data)) != info.Size() || info.Size() != after.Size() ||
		info.Mode() != after.Mode() || !info.ModTime().Equal(after.ModTime()) {
		return nil, nil, errFileChanged
	}
	return data, info, nil
}

func (s writeSnapshot) commit(ctx context.Context, requestedPath string, data []byte) (executor.FileObservation, error) {
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".half-pi-write-*")
	if err != nil {
		return executor.FileObservation{}, fmt.Errorf("创建临时文件: %w", err)
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if _, err := temp.Write(data); err != nil {
		return executor.FileObservation{}, fmt.Errorf("写入临时文件: %w", err)
	}
	if err := temp.Chmod(s.mode); err != nil {
		return executor.FileObservation{}, fmt.Errorf("设置文件权限: %w", err)
	}
	info, err := temp.Stat()
	if err != nil {
		return executor.FileObservation{}, fmt.Errorf("读取临时文件属性: %w", err)
	}
	if err := temp.Close(); err != nil {
		return executor.FileObservation{}, fmt.Errorf("关闭临时文件: %w", err)
	}
	obs := fileObservation(s.path, info, data)
	fileWriteMu.Lock()
	defer fileWriteMu.Unlock()
	if err := ctx.Err(); err != nil {
		return executor.FileObservation{}, err
	}
	if s.info == nil {
		if canonicalFilePath(filepath.Dir(requestedPath)) != filepath.Dir(s.path) {
			return executor.FileObservation{}, errFileChanged
		}
		// 硬链接原子发布新文件，避免 rename 覆盖检查之后出现的目标。
		if err := os.Link(temp.Name(), s.path); err != nil {
			if os.IsExist(err) {
				return executor.FileObservation{}, errUnreadFile
			}
			return executor.FileObservation{}, fmt.Errorf("原子创建文件: %w", err)
		}
		return obs, nil
	}
	current, opened, err := readWriteBytes(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errFileTooBig) {
			return executor.FileObservation{}, errFileChanged
		}
		return executor.FileObservation{}, err
	}
	currentInfo, err := os.Stat(requestedPath)
	if err != nil || !os.SameFile(s.info, opened) || !os.SameFile(opened, currentInfo) ||
		opened.Size() != currentInfo.Size() || !opened.ModTime().Equal(currentInfo.ModTime()) ||
		currentInfo.Mode().Perm() != s.mode || canonicalFilePath(requestedPath) != s.path || !bytes.Equal(s.data, current) {
		return executor.FileObservation{}, errFileChanged
	}
	if err := ctx.Err(); err != nil {
		return executor.FileObservation{}, err
	}
	if err := os.Rename(temp.Name(), s.path); err != nil {
		return executor.FileObservation{}, fmt.Errorf("原子替换文件: %w", err)
	}
	return obs, nil
}

func writeResultBlocks(path string, snapshot writeSnapshot, after []byte, obs executor.FileObservation, includeUnchanged bool) []executor.ResultBlock {
	var blocks []executor.ResultBlock
	if bytes.Equal(snapshot.data, after) {
		if includeUnchanged {
			blocks = append(blocks, executor.ResultBlock{Kind: executor.ResultBlockDiff, Title: path, Content: "文件内容未变化\n"})
		}
	} else if len(snapshot.data) > maxDiffInputBytes {
		blocks = append(blocks, unavailableDiffBlock(path))
	} else if block, changed := buildFileDiff(path, snapshot.data, after, snapshot.info != nil); changed {
		blocks = append(blocks, block)
	}
	if len(blocks) != 0 {
		blocks[0].Title = prefixValidUTF8(blocks[0].Title, 1024)
	}
	return append(blocks, executor.NewFileObservationBlock(obs))
}

func expectedSHA256Property() executor.PropertySchema {
	return executor.PropertySchema{
		Name: "expected_sha256", Type: "string", Internal: true, Display: executor.DisplayHide, Review: executor.ReviewInclude,
	}
}
