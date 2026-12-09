//go:build !windows

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

func newTestSessionManager(t *testing.T, cfg SessionManagerConfig) *SessionManager {
	t.Helper()
	m := NewSessionManager(cfg)
	t.Cleanup(m.Close)
	return m
}

func (m *SessionManager) testCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

func TestExecSessionShortAndYieldedCommand(t *testing.T) {
	m := newTestSessionManager(t, SessionManagerConfig{})
	short, err := m.Start(t.Context(), ExecSessionRequest{Command: "echo hello"})
	if err != nil || short.Running || short.SessionID != "" || short.ExitCode == nil ||
		*short.ExitCode != 0 || short.Output != "hello" || short.Duration <= 0 || m.testCount() != 0 {
		t.Fatalf("short = %+v, err = %v, active = %d", short, err, m.testCount())
	}

	startCtx, cancel := context.WithCancel(t.Context())
	long, err := m.Start(startCtx, ExecSessionRequest{
		Command: "printf 'before\n'; sleep 0.6; printf 'after\n'; exit 7", YieldTime: 250 * time.Millisecond,
	})
	cancel() // 调用链路结束后，会话仍然可以继续读取。
	if err != nil || !long.Running || len(long.SessionID) != 32 || long.Output != "before\n" || m.testCount() != 1 {
		t.Fatalf("yielded = %+v, err = %v, active = %d", long, err, m.testCount())
	}
	final, output := pollExecSession(t, m, long.SessionID)
	if output != "after\n" || final.ExitCode == nil || *final.ExitCode != 7 || final.SessionID != "" || m.testCount() != 0 {
		t.Fatalf("final = %+v, output = %q, active = %d", final, output, m.testCount())
	}
}

func pollExecSession(t *testing.T, m *SessionManager, id string) (ExecSessionResult, string) {
	t.Helper()
	return pollExecSessionUntil(t, m, id, "")
}

func pollExecSessionUntil(t *testing.T, m *SessionManager, id, until string) (ExecSessionResult, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var output strings.Builder
	for {
		result, err := m.WriteStdin(ctx, id, "", 250*time.Millisecond, 0)
		if err != nil {
			t.Fatal(err)
		}
		output.WriteString(result.Output)
		if !result.Running || until != "" && strings.Contains(output.String(), until) {
			return result, output.String()
		}
	}
}

func TestExecSessionPipeInputAndInterrupt(t *testing.T) {
	testExecSessionInputAndInterrupt(t, false)
}

func testExecSessionInputAndInterrupt(t *testing.T, tty bool) {
	t.Helper()
	m := newTestSessionManager(t, SessionManagerConfig{})
	start, err := m.Start(t.Context(), ExecSessionRequest{
		Command: `printf 'ready\n'; IFS= read -r line; printf 'got:%s\n' "$line"; exec cat`,
		TTY:     tty, YieldTime: 250 * time.Millisecond,
	})
	if err != nil || !start.Running || !strings.Contains(start.Output, "ready") {
		t.Fatalf("start = %+v, %v", start, err)
	}
	first, err := m.WriteStdin(t.Context(), start.SessionID, "hello\n", time.Second, 0)
	if err != nil || !first.Running {
		t.Fatalf("input = %+v, %v", first, err)
	}
	if !strings.Contains(first.Output, "got:hello") {
		if _, output := pollExecSessionUntil(t, m, start.SessionID, "got:hello"); !strings.Contains(output, "got:hello") {
			t.Fatalf("input output = %q + %q", first.Output, output)
		}
	}
	m.mu.Lock()
	session := m.entries[start.SessionID]
	m.mu.Unlock()
	result, err := m.WriteStdin(t.Context(), start.SessionID, "\x03", time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Running {
		result, _ = pollExecSession(t, m, start.SessionID)
	}
	if result.ExitCode == nil || *result.ExitCode != 130 || m.testCount() != 0 || !session.exited() {
		t.Fatalf("interrupted = %+v, active = %d", result, m.testCount())
	}
}

func TestExecSessionReapsIdleAndClosesProcessGroup(t *testing.T) {
	dir := t.TempDir()
	m := newTestSessionManager(t, SessionManagerConfig{IdleTimeout: 160 * time.Millisecond})
	result, err := m.Start(t.Context(), ExecSessionRequest{
		CWD: dir, YieldTime: 250 * time.Millisecond,
		Command: `(touch child-ready; sleep 1; touch child-survived) & wait`,
	})
	if err != nil || !result.Running {
		t.Fatalf("start = %+v, %v", result, err)
	}
	waitForMarkers(t, filepath.Join(dir, "child-ready"))
	m.mu.Lock()
	session := m.entries[result.SessionID]
	m.mu.Unlock()
	if session != nil {
		select {
		case <-session.done:
		case <-time.After(2 * time.Second):
			t.Fatal("idle process was not reaped")
		}
	}
	if m.testCount() != 0 {
		t.Fatalf("active = %d after idle timeout", m.testCount())
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(filepath.Join(dir, "child-survived")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("idle descendant survived or could not be checked: %v", err)
	}
}

func TestExecSessionCapacityEvictsLeastRecentlyUsed(t *testing.T) {
	m := newTestSessionManager(t, SessionManagerConfig{MaxSessions: 2})
	start := func() (ExecSessionResult, *execSession) {
		t.Helper()
		result, err := m.Start(t.Context(), ExecSessionRequest{Command: "exec sleep 30", YieldTime: 250 * time.Millisecond})
		if err != nil || !result.Running {
			t.Fatalf("start = %+v, %v", result, err)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		return result, m.entries[result.SessionID]
	}
	oldest, first := start()
	secondID, second := start()
	if _, err := m.WriteStdin(t.Context(), oldest.SessionID, "", 250*time.Millisecond, 0); err != nil {
		t.Fatal(err)
	}
	_, third := start()
	select {
	case <-second.done:
	case <-time.After(2 * time.Second):
		t.Fatal("evicted child process was not reaped")
	}
	if _, err := m.WriteStdin(t.Context(), secondID.SessionID, "", 0, 0); err == nil {
		t.Fatal("evicted session still exists")
	}
	if first.exited() || third.exited() || m.testCount() != 2 {
		t.Fatal("LRU evicted the wrong session")
	}
	m.Close()
	if !first.exited() || !third.exited() || m.testCount() != 0 {
		t.Fatal("Close did not reap every session")
	}
}

func TestExecSessionBoundedHeadAndTail(t *testing.T) {
	m := newTestSessionManager(t, SessionManagerConfig{MaxBufferBytes: 256})
	output := strings.Repeat("x", 400)
	result, err := m.Start(t.Context(), ExecSessionRequest{Command: "printf 'HEAD" + output + "TAIL'"})
	if err != nil || result.Running || !result.Truncated || len(result.Output) > 256 ||
		!strings.HasPrefix(result.Output, "HEAD") || !strings.HasSuffix(result.Output, "TAIL") {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestExecSessionPolicy(t *testing.T) {
	for _, mode := range []security.Mode{security.ModeNormal, security.ModeYOLO, security.ModeTrust, security.ModeStrict} {
		policy := security.New().WithMode(mode)
		for _, test := range []struct {
			tool, args string
			decision   executor.Decision
			reason     string
		}{
			{"exec_command", `{"command":"echo hello","tty":true}`, executor.DecisionConfirm, InteractiveExecWarning},
			{"exec_command", `{"command":"rm -rf /","tty":true}`, executor.DecisionDeny, "blocked by security policy"},
			{"write_stdin", `{"session_id":"unused","chars":"rm -rf /\n"}`, executor.DecisionDeny, "blocked by security policy"},
			{"write_stdin", `{"session_id":"unused","chars":"mkfs"}`, executor.DecisionDeny, "blocked by security policy"},
			{"write_stdin", `{"session_id":"unused","chars":"ordinary input\n"}`, executor.DecisionAllow, ""},
		} {
			tool, ok := executor.FindTool(test.tool)
			if !ok {
				t.Fatalf("%s was not registered", test.tool)
			}
			raw := json.RawMessage(test.args)
			for _, check := range []func(json.RawMessage) (executor.Decision, string){
				tool.Check,
				func(payload json.RawMessage) (executor.Decision, string) { return tool.PolicyCheck(payload, policy) },
			} {
				if got, reason := check(raw); got != test.decision || !strings.Contains(reason, test.reason) {
					t.Errorf("mode=%d %s %s: got %d %q", mode, test.tool, test.args, got, reason)
				}
			}
		}
	}
}

func TestExecSessionCancellationBeforeYieldReapsProcess(t *testing.T) {
	m := newTestSessionManager(t, SessionManagerConfig{})
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.Start(ctx, ExecSessionRequest{Command: "touch started; exec sleep 30", CWD: dir})
		done <- err
	}()
	waitForMarkers(t, filepath.Join(dir, "started"))
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || m.testCount() != 0 {
			t.Fatalf("start error = %v, active = %d", err, m.testCount())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled process was not reaped")
	}
}
