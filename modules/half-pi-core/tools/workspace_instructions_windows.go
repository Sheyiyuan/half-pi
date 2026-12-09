//go:build windows

package tools

import "os"

func openWorkspaceInstructions(root *os.Root) (*os.File, error) {
	return root.Open(workspaceInstructionsName)
}
