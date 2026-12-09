//go:build !windows

package tools

import (
	"os"
	"syscall"
)

func openWorkspaceInstructions(root *os.Root) (*os.File, error) {
	return root.OpenFile(workspaceInstructionsName, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
