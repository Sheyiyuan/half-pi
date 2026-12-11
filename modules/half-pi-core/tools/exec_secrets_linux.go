//go:build linux

package tools

import "os"

func createSecretTempDir() (string, error) {
	if dir, err := os.MkdirTemp("/dev/shm", "hp-sec-*"); err == nil {
		return dir, nil
	}
	return os.MkdirTemp("", "hp-sec-*")
}
