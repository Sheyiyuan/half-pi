//go:build !windows

package hand

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	_ "github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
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
