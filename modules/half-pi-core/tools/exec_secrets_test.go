//go:build !windows

package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

func TestExecCommandSecretValidation(t *testing.T) {
	tool := commandTool("exec_command", "")

	cases := []struct {
		name     string
		args     string
		wantDeny bool
	}{
		{
			name:     "valid secrets and secret_files",
			args:     `{"command":"echo ok","secrets":{"GH_TOKEN":"vault:github_token"},"secret_files":{"SSH_KEY":"vault:deploy_ssh_key"}}`,
			wantDeny: false,
		},
		{
			name:     "reject LD_PRELOAD",
			args:     `{"command":"echo ok","secrets":{"LD_PRELOAD":"vault:evil_so"}}`,
			wantDeny: true,
		},
		{
			name:     "reject PATH",
			args:     `{"command":"echo ok","secret_files":{"PATH":"vault:evil_path"}}`,
			wantDeny: true,
		},
		{
			name:     "reject DYLD prefix",
			args:     `{"command":"echo ok","secrets":{"DYLD_INSERT_LIBRARIES":"vault:evil_dylib"}}`,
			wantDeny: true,
		},
		{
			name:     "reject invalid handle",
			args:     `{"command":"echo ok","secrets":{"GH_TOKEN":"github_token"}}`,
			wantDeny: true,
		},
		{
			name:     "reject duplicate env across secrets and secret_files",
			args:     `{"command":"echo ok","secrets":{"DUP_VAR":"vault:sec_a"},"secret_files":{"DUP_VAR":"vault:sec_b"}}`,
			wantDeny: true,
		},
		{
			name:     "reject tty true with secrets",
			args:     `{"command":"echo ok","tty":true,"secrets":{"GH_TOKEN":"vault:github_token"}}`,
			wantDeny: true,
		},
		{
			name:     "reject tty true with secret_files",
			args:     `{"command":"echo ok","tty":true,"secret_files":{"SSH_KEY":"vault:deploy_ssh_key"}}`,
			wantDeny: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision, reason := tool.Check(json.RawMessage(tc.args))
			if tc.wantDeny && decision != executor.DecisionDeny {
				t.Fatalf("expected DecisionDeny, got %v (reason=%q)", decision, reason)
			}
			if !tc.wantDeny && decision == executor.DecisionDeny {
				t.Fatalf("unexpected DecisionDeny: %q", reason)
			}
		})
	}
}

func TestExecCommandEnvSecretInjectionAndRedaction(t *testing.T) {
	for _, mode := range []string{"session", "direct"} {
		t.Run(mode, func(t *testing.T) {
			mgr := NewSessionManager(SessionManagerConfig{})
			defer mgr.Close()

			t.Setenv(security.HandTokenEnv, "hand-secret-token-must-not-leak")
			secretVal := []byte("ghp_RealTokenValue_998877")

			var progressMu sync.Mutex
			var progressChunks []string
			ctx := WithSessionManager(context.Background(), mgr)
			ctx = WithTransientSecrets(ctx, []TransientSecret{
				{EnvName: "MY_GH_TOKEN", SecretName: "github_token", Kind: SecretKindEnv, Value: secretVal},
			})
			ctx = executor.WithProgress(ctx, func(p executor.Progress) {
				progressMu.Lock()
				progressChunks = append(progressChunks, p.Data)
				progressMu.Unlock()
			})

			argsObj := map[string]any{
				"command": `test "$MY_GH_TOKEN" = "ghp_RealTokenValue_998877" && test -z "$HAND_TOKEN" && echo "leaked=$MY_GH_TOKEN"`,
				"secrets": map[string]string{"MY_GH_TOKEN": "vault:github_token"},
			}
			if mode == "direct" {
				argsObj["timeout"] = 5
			}
			rawArgs, _ := json.Marshal(argsObj)
			res := executeCommand(ctx, rawArgs, "")
			if !res.Success {
				t.Fatalf("expected success, got error=%q output=%q", res.Error, res.Output)
			}
			if !strings.Contains(res.Output, "***REDACTED:github_token***") {
				t.Fatalf("expected redacted placeholder in output, got %q", res.Output)
			}
			if strings.Contains(res.Output, "ghp_RealTokenValue_998877") {
				t.Fatalf("secret leaked in final output: %q", res.Output)
			}

			progressMu.Lock()
			joinedProgress := strings.Join(progressChunks, "")
			progressMu.Unlock()
			if strings.Contains(joinedProgress, "ghp_RealTokenValue_998877") {
				t.Fatalf("secret leaked in streaming progress: %q", joinedProgress)
			}

			// Secret byte slice must be zeroed after execution.
			for i, b := range secretVal {
				if b != 0 {
					t.Fatalf("secret byte %d not zeroed after execution: %v", i, b)
				}
			}
		})
	}
}

func TestExecCommandSecretFileInjectionAndCleanup(t *testing.T) {
	for _, mode := range []string{"session", "direct"} {
		t.Run(mode, func(t *testing.T) {
			mgr := NewSessionManager(SessionManagerConfig{})
			defer mgr.Close()

			secretVal := []byte("PRIVATE_KEY_MATERIAL_123456")
			ctx := WithSessionManager(context.Background(), mgr)
			ctx = WithTransientSecrets(ctx, []TransientSecret{
				{EnvName: "DEPLOY_KEY_FILE", SecretName: "deploy_key", Kind: SecretKindFile, Value: secretVal},
			})

			argsObj := map[string]any{
				"command": `echo "PATH=$DEPLOY_KEY_FILE"; ls -ld "$DEPLOY_KEY_FILE"; cat "$DEPLOY_KEY_FILE"`,
				"secret_files": map[string]string{
					"DEPLOY_KEY_FILE": "vault:deploy_key",
				},
			}
			if mode == "direct" {
				argsObj["timeout"] = 5
			}
			rawArgs, _ := json.Marshal(argsObj)
			res := executeCommand(ctx, rawArgs, "")
			if !res.Success {
				t.Fatalf("expected success, got error=%q output=%q", res.Error, res.Output)
			}
			if strings.Contains(res.Output, "PRIVATE_KEY_MATERIAL_123456") {
				t.Fatalf("file secret leaked in output: %q", res.Output)
			}
			if !strings.Contains(res.Output, "***REDACTED:deploy_key***") {
				t.Fatalf("expected redacted placeholder in output, got %q", res.Output)
			}
			if !strings.Contains(res.Output, "-rw-------") {
				t.Fatalf("expected 0600 file mode in output, got %q", res.Output)
			}

			// Extract secret file path and verify both file and temp dir were removed.
			var secretPath string
			for _, line := range strings.Split(res.Output, "\n") {
				if p, ok := strings.CutPrefix(strings.TrimSpace(line), "PATH="); ok {
					secretPath = p
					break
				}
			}
			if secretPath == "" {
				t.Fatalf("could not extract secret file path from output: %q", res.Output)
			}
			if _, err := os.Stat(secretPath); !os.IsNotExist(err) {
				t.Fatalf("secret file %q still exists after exit: err=%v", secretPath, err)
			}
			if _, err := os.Stat(filepath.Dir(secretPath)); !os.IsNotExist(err) {
				t.Fatalf("secret temp dir %q still exists after exit: err=%v", filepath.Dir(secretPath), err)
			}
			for i, b := range secretVal {
				if b != 0 {
					t.Fatalf("secret byte %d not zeroed after execution: %v", i, b)
				}
			}
		})
	}
}

func TestExecCommandDefenseInDepthRejectsDangerousTransientEnvAndTTY(t *testing.T) {
	ctx := WithTransientSecrets(context.Background(), []TransientSecret{
		{EnvName: "LD_PRELOAD", SecretName: "evil", Kind: SecretKindEnv, Value: []byte("/tmp/evil.so")},
	})
	res := executeCommand(ctx, json.RawMessage(`{"command":"echo hi","timeout":5}`), "")
	if res.Success || !strings.Contains(res.Error, "forbidden secret env name") {
		t.Fatalf("expected LD_PRELOAD rejection, got success=%v err=%q", res.Success, res.Error)
	}

	ttyCtx := WithTransientSecrets(context.Background(), []TransientSecret{
		{EnvName: "SAFE_VAR", SecretName: "ok", Kind: SecretKindEnv, Value: []byte("abcdef123")},
	})
	res = executeCommand(ttyCtx, json.RawMessage(`{"command":"echo hi","tty":true}`), "")
	if res.Success || !strings.Contains(res.Error, "tty") {
		t.Fatalf("expected tty rejection, got success=%v err=%q", res.Success, res.Error)
	}
}

type recordingExtraROSandbox struct {
	mu      sync.Mutex
	extraRO []string
}

func (r *recordingExtraROSandbox) Wrap(cmd *exec.Cmd) (*exec.Cmd, error) {
	return cmd, nil
}

func (r *recordingExtraROSandbox) WrapWithExtraReadOnly(cmd *exec.Cmd, extraReadOnly []string) (*exec.Cmd, error) {
	r.mu.Lock()
	r.extraRO = append([]string(nil), extraReadOnly...)
	r.mu.Unlock()
	return cmd, nil
}

func (r *recordingExtraROSandbox) Info() sandbox.Info {
	return sandbox.Info{Mode: sandbox.ModeWorkspaceWrite, Backend: sandbox.BackendBwrap, Available: true}
}

func TestExecCommandSecretFilePassesExtraReadOnlyToSandbox(t *testing.T) {
	sb := &recordingExtraROSandbox{}
	ctx := WithExecSandbox(context.Background(), sb)
	ctx = WithTransientSecrets(ctx, []TransientSecret{
		{EnvName: "CERT_FILE", SecretName: "tls_cert", Kind: SecretKindFile, Value: []byte("CERT_DATA_123456")},
	})
	res := executeCommand(ctx, json.RawMessage(`{"command":"test -r \"$CERT_FILE\"","timeout":5}`), "")
	if !res.Success {
		t.Fatalf("expected success, got error=%q", res.Error)
	}
	sb.mu.Lock()
	gotRO := sb.extraRO
	sb.mu.Unlock()
	if len(gotRO) != 1 || gotRO[0] == "" {
		t.Fatalf("expected sandbox ExtraReadOnly to receive secret temp dir, got %v", gotRO)
	}
}
