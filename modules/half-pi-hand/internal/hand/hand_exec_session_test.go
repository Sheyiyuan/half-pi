//go:build !windows

package hand

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

func TestHandUnifiedExecRPC(t *testing.T) {
	h := New(nil, nil)
	t.Cleanup(func() { _ = h.Close() })
	var result protocol.RPCResult
	var rejection protocol.RPCRejected
	h.send = func(typ string, payload any) error {
		switch typ {
		case protocol.TypeRPCResult:
			result = payload.(protocol.RPCResult)
			if err := protocol.ValidateRPCResult(result); err != nil {
				t.Error(err)
			}
		case protocol.TypeRPCRejected:
			rejection = payload.(protocol.RPCRejected)
		}
		return nil
	}
	call := func(rpc protocol.RPC) {
		t.Helper()
		result, rejection = protocol.RPCResult{}, protocol.RPCRejected{}
		env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
		if err != nil {
			t.Fatal(err)
		}
		h.handleRPC(t.Context(), *env)
	}

	start := testRPC("session-start", "exec_command", map[string]any{
		"command": `printf 'ready\n'; IFS= read -r line; printf 'got:%s\n' "$line"`, "yield_time_ms": 300,
	}, 5*time.Second)
	call(start)
	if rejection.Code != protocol.RejectApprovalRequired {
		t.Fatalf("unapproved compound command = %+v, result = %+v", rejection, result)
	}
	start.RunID = "approved-session-start"
	digest, err := protocol.RPCApprovalDigest(start, h.nodeID())
	if err != nil {
		t.Fatal(err)
	}
	start.Approval = &protocol.Approval{
		Approved: true, Source: "mind", Mode: "normal", OneShot: true, ArgsDigest: digest,
		ApprovedAt: time.Now().UnixMilli(), ExpiresAt: start.DeadlineAt,
	}
	call(start)
	match := regexp.MustCompile(`session_id=([a-f0-9]{32}) running=true`).FindStringSubmatch(result.Output)
	if !result.Success || len(match) != 2 || !strings.Contains(result.Output, "ready") || result.ExecSession == nil || result.ExecSession.Exited || result.ExecSession.ID != match[1] {
		t.Fatalf("start result = %+v, rejection = %+v", result, rejection)
	}
	id := match[1]

	call(testRPC("blocked-stdin", "write_stdin", map[string]any{"session_id": id, "chars": "mkfs\n"}, time.Second))
	if rejection.Code != protocol.RejectCheckFailed || !strings.Contains(rejection.Reason, "blocked by security policy") {
		t.Fatalf("blocked stdin = %+v, result = %+v", rejection, result)
	}

	for i := range 2 {
		previous := result
		call(testRPC(fmt.Sprintf("empty-stdin-%d", i), "write_stdin", map[string]any{
			"session_id": id, "yield_time_ms": 100,
		}, time.Second))
		if !result.Success || result.ProgressDigest == "" || !strings.Contains(result.Output, "running=true") {
			t.Fatalf("empty poll = %+v, rejection = %+v", result, rejection)
		}
		if i == 1 && (result.ProgressDigest != previous.ProgressDigest || result.Output == previous.Output) {
			t.Fatalf("empty polls should keep digest despite changed elapsed display: %+v / %+v", previous, result)
		}
	}
	awaitingInputDigest := result.ProgressDigest
	call(testRPC("feed-stdin", "write_stdin", map[string]any{"session_id": id, "chars": "hello\n", "yield_time_ms": 300}, 5*time.Second))
	output := result.Output
	for attempt := range 3 {
		if !result.Success || strings.Contains(result.Output, "running=false") {
			break
		}
		call(testRPC(fmt.Sprintf("poll-stdin-%d", attempt), "write_stdin", map[string]any{
			"session_id": id, "yield_time_ms": 300,
		}, 5*time.Second))
		output += result.Output
	}
	if !result.Success || !strings.Contains(output, "got:hello") || !strings.Contains(result.Output, "running=false exit_code=0") ||
		result.ProgressDigest == "" || result.ProgressDigest == awaitingInputDigest || result.ExecSession == nil || !result.ExecSession.Exited || result.ExecSession.ID != id {
		t.Fatalf("interactive result = %+v, output = %q, rejection = %+v", result, output, rejection)
	}

	tty := testRPC("unapproved-tty", "exec_command", map[string]any{"command": "echo check", "tty": true}, time.Second)
	call(tty)
	if rejection.Code != protocol.RejectApprovalRequired {
		t.Fatalf("unapproved tty = %+v, result = %+v", rejection, result)
	}
	tty.RunID = "durable-tty"
	tty.Background = &protocol.RPCBackgroundOptions{TaskID: tty.RunID, MaxRuntimeMS: 1000}
	call(tty)
	if rejection.Code != protocol.RejectCheckFailed || !strings.Contains(rejection.Reason, tools.DurableTTYError) {
		t.Fatalf("durable tty = %+v, result = %+v", rejection, result)
	}
}

func TestHandDurableCommandRunsPastYield(t *testing.T) {
	manager := newTestTaskManager(t)
	h := NewWithTaskManager(nil, nil, manager)
	t.Cleanup(func() { _ = h.Close() })
	var result protocol.RPCResult
	h.send = func(typ string, payload any) error {
		switch typ {
		case protocol.TypeRPCResult:
			result = payload.(protocol.RPCResult)
		case protocol.TypeRPCRejected:
			t.Errorf("durable command rejected: %+v", payload)
		}
		return nil
	}
	const id = "f18f3b57e15b11c0"
	rpc := approvedBackgroundRPC(t, id, h.nodeID(), "exec_command", map[string]any{
		"command": "sleep 0.5; printf durable-finished", "yield_time_ms": 250,
	}, 5*time.Second)
	env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
	if err != nil {
		t.Fatal(err)
	}
	h.handleRPC(t.Context(), *env)
	if !result.Success || result.TaskID != id || strings.Contains(result.Output, "session_id") {
		t.Fatalf("durable start = %+v", result)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		task, err := manager.Status(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status == protocol.TaskSucceeded {
			log, _, _, _, err := manager.ReadLog(id, 0, 4096)
			if err != nil || !strings.Contains(string(log), "durable-finished") {
				t.Fatalf("durable log = %+v, %v", log, err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("durable command never succeeded: %+v", task)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
