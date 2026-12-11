//go:build !windows

package vault

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func validateExistingKeyFile(info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("vault key path is not a regular file")
	}
	if perm := info.Mode().Perm(); perm&0077 != 0 {
		return fmt.Errorf("vault key file permissions %04o are too permissive; expected 0600", perm)
	}
	return nil
}

func writeKeyFileAtomic(path string, key []byte) error {
	dir := filepath.Dir(path)
	if err := ensureKeyDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vault-key-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if err := os.Chmod(tmpPath, 0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(key); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmpPath, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errKeyFileExists
		}
		return err
	}
	return nil
}

func ensureKeyDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		info, err = os.Lstat(dir)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("vault key parent is not a real directory")
	}
	return os.Chmod(dir, 0700)
}
