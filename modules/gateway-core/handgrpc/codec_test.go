package handgrpc

import (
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
