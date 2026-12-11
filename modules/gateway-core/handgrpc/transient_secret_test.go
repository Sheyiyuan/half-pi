package handgrpc

import (
	"bytes"
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestSenderOwnsTransientSecretUntilWriteCompletes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	writeCtx, stopWrite := context.WithCancel(ctx)
	defer stopWrite()
	callerValue := []byte{0, 255, 254, 't', 'e', 's', 't'}
	want := bytes.Clone(callerValue)
	frame := encodeTestSecretFrame(t, callerValue)
	frameValue := frame.GetRun().GetTransientSecrets()[0].GetValue()
	started := make(chan struct{})
	allowMarshal := make(chan struct{})
	defer func() {
		select {
		case <-allowMarshal:
		default:
			close(allowMarshal)
		}
	}()
	type encodedFrame struct {
		data []byte
		err  error
	}
	encoded := make(chan encodedFrame, 1)
	writer := newSender(streamCtx, stopStream, func(frame *wire.MindMessage) error {
		close(started)
		<-allowMarshal
		data, err := proto.Marshal(frame)
		encoded <- encodedFrame{data: data, err: err}
		return err
	})
	cleared := make(chan struct{})
	writer.clear = func(frame *wire.MindMessage) {
		clearMindMessageSecrets(frame)
		close(cleared)
	}
	returned := make(chan error, 1)
	go func() { returned <- writer.send(writeCtx, frame) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stopWrite()
	if err := <-returned; status.Code(err) != codes.Canceled {
		t.Fatalf("send returned %v, want cancellation", err)
	}
	clear(callerValue)
	select {
	case <-cleared:
		t.Fatal("wire bytes cleared before writer completed")
	default:
	}
	close(allowMarshal)
	result := <-encoded
	if result.err != nil {
		t.Fatal(result.err)
	}
	var decoded wire.MindMessage
	if err := proto.Unmarshal(result.data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded.GetRun().GetTransientSecrets()[0].GetValue(), want) {
		t.Fatal("clearing the caller buffer changed the wire credential")
	}
	<-cleared
	if !bytes.Equal(frameValue, make([]byte, len(want))) || frame.GetRun().GetTransientSecrets()[0].GetValue() != nil {
		t.Fatal("wire credential not cleared after write")
	}
}

func TestSenderClearsAbandonedTransientSecret(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wrote := make(chan struct{}, 1)
	writer := newSender(ctx, cancel, func(*wire.MindMessage) error {
		wrote <- struct{}{}
		return nil
	})
	writer.clear = clearMindMessageSecrets
	writer.gate <- struct{}{}
	callerValue := []byte("testing-only-value")
	frame := encodeTestSecretFrame(t, callerValue)
	frameValue := frame.GetRun().GetTransientSecrets()[0].GetValue()
	writeCtx, stopWrite := context.WithCancel(ctx)
	stopWrite()
	if err := writer.send(writeCtx, frame); status.Code(err) != codes.Canceled {
		t.Fatalf("queued send returned %v, want cancellation", err)
	}
	select {
	case <-wrote:
		t.Fatal("cancelled send reached the writer")
	default:
	}
	if !bytes.Equal(frameValue, make([]byte, len(callerValue))) || string(callerValue) != "testing-only-value" {
		t.Fatal("abandoned send failed to clear only its own copy")
	}
}

func TestDecodeClearsTransientSecretOnMalformedRun(t *testing.T) {
	value := []byte("decode-test-value")
	frame := encodeTestSecretFrame(t, value)
	run := frame.GetRun()
	secret := run.GetTransientSecrets()[0]
	buffer := secret.GetValue()
	run.ArgsJson = []byte("invalid JSON")
	if _, err := decodeMind(frame); err == nil {
		t.Fatal("malformed RPC accepted")
	}
	if !bytes.Equal(buffer, make([]byte, len(value))) || secret.GetValue() != nil {
		t.Fatal("malformed RPC retained its credential buffer")
	}
}

func encodeTestSecretFrame(t *testing.T, value []byte) *wire.MindMessage {
	t.Helper()
	env, err := protocol.NewEnvelope("", protocol.TypeRPC, protocol.RPC{
		RunID: "test-run", Tool: "exec_command", Args: map[string]any{},
		TransientSecrets: []protocol.TransientSecret{{EnvName: "API_KEY", SecretName: "test-key", Kind: "file", Value: value}},
	})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := encodeMind(*env)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}
