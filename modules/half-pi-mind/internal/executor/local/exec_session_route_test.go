package local

import (
	"fmt"
	"testing"
)

func TestRemoteBridgeExecSessionOwnershipAndEviction(t *testing.T) {
	b := &RemoteBridge{}

	b.RecordExecSession("sess-1", "rust-typst-hand")
	if owner, ok := b.LookupExecSession("sess-1"); !ok || owner != "rust-typst-hand" {
		t.Fatalf("LookupExecSession(sess-1) = %q, %t", owner, ok)
	}

	b.ForgetExecSession("sess-1")
	if owner, ok := b.LookupExecSession("sess-1"); ok || owner != "" {
		t.Fatalf("LookupExecSession after forget = %q, %t", owner, ok)
	}

	// 验证超过上限时按 FIFO 淘汰最早记录。
	for i := range maxTrackedExecSessions + 5 {
		b.RecordExecSession(fmt.Sprintf("sess-%d", i), "hand-a")
	}
	if _, ok := b.LookupExecSession("sess-0"); ok {
		t.Fatal("expected oldest session sess-0 to be evicted")
	}
	if owner, ok := b.LookupExecSession(fmt.Sprintf("sess-%d", maxTrackedExecSessions+4)); !ok || owner != "hand-a" {
		t.Fatalf("newest session missing: %q, %t", owner, ok)
	}
}

func TestExtractRunningExecSessionID(t *testing.T) {
	running := "[run=r1 hand=rust-typst-hand status=succeeded duration_ms=10 truncated=false]\n[session_id=4cc5ba73e0d3f490e453c4643b412af0 running=true duration_ms=10 truncated=false]\nlistening"
	if got := extractRunningExecSessionID(running); got != "4cc5ba73e0d3f490e453c4643b412af0" {
		t.Fatalf("extractRunningExecSessionID(running) = %q", got)
	}

	exited := "[run=r1 hand=rust-typst-hand status=succeeded duration_ms=10 truncated=false]\n[session_id=4cc5ba73e0d3f490e453c4643b412af0 running=false exit_code=0 duration_ms=10 truncated=false]\ndone"
	if got := extractRunningExecSessionID(exited); got != "" {
		t.Fatalf("extractRunningExecSessionID(exited) = %q, want empty", got)
	}
}
