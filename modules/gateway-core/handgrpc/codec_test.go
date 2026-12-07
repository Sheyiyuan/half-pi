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
