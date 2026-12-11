package tools

import (
	"errors"
	"fmt"
	"os"
)

var errNotRegularFile = errors.New("仅支持普通文件")

// openRegularFile 以非阻塞方式打开普通文件，拒绝 FIFO、符号链接、套接字和设备节点。
func openRegularFile(path string) (*os.File, os.FileInfo, error) {
	if isExecSecretPath(path) {
		return nil, nil, errExecSecretPath
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %s", errNotRegularFile, linfo.Mode().Type())
	}
	file, info, err := openRegularFileDescriptor(path)
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(linfo, info) {
		file.Close()
		return nil, nil, errFileChanged
	}
	return file, info, nil
}

// openRegularFileDescriptor 直接以非阻塞方式打开目标并基于文件描述符复核其为普通文件。
func openRegularFileDescriptor(path string) (*os.File, os.FileInfo, error) {
	file, err := openRegularFileNoBlock(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, fmt.Errorf("%w: %s", errNotRegularFile, info.Mode().Type())
	}
	if isExecSecretInfo(info) {
		file.Close()
		return nil, nil, errExecSecretPath
	}
	return file, info, nil
}
