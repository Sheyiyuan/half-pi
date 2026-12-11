//go:build windows

package tools

import "os"

func openRegularFileNoBlock(path string) (*os.File, error) {
	return os.Open(path)
}
