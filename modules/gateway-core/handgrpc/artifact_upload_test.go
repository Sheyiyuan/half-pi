package handgrpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
)

var testUploadCredentials = Credentials{Label: "node", Token: "token", ApplicationKey: "app"}

func TestTLSArtifactUpload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	header := ArtifactUploadHeader{Ticket: "ticket", Filename: "结果.csv", DeclaredSize: MaxArtifactUploadChunkBytes + 17}
	data := bytes.Repeat([]byte{0x82}, int(header.DeclaredSize))
	admitted := make(chan *testUploadSink, 1)
	conn := startTestArtifactServer(t, WithArtifactUpload(testUploadAuth, func(_ context.Context, identity ArtifactUploadIdentity, got ArtifactUploadHeader) (ArtifactUploadSink, error) {
		if identity != (ArtifactUploadIdentity{HandID: "node", SessionID: "session-1"}) || got != header {
			return nil, status.Error(codes.Internal, "unexpected artifact admission")
		}
		sink := &testUploadSink{max: header.DeclaredSize, closed: make(chan struct{})}
		admitted <- sink
		return sink, nil
	}))
	client, err := registerClient(ctx, conn, testUploadCredentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	result, err := client.UploadArtifact(ctx, header, bytes.NewReader(data))
	sum := sha256.Sum256(data)
	want := ArtifactUploadResult{
		ArtifactID: "art_test", SizeBytes: header.DeclaredSize, SHA256: hex.EncodeToString(sum[:]), MediaType: "text/csv",
	}
	if result != want || err != nil {
		t.Fatalf("upload = %#v, %v, want %#v", result, err, want)
	}
	sink := <-admitted
	<-sink.closed
	if !sink.committed || !bytes.Equal(sink.Bytes(), data) || sink.writes != 2 {
		t.Fatalf("commit=%t, stored bytes=%d, writes=%d", sink.committed, sink.Len(), sink.writes)
	}
}

func TestArtifactUploadRejectsInvalidFramesAndAuthentication(t *testing.T) {
	sum := sha256.Sum256([]byte("x"))
	header := func(size int64) *wire.ArtifactUploadChunk {
		return &wire.ArtifactUploadChunk{
			Part: &wire.ArtifactUploadChunk_Header{Header: &wire.ArtifactUploadHeader{
				HandLabel: "node", Token: "token", ApplicationKey: "app", Ticket: "ticket",
				Filename: "report.csv", DeclaredSize: size,
			}},
		}
	}
	data := func(value string) *wire.ArtifactUploadChunk {
		return &wire.ArtifactUploadChunk{Part: &wire.ArtifactUploadChunk_Data{Data: []byte(value)}}
	}
	commit := func(size int64, digest string) *wire.ArtifactUploadChunk {
		return &wire.ArtifactUploadChunk{Part: &wire.ArtifactUploadChunk_Commit{Commit: &wire.ArtifactUploadCommit{
			TotalBytes: size, Sha256: digest,
		}}}
	}
	wrongToken, wrongKey, wrongHand, wrongTicket := header(1), header(1), header(1), header(1)
	wrongToken.GetHeader().Token = "wrong"
	wrongKey.GetHeader().ApplicationKey = "wrong"
	wrongHand.GetHeader().HandLabel = "other"
	wrongTicket.GetHeader().Ticket = "other"
	tests := []struct {
		name     string
		frames   []*wire.ArtifactUploadChunk
		want     codes.Code
		admitted bool
		writes   int
	}{
		{name: "missing header", want: codes.InvalidArgument},
		{name: "data first", frames: []*wire.ArtifactUploadChunk{data("x")}, want: codes.InvalidArgument},
		{name: "negative declared size", frames: []*wire.ArtifactUploadChunk{header(-1)}, want: codes.InvalidArgument},
		{name: "wrong token", frames: []*wire.ArtifactUploadChunk{wrongToken}, want: codes.Unauthenticated},
		{name: "wrong key", frames: []*wire.ArtifactUploadChunk{wrongKey}, want: codes.Unauthenticated},
		{name: "wrong hand", frames: []*wire.ArtifactUploadChunk{wrongHand}, want: codes.Unauthenticated},
		{name: "wrong ticket", frames: []*wire.ArtifactUploadChunk{wrongTicket}, want: codes.PermissionDenied},
		{name: "declared size exceeds ticket limit", frames: []*wire.ArtifactUploadChunk{header(MaxArtifactUploadChunkBytes + 2)}, want: codes.ResourceExhausted, admitted: true},
		{name: "oversized frame", frames: []*wire.ArtifactUploadChunk{header(MaxArtifactUploadChunkBytes + 1), data(strings.Repeat("x", MaxArtifactUploadChunkBytes+1))}, want: codes.ResourceExhausted, admitted: true},
		{name: "cumulative size exceeds declaration", frames: []*wire.ArtifactUploadChunk{header(1), data("x"), data("y")}, want: codes.ResourceExhausted, admitted: true, writes: 1},
		{name: "repeated header", frames: []*wire.ArtifactUploadChunk{header(1), header(1)}, want: codes.InvalidArgument, admitted: true},
		{name: "empty data frame", frames: []*wire.ArtifactUploadChunk{header(1), data("")}, want: codes.InvalidArgument, admitted: true},
		{name: "missing commit", frames: []*wire.ArtifactUploadChunk{header(1), data("x")}, want: codes.InvalidArgument, admitted: true, writes: 1},
		{name: "wrong digest", frames: []*wire.ArtifactUploadChunk{header(1), data("x"), commit(1, strings.Repeat("0", 64))}, want: codes.InvalidArgument, admitted: true, writes: 1},
		{name: "wrong commit size", frames: []*wire.ArtifactUploadChunk{header(1), data("x"), commit(2, hex.EncodeToString(sum[:]))}, want: codes.InvalidArgument, admitted: true, writes: 1},
		{name: "trailing frame", frames: []*wire.ArtifactUploadChunk{header(1), data("x"), commit(1, hex.EncodeToString(sum[:])), data("y")}, want: codes.InvalidArgument, admitted: true, writes: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sink := &testUploadSink{max: MaxArtifactUploadChunkBytes + 1, closed: make(chan struct{})}
			conn := startTestArtifactServer(t, WithArtifactUpload(testUploadAuth, func(_ context.Context, _ ArtifactUploadIdentity, header ArtifactUploadHeader) (ArtifactUploadSink, error) {
				if header.Ticket != "ticket" {
					return nil, status.Error(codes.PermissionDenied, "invalid ticket")
				}
				return sink, nil
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			stream, err := wire.NewHandGatewayClient(conn).UploadArtifact(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, frame := range tt.frames {
				if err := stream.Send(frame); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := stream.CloseAndRecv(); status.Code(err) != tt.want {
				t.Fatalf("status = %v, want %v", err, tt.want)
			}
			select {
			case <-sink.closed:
				if !tt.admitted || sink.committed || sink.writes != tt.writes {
					t.Fatalf("unexpected sink state: committed=%t, writes=%d", sink.committed, sink.writes)
				}
			default:
				if tt.admitted {
					t.Fatal("sink was not closed")
				}
			}
		})
	}
}

func TestArtifactUploadRejectsChangedControlSession(t *testing.T) {
	var checks atomic.Int32
	sink := &testUploadSink{max: 1, closed: make(chan struct{})}
	conn := startTestArtifactServer(t, WithArtifactUpload(
		func(ctx context.Context, cred Credentials) (ArtifactUploadIdentity, error) {
			id, err := testUploadAuth(ctx, cred)
			if checks.Add(1) > 1 {
				id.SessionID = "new-session"
			}
			return id, err
		},
		func(context.Context, ArtifactUploadIdentity, ArtifactUploadHeader) (ArtifactUploadSink, error) {
			return sink, nil
		},
	))
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	client, err := registerClient(ctx, conn, testUploadCredentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	header := ArtifactUploadHeader{Ticket: "ticket", Filename: "empty.csv"}
	if _, err := client.UploadArtifact(ctx, header, strings.NewReader("")); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("upload after reconnect = %v", err)
	}
	<-sink.closed
	if sink.committed {
		t.Fatal("replaced control session committed upload")
	}
}

func TestArtifactUploadCancellationClosesSink(t *testing.T) {
	admitted := make(chan struct{})
	sink := &testUploadSink{max: 2, closed: make(chan struct{})}
	conn := startTestArtifactServer(t, WithArtifactUpload(testUploadAuth, func(context.Context, ArtifactUploadIdentity, ArtifactUploadHeader) (ArtifactUploadSink, error) {
		close(admitted)
		return sink, nil
	}))
	ctx, timeout := context.WithTimeout(t.Context(), 8*time.Second)
	defer timeout()
	uploadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := wire.NewHandGatewayClient(conn).UploadArtifact(uploadCtx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&wire.ArtifactUploadChunk{Part: &wire.ArtifactUploadChunk_Header{Header: &wire.ArtifactUploadHeader{
		HandLabel: "node", Token: "token", ApplicationKey: "app", Ticket: "ticket", Filename: "a.csv", DeclaredSize: 2,
	}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-admitted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	if _, err := stream.CloseAndRecv(); status.Code(err) != codes.Canceled {
		t.Fatalf("cancelled upload = %v", err)
	}
	select {
	case <-sink.closed:
		if sink.committed {
			t.Fatal("cancelled upload committed")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func testUploadAttach(_ context.Context, cred Credentials, stream Stream) error {
	if cred != testUploadCredentials {
		return status.Error(codes.Unauthenticated, "invalid credentials")
	}
	if err := stream.Ready("session-1"); err != nil {
		return err
	}
	_, err := stream.Read()
	return err
}

func testUploadAuth(_ context.Context, cred Credentials) (ArtifactUploadIdentity, error) {
	if cred != testUploadCredentials {
		return ArtifactUploadIdentity{}, errors.New("invalid credentials")
	}
	return ArtifactUploadIdentity{HandID: "node", SessionID: "session-1"}, nil
}

func startTestArtifactServer(t *testing.T, options ...ServerOption) *grpc.ClientConn {
	t.Helper()
	serverTLS, clientTLS := testTLSConfigs(t)
	listener := bufconn.Listen(1 << 20)
	server := NewServer(serverTLS, testUploadAttach, options...)
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-stopped; err != nil {
			t.Errorf("gRPC server: %v", err)
		}
	})
	dial := func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }
	conn, err := grpc.NewClient("passthrough:///mind.test", grpc.WithContextDialer(dial),
		grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

type testUploadSink struct {
	bytes.Buffer
	max       int64
	writes    int
	committed bool
	closed    chan struct{}
}

func (s *testUploadSink) MaxBytes() int64 { return s.max }

func (s *testUploadSink) Write(data []byte) (int, error) {
	s.writes++
	return s.Buffer.Write(data)
}

func (s *testUploadSink) Commit(_ context.Context, commit ArtifactUploadCommit) (ArtifactUploadResult, error) {
	s.committed = true
	return ArtifactUploadResult{
		ArtifactID: "art_test", SizeBytes: commit.TotalBytes, SHA256: commit.SHA256, MediaType: "text/csv",
	}, nil
}

func (s *testUploadSink) Close() error {
	close(s.closed)
	return nil
}
