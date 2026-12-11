//go:build linux

package tools

import "os"

func createSecretTempDir() (string, error) {
	if dir, err := os.MkdirTemp("/dev/shm", "hp-sec-*"); err == nil {
		if err := os.Chmod(dir, 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		return dir, nil
	}
	dir, err := os.MkdirTemp("", "hp-sec-*")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}
