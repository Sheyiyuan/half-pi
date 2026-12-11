package handgrpc

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestEmptyTaskResponsesSurviveProtobuf(t *testing.T) {
	for _, tc := range []struct {
		typ     string
		payload any
		check   func(protocol.Envelope) error
	}{
		{
			typ: protocol.TypeTaskLogResp,
			payload: protocol.TaskLogResp{
				ID: "request", TaskID: "task", Data: []byte{}, EOF: true,
			},
			check: func(env protocol.Envelope) error {
				log, err := protocol.DecodePayload[protocol.TaskLogResp](&env)
				if err != nil {
					return err
				}
				return protocol.ValidateTaskLogResp(log)
			},
		},
		{
			typ: protocol.TypeTaskResultResp,
			payload: protocol.TaskResultResp{
				ID: "request", TaskID: "task", Blocks: []protocol.ToolResultBlock{},
			},
			check: func(env protocol.Envelope) error {
				result, err := protocol.DecodePayload[protocol.TaskResultResp](&env)
				if err != nil {
					return err
				}
				return protocol.ValidateTaskResultResp(result)
			},
		},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			env, err := protocol.NewEnvelope("request", tc.typ, tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			outbound, err := encodeHand(*env)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := proto.Marshal(outbound)
			if err != nil {
				t.Fatal(err)
			}
			var inbound wire.HandMessage
			if err := proto.Unmarshal(raw, &inbound); err != nil {
				t.Fatal(err)
			}
			got, err := decodeHand(&inbound)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.check(got); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFileObservationSurvivesProtobuf(t *testing.T) {
	content := `{"canonical_path":"/workspace/file","sha256":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":1,"mtime_unix_ns":42}`
	block := protocol.ToolResultBlock{Kind: protocol.ToolResultBlockFileObservation, Content: content, Bytes: len(content)}
	result := protocol.RPCResult{RunID: "run", Success: true, Blocks: []protocol.ToolResultBlock{block}}
	env, err := protocol.NewEnvelope("", protocol.TypeRPCResult, result)
	if err != nil {
		t.Fatal(err)
	}
	outbound, err := encodeHand(*env)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := proto.Marshal(outbound)
	if err != nil {
		t.Fatal(err)
	}
	var inbound wire.HandMessage
	if err := proto.Unmarshal(raw, &inbound); err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeHand(&inbound)
	if err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodePayload[protocol.RPCResult](&decoded)
	if err != nil || len(got.Blocks) != 1 || got.Blocks[0].Kind != block.Kind || got.Blocks[0].Content != content {
		t.Fatalf("decoded result = %+v, %v", got, err)
	}
	if err := protocol.ValidateRPCResult(got); err != nil {
		t.Fatal(err)
	}
	got.Success = false
	if err := protocol.ValidateRPCResult(got); err == nil {
		t.Fatal("failed RPC accepted an internal observation")
	}
	task := protocol.TaskResultResp{ID: "request", TaskID: "task", Blocks: []protocol.ToolResultBlock{block}}
	if err := protocol.ValidateTaskResultResp(task); err == nil {
		t.Fatal("task/Face result accepted an internal observation")
	}
}

func TestExecProgressDigestSurvivesProtobuf(t *testing.T) {
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	env, err := protocol.NewEnvelope("", protocol.TypeRPCResult, protocol.RPCResult{RunID: "run", Success: true, ProgressDigest: digest})
	if err != nil {
		t.Fatal(err)
	}
	outbound, err := encodeHand(*env)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := proto.Marshal(outbound)
	if err != nil {
		t.Fatal(err)
	}
	var inbound wire.HandMessage
	if err := proto.Unmarshal(raw, &inbound); err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeHand(&inbound)
	if err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodePayload[protocol.RPCResult](&decoded)
	if err != nil || got.ProgressDigest != digest || protocol.ValidateRPCResult(got) != nil {
		t.Fatalf("decoded result = %+v, %v", got, err)
	}
	got.ProgressDigest = "sha256:bad"
	if err := protocol.ValidateRPCResult(got); err == nil {
		t.Fatal("malformed progress digest was accepted")
	}
}

func TestTransientSecretsRoundtripAndDigestExclusion(t *testing.T) {
	const rawSecret = "ghp_SuperSecretToken_123456"
	const rawKeyFile = "-----BEGIN PRIVATE KEY-----\nTEST\n-----END PRIVATE KEY-----"

	baseRPC := protocol.RPC{
		RunID:      "run-sec-1",
		Tool:       "exec_command",
		Args:       map[string]any{"command": "gh pr list", "secrets": map[string]any{"GH_TOKEN": "vault:github_token"}},
		DeadlineAt: 1700000000000,
	}
	withSecrets := baseRPC
	withSecrets.TransientSecrets = []protocol.TransientSecret{
		{EnvName: "GH_TOKEN", SecretName: "github_token", Kind: "env", Value: []byte(rawSecret)},
		{EnvName: "SSH_KEY", SecretName: "deploy_key", Kind: "file", Value: []byte(rawKeyFile)},
	}

	// 1. RPCApprovalDigest must completely exclude transient secret values.
	d1, err := protocol.RPCApprovalDigest(baseRPC, "hand-1")
	if err != nil {
		t.Fatal(err)
	}
	d2, err := protocol.RPCApprovalDigest(withSecrets, "hand-1")
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatalf("RPCApprovalDigest changed when TransientSecrets added: %q vs %q", d1, d2)
	}

	// 2. JSON marshaling of RPC and Envelope must never contain secret values.
	rpcJSON, err := json.Marshal(withSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rpcJSON), rawSecret) || strings.Contains(string(rpcJSON), rawKeyFile) {
		t.Fatalf("TransientSecrets leaked into RPC JSON: %s", rpcJSON)
	}

	env, err := protocol.NewEnvelope("", protocol.TypeRPC, withSecrets)
	if err != nil {
		t.Fatal(err)
	}
	envJSON, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(envJSON), rawSecret) || strings.Contains(string(envJSON), rawKeyFile) {
		t.Fatalf("TransientSecrets leaked into Envelope JSON: %s", envJSON)
	}

	// 3. Protobuf roundtrip preserves TransientSecrets cleanly.
	outbound, err := encodeMind(*env)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := proto.Marshal(outbound)
	if err != nil {
		t.Fatal(err)
	}
	var inbound wire.MindMessage
	if err := proto.Unmarshal(raw, &inbound); err != nil {
		t.Fatal(err)
	}
	decodedEnv, err := decodeMind(&inbound)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(decodedEnv.Payload), rawSecret) || strings.Contains(string(decodedEnv.Payload), rawKeyFile) {
		t.Fatalf("TransientSecrets leaked into decoded Envelope Payload JSON: %s", decodedEnv.Payload)
	}
	decodedRPC, err := protocol.DecodePayload[protocol.RPC](&decodedEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(decodedRPC.TransientSecrets) != 2 {
		t.Fatalf("got %d transient secrets, want 2", len(decodedRPC.TransientSecrets))
	}
	if decodedRPC.TransientSecrets[0].EnvName != "GH_TOKEN" ||
		decodedRPC.TransientSecrets[0].SecretName != "github_token" ||
		decodedRPC.TransientSecrets[0].Kind != "env" ||
		!bytes.Equal(decodedRPC.TransientSecrets[0].Value, []byte(rawSecret)) {
		t.Fatalf("secret[0] mismatch: %+v", decodedRPC.TransientSecrets[0])
	}
	if decodedRPC.TransientSecrets[1].EnvName != "SSH_KEY" ||
		decodedRPC.TransientSecrets[1].SecretName != "deploy_key" ||
		decodedRPC.TransientSecrets[1].Kind != "file" ||
		!bytes.Equal(decodedRPC.TransientSecrets[1].Value, []byte(rawKeyFile)) {
		t.Fatalf("secret[1] mismatch: %+v", decodedRPC.TransientSecrets[1])
	}
}

func TestExecSessionMetadataProtobufRoundtrip(t *testing.T) {
	for _, exited := range []bool{false, true} {
		want := protocol.ExecSessionResult{ID: "00112233445566778899aabbccddeeff", Exited: exited}
		env, err := protocol.NewEnvelope("", protocol.TypeRPCResult, protocol.RPCResult{RunID: "run", Success: true, ExecSession: &want})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := encodeHand(*env)
		if err != nil {
			t.Fatal(err)
		}
		data, err := proto.Marshal(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var frame wire.HandMessage
		if err := proto.Unmarshal(data, &frame); err != nil {
			t.Fatal(err)
		}
		decoded, err := decodeHand(&frame)
		if err != nil {
			t.Fatal(err)
		}
		got, err := protocol.DecodePayload[protocol.RPCResult](&decoded)
		if err != nil || got.ExecSession == nil || *got.ExecSession != want || protocol.ValidateRPCResult(got) != nil {
			t.Fatalf("invalid session metadata roundtrip: %+v, %v", got, err)
		}
		got.ExecSession.ID = "invalid"
		if err := protocol.ValidateRPCResult(got); err == nil {
			t.Fatal("invalid session ID accepted")
		}
	}
}
