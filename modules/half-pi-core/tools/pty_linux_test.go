//go:build linux

package tools

import "testing"

func TestExecSessionPTYInputAndInterrupt(t *testing.T) {
	testExecSessionInputAndInterrupt(t, true)
}
