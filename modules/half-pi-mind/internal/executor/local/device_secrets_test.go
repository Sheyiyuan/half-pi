package local

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func TestRemoteSecretResolutionDeduplicatesAndCapsExpandedPayload(t *testing.T) {
	refs := make([]tools.ExecSecretRef, tools.MaxExecSecretMappings)
	for i := range refs {
		refs[i] = tools.ExecSecretRef{EnvName: fmt.Sprintf("TOKEN_%d", i), SecretName: "shared_token", Kind: tools.SecretKindFile}
	}
	var calls int
	var value []byte
	resolve := func(ref tools.ExecSecretRef) (vault.ResolvedSecret, error) {
		calls++
		return vault.ResolvedSecret{Meta: vault.SecretMeta{Kind: ref.Kind}, Value: value}, nil
	}
	if _, err := resolveDeviceSecrets(append(refs, refs[0]), resolve); err == nil || calls != 0 {
		t.Fatalf("too many mappings reached decryption: %v, %d calls", err, calls)
	}

	value = bytes.Repeat([]byte("x"), tools.MaxExecSecretBytes/len(refs)+1)
	rejected, err := resolveDeviceSecrets(refs, resolve)
	if err == nil || calls != 1 || rejected.redactor != nil || len(rejected.payloads) != 0 || bytes.Count(value, []byte{0}) != len(value) {
		t.Fatalf("expanded size violation failed to reject or clear plaintext: %v, %d calls", err, calls)
	}
	value = bytes.Repeat([]byte("x"), tools.MaxExecSecretBytes/len(refs))
	calls = 0
	accepted, err := resolveDeviceSecrets(refs, resolve)
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.zero()
	if calls != 1 || len(accepted.payloads) != len(refs) || &accepted.payloads[1].Value[0] != &accepted.payloads[0].Value[0] {
		t.Fatalf("accepted payload didn't share one resolution: %d calls, %d entries", calls, len(accepted.payloads))
	}
}

type secretChangingApprover func(approval.Request) approval.Resolution

func (a secretChangingApprover) Confirm(_ context.Context, request approval.Request) approval.Resolution {
	return a(request)
}

func TestChangedSecretAfterApprovalDoesNotCreateDurableTask(t *testing.T) {
	for _, change := range []string{"rotate", "replace"} {
		t.Run(change, func(t *testing.T) {
			const sessionID = "vault-session"
			const handID = "vault-hand"
			db, err := store.New(filepath.Join(t.TempDir(), "mind.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			group, err := db.UpsertGroup(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := db.CreateSession(group.ID, sessionID); err != nil {
				t.Fatal(err)
			}
			service, err := vault.New(db, bytes.Repeat([]byte("k"), vault.MasterKeySize))
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			before, err := service.Set(vault.SetInput{Name: "deploy_token", Kind: vault.KindEnv, Value: []byte("old-credential")})
			if err != nil {
				t.Fatal(err)
			}

			var req approval.Request
			approver := secretChangingApprover(func(request approval.Request) approval.Resolution {
				req = request
				if change == "replace" {
					if err := service.Delete(before.Name); err != nil {
						t.Fatal(err)
					}
				}
				after, err := service.Set(vault.SetInput{Name: before.Name, Kind: before.Kind, Value: []byte("changed-credential")})
				if err != nil || (change == "replace" && after.ID == before.ID) || (change == "rotate" && after.Version == before.Version) {
					t.Fatalf("vault did not change as expected: %+v, %v", after, err)
				}
				return approval.Resolution{Decision: protocol.FaceApprovalAllowOnce}
			})
			authorizer := lifecycle.NewMindAuthorizer("review", security.New(), approver)
			authorizer.SetVault(service)
			runtime := executor.NewToolRuntime(authorizer, nil)
			h := hub.New()
			t.Cleanup(h.Close)
			enableTestHandshake(h)
			runs := remoteexec.NewRegistry(db)
			authority := remoteexec.NewAuthority(h, runs, nil)
			defer authority.Close()
			h.OnMessage(authority.HandleHandMessage)
			transport := &countingExecTransport{handControlTransport: handControlTransport{
				ctx: t.Context(), incoming: make(chan protocol.Envelope, 1), workspace: testHandCredentials(handID).Info.WorkDir,
			}}
			connectSessionFixtureHand(t, h, handID, transport)
			bridge := &RemoteBridge{Hub: h, Authority: authority, Runs: runs, Vault: service,
				Tasks: remoteexec.NewTaskService(authority, db), SessionID: func() string { return sessionID },
				PrepareRemote: runtime.PrepareExternal}
			result := executeDeviceTool(t.Context(), bridge, HandCallOptions{
				HandID: handID, Tool: "exec_command", Background: true, TaskTimeoutMs: 5000,
				Args: map[string]any{"command": "true", "secrets": map[string]any{"TOKEN": "vault:deploy_token"}},
			})
			if result.Success || !strings.Contains(result.Error, vault.ErrSecretChanged.Error()) || req.RunID == "" || req.ArgsDigest == "" {
				t.Fatalf("changed secret start returned %+v (approval run %q)", result, req.RunID)
			}
			run, err := db.GetRemoteRun(req.RunID)
			if err != nil || run.Status != protocol.RunRejected || !run.SentAt.IsZero() {
				t.Fatalf("remote run = %+v, %v", run, err)
			}
			tasks, err := db.ListRemoteTasksBySession(sessionID)
			if err != nil || len(tasks) != 0 || transport.requests != 1 {
				t.Fatalf("pre-dispatch failure left task or sent RPC: %+v, requests=%d, err=%v", tasks, transport.requests, err)
			}
		})
	}
}
