//go:build !windows

package artifact

import "os"

func syncDirectory(root *os.Root, dir string) error {
	file, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
