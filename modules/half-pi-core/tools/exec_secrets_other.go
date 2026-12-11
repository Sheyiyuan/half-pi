//go:build !linux

package tools

import "os"

func createSecretTempDir() (string, error) {
	return os.MkdirTemp("", "hp-sec-*")
}
