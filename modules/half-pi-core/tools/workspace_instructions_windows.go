//go:build windows

package tools

import "os"

func openWorkspaceFile(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
