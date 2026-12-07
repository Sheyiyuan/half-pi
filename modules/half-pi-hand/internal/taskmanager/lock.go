package taskmanager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const taskLockFile = "tasks.lock"

// ErrTaskDirectoryBusy 表示另一个任务管理器已持有该目录的锁。
var ErrTaskDirectoryBusy = errors.New("task directory is already in use")

func lockTaskDirectory(path string) (string, *os.File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", nil, fmt.Errorf("resolve task directory: %w", err)
	}
	if err := secureDirectory(abs); err != nil {
		return "", nil, fmt.Errorf("create task directory: %w", err)
	}
	dir, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", nil, fmt.Errorf("resolve task directory: %w", err)
	}
	lockPath := filepath.Join(dir, taskLockFile)
	if err := validateOptionalRegular(lockPath); err != nil {
		return "", nil, fmt.Errorf("validate task directory lock: %w", err)
	}
	file, err := openTaskLock(lockPath)
	if err != nil {
		return "", nil, fmt.Errorf("open task directory lock: %w", err)
	}
	if err := acquireTaskLock(file); err != nil {
		return "", nil, errors.Join(fmt.Errorf("lock task directory: %w", err), file.Close())
	}
	return dir, file, nil
}

func releaseTaskDirectory(file *os.File) error {
	err := unlockTaskLock(file)
	return errors.Join(err, file.Close())
}
