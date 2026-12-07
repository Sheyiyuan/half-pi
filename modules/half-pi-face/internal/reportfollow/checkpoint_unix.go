//go:build !windows

package reportfollow

import "os"

func restrictCheckpointFile(file *os.File) error {
	return file.Chmod(0600)
}
