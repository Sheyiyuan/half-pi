package local

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func TestRemoteRunProgressDigestTracksStableStatusAndOutput(t *testing.T) {
	runs := remoteexec.NewRegistry()
	bridge := &RemoteBridge{Runs: runs}
	const handID = "hand-a"
	var results int
	resultFor := func(tool string, success bool, text, digest string) (shown, fingerprint string) {
		t.Helper()
		results++
		id := fmt.Sprintf("run-%d", results)
		if err := runs.Create(id, "session", handID, tool); err != nil {
			t.Fatal(err)
		}
		for _, status := range []protocol.RunStatus{protocol.RunApproved, protocol.RunSent, protocol.RunAccepted} {
			if err := runs.Transition(id, status); err != nil {
				t.Fatal(err)
			}
		}
		payload := protocol.RPCResult{RunID: id, Success: success, ProgressDigest: digest}
		if success {
			payload.Output = text
		} else {
			payload.Error = text
		}
		if err := runs.ApplyResult(handID, payload); err != nil {
			t.Fatal(err)
		}
		result := remoteRunResult(bridge, id, handID, time.Second)
		if success {
			return result.Output, result.ProgressDigest
		}
		return result.Error, result.ProgressDigest
	}
	oldText, oldDigest := resultFor("read_file", false, "file not found", "")
	newText, newDigest := resultFor("read_file", false, "file not found", "")
	_, differentFailure := resultFor("read_file", false, "access denied", "")
	_, differentStatus := resultFor("read_file", true, "file not found", "")
	if oldText == newText || oldDigest == "" || oldDigest != newDigest || oldDigest == differentFailure || oldDigest == differentStatus {
		t.Fatalf("remote error display %q -> %q, digests %q / %q / %q / %q", oldText, newText, oldDigest, newDigest, differentFailure, differentStatus)
	}
	for _, handDigest := range []string{"", "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		first := "[session_id=terminal running=true duration_ms=10 truncated=false]\n"
		second := "[session_id=terminal running=true duration_ms=20 truncated=false]\n"
		_, firstPoll := resultFor("write_stdin", true, first, handDigest)
		_, secondPoll := resultFor("write_stdin", true, second, handDigest)
		if firstPoll != secondPoll || firstPoll == "" {
			t.Fatalf("unchanged remote polls differed with Hand digest %q: %q / %q", handDigest, firstPoll, secondPoll)
		}
		changedHandDigest := handDigest
		if handDigest != "" {
			changedHandDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}
		_, progress := resultFor("write_stdin", true, second+"new output", changedHandDigest)
		if progress == firstPoll {
			t.Fatal("remote poll with new output had unchanged digest")
		}
	}
}

func TestRemoteRunOperationsRejectCrossSession(t *testing.T) {
	runs := remoteexec.NewRegistry()
	if err := runs.Create("run-1", "session-a", "hand-1", "exec_command"); err != nil {
		t.Fatal(err)
	}
	bridge := &RemoteBridge{Hub: hub.New(), Runs: runs, SessionID: func() string { return "session-b" }}
	if _, err := RemoteRunSnapshot(bridge, "run-1"); err == nil {
		t.Fatal("cross-session query should fail")
	}
	if _, err := CancelRemoteRun(context.Background(), bridge, "run-1"); err == nil {
		t.Fatal("cross-session cancellation should fail")
	}
}

func TestRemoteRunViewHasStableFields(t *testing.T) {
	now := time.Now()
	run := remoteexec.Run{
		ID: "run-1", SessionID: "session-1", HandID: "hand-1", Tool: "exec_command",
		Status: protocol.RunSucceeded, CreatedAt: now.Add(-time.Second), FinishedAt: now,
		Result: &protocol.RPCResult{RunID: "run-1", Success: true, Output: "ok", Truncated: true},
	}
	view := remoteRunView(run)
	if view.RunID != "run-1" || view.Status != protocol.RunSucceeded || view.DurationMs < 1000 || !view.Truncated || view.Output != "ok" {
		t.Fatalf("unexpected view: %+v", view)
	}
}

func TestRemoteRunFailureIncludesRunIdentity(t *testing.T) {
	runs := remoteexec.NewRegistry()
	if err := runs.Create("run-failure", "session-1", "hand-1", "exec_command"); err != nil {
		t.Fatal(err)
	}
	bridge := &RemoteBridge{Runs: runs, SessionID: func() string { return "session-1" }}
	result := remoteRunFailure(bridge, "run-failure", "audit failed")
	view, ok := result.Data.(RemoteRunView)
	if result.Error == "" || !ok || view.RunID != "run-failure" || view.Status != protocol.RunRejected {
		t.Fatalf("unstable failure result: %+v", result)
	}
	if done, ok := runs.Done("run-failure"); !ok {
		t.Fatal("failed run disappeared")
	} else {
		select {
		case <-done:
		default:
			t.Fatal("failed run did not reach a terminal state")
		}
	}
}
