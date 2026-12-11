//go:build windows

package vault

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func validateExistingKeyFile(info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("vault key path is not a regular file")
	}
	return nil
}

func writeKeyFileAtomic(path string, key []byte) error {
	dir := filepath.Dir(path)
	if err := ensureKeyDir(dir); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return errKeyFileExists
		}
		return err
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := secureWindowsDACL(path, false); err != nil {
		_ = os.Remove(path)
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
	return secureWindowsDACL(dir, true)
}

func secureWindowsDACL(path string, inherit bool) error {
	current, err := user.Current()
	if err != nil {
		return fmt.Errorf("get current Windows user: %w", err)
	}
	if current.Uid == "" {
		return fmt.Errorf("current Windows user has no SID")
	}
	inheritFlags := ""
	if inherit {
		inheritFlags = "OICI"
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf(
		"D:P(A;%s;GA;;;SY)(A;%s;GA;;;%s)",
		inheritFlags,
		inheritFlags,
		current.Uid,
	))
	if err != nil {
		return fmt.Errorf("build DACL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read DACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		filepath.Clean(path), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	); err != nil {
		return fmt.Errorf("apply DACL: %w", err)
	}
	return nil
}
