package tools

import (
	"testing"
	"time"
)

func TestExecSessionResultFingerprintIgnoresOnlyDisplayMetadata(t *testing.T) {
	initial := ExecSessionResult{SessionID: "terminal", Running: true, Duration: time.Second}
	poll := initial
	poll.Duration = 2 * time.Second
	initialResult, pollResult := sessionToolResult(initial, true), sessionToolResult(poll, true)
	if initialResult.Output == pollResult.Output || initialResult.ProgressDigest == "" || initialResult.ProgressDigest != pollResult.ProgressDigest {
		t.Fatalf("empty polls should have differing display text but equal progress: %+v / %+v", initialResult, pollResult)
	}
	withOutput := poll
	withOutput.Output = "new output"
	exit := 0
	finished := ExecSessionResult{ExitCode: &exit, Duration: 3 * time.Second}
	truncated := poll
	truncated.Truncated = true
	for _, changed := range []ExecSessionResult{withOutput, finished, truncated} {
		if got := sessionToolResult(changed, true); got.ProgressDigest == initialResult.ProgressDigest {
			t.Fatalf("tool state change produced the same digest: %+v", got)
		}
	}
}
