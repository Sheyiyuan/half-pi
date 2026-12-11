//go:build !windows

package tools

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func openRegularFileNoBlock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		// 符号链接（ELOOP/EMLINK）或套接字等非常规文件（ENXIO/EOPNOTSUPP）统一归类为非常规文件。
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) ||
			errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EOPNOTSUPP) {
			return nil, fmt.Errorf("%w: %v", errNotRegularFile, err)
		}
		return nil, err
	}
	return file, nil
}
