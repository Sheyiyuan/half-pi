//go:build !windows

package hand

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/taskmanager"
)

func TestHandTransientSecretsHandoffAndRejection(t *testing.T) {
	h := New(nil, nil)
	t.Cleanup(func() { _ = h.Close() })
	var result protocol.RPCResult
	var rejection protocol.RPCRejected
	h.send = func(typ string, payload any) error {
		switch typ {
		case protocol.TypeRPCResult:
			result = payload.(protocol.RPCResult)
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
		env.TransientSecrets = rpc.TransientSecrets
		h.handleRPC(t.Context(), *env)
	}

	const secretVal = "hand-unit-secret-value-12345"
	// 1. Non-exec_command tool with TransientSecrets must be rejected.
	nonExec := testRPC("non-exec-secret", "read_file", map[string]any{"path": "README.md"}, 2*time.Second)
	nonExec.TransientSecrets = []protocol.TransientSecret{
		{EnvName: "API_KEY", SecretName: "api_key", Kind: "env", Value: []byte(secretVal)},
	}
	call(nonExec)
	if rejection.Code != protocol.RejectInvalidRequest || !strings.Contains(rejection.Reason, "exec_command") {
		t.Fatalf("expected RejectInvalidRequest for non-exec_command with secrets, got rejection=%+v result=%+v", rejection, result)
	}

	// 2. exec_command with TransientSecrets injects env var, redacts output, and zeroes buffer.
	secretBuf := []byte(secretVal)
	execRPC := testRPC("exec-secret-ok", "exec_command", map[string]any{
		"command": fmt.Sprintf(`printf "len=%%d val=%%s\n" "${#TEST_SEC}" "$TEST_SEC"`),
		"secrets": map[string]any{"TEST_SEC": "vault:test_sec"},
	}, 5*time.Second)
	execRPC.TransientSecrets = []protocol.TransientSecret{
		{EnvName: "TEST_SEC", SecretName: "test_sec", Kind: "env", Value: secretBuf},
	}
	digest, err := protocol.RPCApprovalDigest(execRPC, h.nodeID())
	if err != nil {
		t.Fatal(err)
	}
	execRPC.Approval = &protocol.Approval{
		Approved: true, Source: "mind", Mode: "normal", OneShot: true, ArgsDigest: digest,
		ApprovedAt: time.Now().UnixMilli(), ExpiresAt: execRPC.DeadlineAt,
	}
	call(execRPC)
	if !result.Success || rejection.Code != "" {
		t.Fatalf("exec_command with transient secret failed: result=%+v rejection=%+v", result, rejection)
	}
	wantLen := fmt.Sprintf("len=%d", len(secretVal))
	if !strings.Contains(result.Output, wantLen) {
		t.Fatalf("expected %q in output, got %q", wantLen, result.Output)
	}
	if !strings.Contains(result.Output, "***REDACTED:test_sec***") || strings.Contains(result.Output, secretVal) {
		t.Fatalf("output not properly redacted: %q", result.Output)
	}
	if !bytes.Equal(secretBuf, make([]byte, len(secretVal))) {
		t.Fatalf("expected secret buffer to be zeroed after handleRPC, got %q", secretBuf)
	}
}

func TestHandRejectsMismatchedOrMissingSecretPayload(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mapping map[string]any
		payload *protocol.TransientSecret
	}{
		{"missing", map[string]any{"TEST_SEC": "vault:test_secret"}, nil},
		{"extra", nil, &protocol.TransientSecret{EnvName: "TEST_SEC", SecretName: "test_secret", Kind: "env"}},
		{"env", map[string]any{"TEST_SEC": "vault:test_secret"}, &protocol.TransientSecret{EnvName: "OTHER_SEC", SecretName: "test_secret", Kind: "env"}},
		{"name", map[string]any{"TEST_SEC": "vault:test_secret"}, &protocol.TransientSecret{EnvName: "TEST_SEC", SecretName: "other_secret", Kind: "env"}},
		{"kind", map[string]any{"TEST_SEC": "vault:test_secret"}, &protocol.TransientSecret{EnvName: "TEST_SEC", SecretName: "test_secret", Kind: "file"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(nil, nil)
			t.Cleanup(func() { _ = h.Close() })
			var rejection protocol.RPCRejected
			h.send = func(typ string, payload any) error {
				if typ == protocol.TypeRPCAccepted || typ == protocol.TypeRPCResult {
					t.Error("mismatched secret request reached execution")
				}
				if typ == protocol.TypeRPCRejected {
					rejection = payload.(protocol.RPCRejected)
				}
				return nil
			}
			rpc := testRPC("mismatch-secret", "exec_command", map[string]any{"command": "printf ok", "secrets": tc.mapping}, time.Second)
			value := []byte("secret-payload-fixture")
			if tc.payload != nil {
				secret := *tc.payload
				secret.Value = value
				rpc.TransientSecrets = []protocol.TransientSecret{secret}
			}
			env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
			if err != nil {
				t.Fatal(err)
			}
			h.handleRPC(t.Context(), *env)
			if rejection.Code != protocol.RejectInvalidRequest {
				t.Fatalf("unexpected rejection: %+v", rejection)
			}
			if tc.payload != nil && !bytes.Equal(value, make([]byte, len(value))) {
				t.Fatal("invalid secret payload was retained")
			}
		})
	}
}

func TestHandQueuedSecretTaskClearsPayloadOnCancel(t *testing.T) {
	manager, err := taskmanager.New(taskmanager.Config{
		Dir: t.TempDir(), MaxRunning: 1, MaxRuntime: time.Minute, MaxLogBytes: 8192, Retention: time.Hour, MaxRetained: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewWithTaskManager(nil, nil, manager)
	t.Cleanup(func() { _ = h.Close() })
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	occupying := approvedBackgroundRPC(t, "0808080808080808", h.nodeID(), "exec_command", map[string]any{"command": "printf ok"}, time.Minute)
	if _, _, err := manager.Start(occupying, "occupying", func(context.Context, executor.ProgressFunc) *executor.ToolResult {
		close(started)
		<-release
		return &executor.ToolResult{Success: true}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("occupying task did not start")
	}
	var admitted protocol.RPCResult
	h.send = func(typ string, payload any) error {
		if typ == protocol.TypeRPCRejected {
			t.Errorf("queued secret task rejected: %+v", payload)
		}
		if typ == protocol.TypeRPCResult {
			admitted = payload.(protocol.RPCResult)
		}
		return nil
	}
	rpc := approvedBackgroundRPC(t, "0909090909090909", h.nodeID(), "exec_command", map[string]any{
		"command": "printf ok", "secrets": map[string]any{"TEST_SEC": "vault:test_secret"},
	}, time.Minute)
	value := []byte("queued-secret-payload")
	rpc.TransientSecrets = []protocol.TransientSecret{{EnvName: "TEST_SEC", SecretName: "test_secret", Kind: "env", Value: value}}
	env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
	if err != nil {
		t.Fatal(err)
	}
	h.handleRPC(t.Context(), *env)
	if !admitted.Success || admitted.TaskStatus != protocol.TaskPending || string(value) != "queued-secret-payload" {
		t.Fatalf("queued admission did not transfer ownership to task: %+v", admitted)
	}
	status, err := manager.Cancel(rpc.RunID)
	if err != nil || status != protocol.TaskCancelCancelled || !bytes.Equal(value, make([]byte, len(value))) {
		t.Fatalf("cancelled queued task retained payload: status=%s err=%v", status, err)
	}
}
