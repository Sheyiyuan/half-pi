//go:build !linux

package tools

import "os"

func createSecretTempDir() (string, error) {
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
