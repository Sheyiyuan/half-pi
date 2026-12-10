package handgrpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
)

func TestTLSArtifactDownload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	data := bytes.Repeat([]byte{0x81}, MaxArtifactDownloadChunkBytes+17)
	want := testDownloadHeader(data)
	request := ArtifactDownloadRequest{Ticket: "ticket", ArtifactID: want.ArtifactID}
	conn := startTestArtifactServer(t, WithArtifactDownload(testUploadAuth, func(_ context.Context, id ArtifactTransferIdentity, got ArtifactDownloadRequest) (ArtifactDownloadHeader, io.ReadCloser, error) {
		if id != (ArtifactTransferIdentity{HandID: "node", SessionID: "session-1"}) || got != request {
			return ArtifactDownloadHeader{}, nil, status.Error(codes.InvalidArgument, "incorrect download admission")
		}
		return want, io.NopCloser(bytes.NewReader(data)), nil
	}))
	client, err := registerClient(ctx, conn, testUploadCredentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var got bytes.Buffer
	header, err := client.DownloadArtifact(ctx, request, want.TotalBytes, &got)
	if err != nil || header != want || !bytes.Equal(data, got.Bytes()) {
		t.Fatalf("download = %+v, %d bytes, %v", header, got.Len(), err)
	}
	got.Reset()
	if _, err := client.DownloadArtifact(ctx, request, want.TotalBytes-1, &got); status.Code(err) != codes.ResourceExhausted || got.Len() != 0 {
		t.Fatalf("over limit = %v with %d bytes written", err, got.Len())
	}
}

func TestArtifactDownloadAuthenticationAndCommit(t *testing.T) {
	for _, test := range []struct {
		name         string
		token        string
		key          string
		ticket       string
		source       string
		reconnected  bool
		want         codes.Code
		wantAdmitted bool
	}{
		{name: "wrong token", token: "wrong", key: "app", ticket: "ticket", want: codes.Unauthenticated},
		{name: "wrong application key", token: "token", key: "wrong", ticket: "ticket", want: codes.Unauthenticated},
		{name: "missing ticket", token: "token", key: "app", want: codes.InvalidArgument},
		{name: "invalid ticket", token: "token", key: "app", ticket: "wrong", want: codes.PermissionDenied, wantAdmitted: true},
		{name: "source too small", token: "token", key: "app", ticket: "ticket", source: "", want: codes.DataLoss, wantAdmitted: true},
		{name: "source too big", token: "token", key: "app", ticket: "ticket", source: "ab", want: codes.DataLoss, wantAdmitted: true},
		{name: "source digest mismatch", token: "token", key: "app", ticket: "ticket", source: "b", want: codes.DataLoss, wantAdmitted: true},
		{name: "control connection changed", token: "token", key: "app", ticket: "ticket", source: "a", reconnected: true, want: codes.Unauthenticated, wantAdmitted: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var authentications atomic.Int32
			var admitted atomic.Bool
			conn := startTestArtifactServer(t, WithArtifactDownload(
				func(ctx context.Context, cred Credentials) (ArtifactTransferIdentity, error) {
					identity, err := testUploadAuth(ctx, cred)
					if authentications.Add(1) > 1 && test.reconnected {
						identity.SessionID = "replacement"
					}
					return identity, err
				},
				func(_ context.Context, _ ArtifactTransferIdentity, req ArtifactDownloadRequest) (ArtifactDownloadHeader, io.ReadCloser, error) {
					admitted.Store(true)
					if req.Ticket != "ticket" {
						return ArtifactDownloadHeader{}, nil, status.Error(codes.PermissionDenied, "invalid download ticket")
					}
					return testDownloadHeader([]byte("a")), io.NopCloser(strings.NewReader(test.source)), nil
				},
			))
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			stream, err := wire.NewHandGatewayClient(conn).DownloadArtifact(ctx, &wire.ArtifactDownloadRequest{
				HandLabel: "node", Token: test.token, ApplicationKey: test.key, Ticket: test.ticket, ArtifactId: "art_test",
			})
			if err != nil {
				t.Fatal(err)
			}
			for {
				frame, err := stream.Recv()
				if err != nil {
					if status.Code(err) != test.want || admitted.Load() != test.wantAdmitted {
						t.Fatalf("download returned %v, admitted = %t", err, admitted.Load())
					}
					break
				}
				if frame.GetCommit() != nil {
					t.Fatal("invalid download emitted a commit")
				}
			}
		})
	}
}

func TestArtifactDownloadRejectsInvalidDataFrames(t *testing.T) {
	header := testDownloadHeader([]byte("a"))
	data := func(value string) *wire.ArtifactDownloadChunk {
		return &wire.ArtifactDownloadChunk{Part: &wire.ArtifactDownloadChunk_Data{Data: []byte(value)}}
	}
	commit := func(size int64, digest string) *wire.ArtifactDownloadChunk {
		return &wire.ArtifactDownloadChunk{Part: &wire.ArtifactDownloadChunk_Commit{Commit: &wire.ArtifactDownloadCommit{
			TotalBytes: size, Sha256: digest,
		}}}
	}
	valid := commit(header.TotalBytes, header.SHA256)
	for _, test := range []struct {
		name   string
		frames []*wire.ArtifactDownloadChunk
		want   codes.Code
	}{
		{"valid", []*wire.ArtifactDownloadChunk{data("a"), valid}, codes.OK},
		{"empty frame", []*wire.ArtifactDownloadChunk{data("")}, codes.DataLoss},
		{"larger than declared", []*wire.ArtifactDownloadChunk{data("ab")}, codes.DataLoss},
		{"wrong bytes", []*wire.ArtifactDownloadChunk{data("b"), valid}, codes.DataLoss},
		{"wrong commit digest", []*wire.ArtifactDownloadChunk{data("a"), commit(1, strings.Repeat("0", 64))}, codes.DataLoss},
		{"wrong commit size", []*wire.ArtifactDownloadChunk{data("a"), commit(0, header.SHA256)}, codes.DataLoss},
		{"missing commit", []*wire.ArtifactDownloadChunk{data("a")}, codes.DataLoss},
		{"trailing frame", []*wire.ArtifactDownloadChunk{data("a"), valid, data("b")}, codes.DataLoss},
		{"repeated header", []*wire.ArtifactDownloadChunk{{Part: &wire.ArtifactDownloadChunk_Header{Header: &wire.ArtifactDownloadHeader{}}}}, codes.DataLoss},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := &testDownloadStream{frames: test.frames}
			if err := receiveArtifactDownloadData(stream, header, io.Discard); status.Code(err) != test.want {
				t.Fatalf("received %v, want %v", err, test.want)
			}
		})
	}
	t.Run("oversized data frame", func(t *testing.T) {
		content := strings.Repeat("x", MaxArtifactDownloadChunkBytes+1)
		stream := &testDownloadStream{frames: []*wire.ArtifactDownloadChunk{data(content)}}
		if err := receiveArtifactDownloadData(stream, testDownloadHeader([]byte(content)), io.Discard); status.Code(err) != codes.DataLoss {
			t.Fatalf("received %v, want data loss", err)
		}
	})
}

func testDownloadHeader(data []byte) ArtifactDownloadHeader {
	sum := sha256.Sum256(data)
	return ArtifactDownloadHeader{
		ArtifactID: "art_test", Filename: "结果.csv", MediaType: "text/csv",
		TotalBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
	}
}

type testDownloadStream struct {
	grpc.ClientStream
	frames []*wire.ArtifactDownloadChunk
}

func (s *testDownloadStream) Recv() (*wire.ArtifactDownloadChunk, error) {
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	frame := s.frames[0]
	s.frames = s.frames[1:]
	return frame, nil
}

func TestArtifactDownloadCancellationClosesSource(t *testing.T) {
	ready, closed := make(chan struct{}), make(chan struct{})
	conn := startTestArtifactServer(t, WithArtifactDownload(testUploadAuth, func(ctx context.Context, _ ArtifactTransferIdentity, _ ArtifactDownloadRequest) (ArtifactDownloadHeader, io.ReadCloser, error) {
		return testDownloadHeader([]byte("a")), &cancelledDownloadSource{ctx: ctx, ready: ready, closed: closed}, nil
	}))
	ctx, timeout := context.WithTimeout(t.Context(), 8*time.Second)
	defer timeout()
	downloadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := wire.NewHandGatewayClient(conn).DownloadArtifact(downloadCtx, &wire.ArtifactDownloadRequest{
		HandLabel: "node", Token: "token", ApplicationKey: "app", Ticket: "ticket", ArtifactId: "art_test",
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	for {
		frame, err := stream.Recv()
		if err != nil {
			if status.Code(err) != codes.Canceled {
				t.Fatalf("canceled download = %v", err)
			}
			break
		}
		if frame.GetCommit() != nil {
			t.Fatal("canceled download emitted a commit")
		}
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

type cancelledDownloadSource struct {
	ctx    context.Context
	ready  chan<- struct{}
	closed chan<- struct{}
}

func (s *cancelledDownloadSource) Read([]byte) (int, error) {
	close(s.ready)
	<-s.ctx.Done()
	return 0, fmt.Errorf("stopped reading: %w", s.ctx.Err())
}

func (s *cancelledDownloadSource) Close() error {
	close(s.closed)
	return nil
}
