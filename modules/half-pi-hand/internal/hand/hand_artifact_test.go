package hand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-hand/internal/config"
)

type artifactTestConnection struct {
	Connection
	upload func(context.Context, handgrpc.ArtifactUploadHeader, io.Reader) (handgrpc.ArtifactUploadResult, error)
}

func (c artifactTestConnection) UploadArtifact(ctx context.Context, header handgrpc.ArtifactUploadHeader, src io.Reader) (handgrpc.ArtifactUploadResult, error) {
	return c.upload(ctx, header, src)
}

func TestHandArtifactTransferIsOnlyAcceptedForForegroundArtifactTools(t *testing.T) {
	valid := map[string]any{"ticket": "secret-ticket", "max_bytes": 123}
	for _, tc := range []struct {
		name       string
		tool       string
		args       map[string]any
		background *protocol.RPCBackgroundOptions
	}{
		{name: "missing", tool: "publish_file", args: map[string]any{}},
		{name: "missing download ticket", tool: "fetch_artifact", args: map[string]any{}},
		{name: "other tool", tool: "read_file", args: map[string]any{artifactTransferArg: valid}},
		{name: "background", tool: "publish_file", args: map[string]any{artifactTransferArg: valid}, background: &protocol.RPCBackgroundOptions{}},
		{name: "background download", tool: "fetch_artifact", args: map[string]any{artifactTransferArg: valid}, background: &protocol.RPCBackgroundOptions{}},
		{name: "missing byte limit", tool: "publish_file", args: map[string]any{artifactTransferArg: map[string]any{"ticket": "secret-ticket"}}},
		{name: "unexpected field", tool: "publish_file", args: map[string]any{artifactTransferArg: map[string]any{"ticket": "secret-ticket", "max_bytes": 123, "secret-ticket": 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := protocol.RPC{Tool: tc.tool, Args: tc.args, Background: tc.background}
			if got, err := takeArtifactTransfer(&call); got != nil || err == nil || strings.Contains(err.Error(), "secret-ticket") {
				t.Fatalf("transfer accepted or secret leaked, error = %v", err)
			}
		})
	}
	for _, tool := range []string{"publish_file", "fetch_artifact"} {
		call := protocol.RPC{Tool: tool, Args: map[string]any{"path": "report.csv", artifactTransferArg: valid}}
		got, err := takeArtifactTransfer(&call)
		if err != nil || *got != (artifactTransfer{Ticket: "secret-ticket", MaxBytes: 123}) || len(call.Args) != 1 || call.Args["path"] != "report.csv" {
			t.Fatalf("unexpected extraction, tool args = %v, err = %v", call.Args, err)
		}
	}
}

func TestHandArtifactPublisherGuardsWorkspaceAndLimits(t *testing.T) {
	root := filepath.Join(t.TempDir(), "work")
	outside := root + "-outside"
	for _, dir := range []string{root, outside, filepath.Join(root, "sub"), filepath.Join(root, ".ssh")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(root, "sub", "data.csv"), filepath.Join(outside, "data.csv"), filepath.Join(root, ".env"), filepath.Join(root, ".ssh", "config")} {
		if err := os.WriteFile(path, []byte("row\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	conn := artifactTestConnection{upload: func(_ context.Context, header handgrpc.ArtifactUploadHeader, src io.Reader) (handgrpc.ArtifactUploadResult, error) {
		calls++
		data, err := io.ReadAll(src)
		if err != nil || string(data) != "row\n" || header.DeclaredSize != 4 || header.Ticket != "ticket" {
			t.Fatalf("data = %q, header = %+v, err = %v", data, header, err)
		}
		return handgrpc.ArtifactUploadResult{ArtifactID: "art_file", MediaType: "text/csv", SizeBytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
	}}
	node := New(conn, &config.Config{Hand: config.HandConfig{WorkDir: root, Limits: config.LimitsConfig{MaxArtifactBytes: 10}}})
	valid := artifactTransfer{Ticket: "ticket", MaxBytes: 10}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"absolute sibling", filepath.Join(outside, "data.csv")},
		{"path traversal", filepath.Join("..", filepath.Base(outside), "data.csv")},
		{"work directory", root},
		{"subdirectory", "sub"},
		{"missing", "missing.csv"},
		{"credentials directory", filepath.Join(".ssh", "config")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := node.artifactPublisher(valid)(t.Context(), tools.PublishFileRequest{Path: tc.path}); err == nil {
				t.Fatalf("unexpectedly opened %q", tc.path)
			}
		})
	}
	request := tools.PublishFileRequest{Path: filepath.Join("sub", "data.csv"), DisplayName: "结果.csv"}
	if _, err := node.artifactPublisher(artifactTransfer{Ticket: "ticket", MaxBytes: 3})(t.Context(), request); err == nil {
		t.Fatal("ticket limit did not reject")
	}
	limited := New(conn, &config.Config{Hand: config.HandConfig{WorkDir: root, Limits: config.LimitsConfig{MaxArtifactBytes: 3}}})
	if _, err := limited.artifactPublisher(valid)(t.Context(), request); err == nil {
		t.Fatal("local limit did not reject")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := node.artifactPublisher(valid)(ctx, request); err != context.Canceled {
		t.Fatalf("cancelled publisher = %v", err)
	}
	if calls != 0 {
		t.Fatalf("invalid sources attempted %d uploads", calls)
	}
	result, err := node.artifactPublisher(valid)(t.Context(), request)
	if err != nil || result.Filename != request.DisplayName || calls != 1 {
		t.Fatalf("result = %+v, err = %v, calls = %d", result, err, calls)
	}

	t.Run("symlinks", func(t *testing.T) {
		for _, link := range []struct {
			name   string
			target string
		}{
			{"outside.csv", filepath.Join(outside, "data.csv")},
			{"alias.csv", filepath.Join(root, "sub", "data.csv")},
			{"report.csv", filepath.Join(root, ".env")},
			{"credentials.csv", filepath.Join(root, ".ssh", "config")},
		} {
			if err := os.Symlink(link.target, filepath.Join(root, link.name)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		}
		for _, path := range []string{"outside.csv", "report.csv", "credentials.csv"} {
			if _, err := node.artifactPublisher(valid)(t.Context(), tools.PublishFileRequest{Path: path}); err == nil {
				t.Fatalf("unexpectedly published %s", path)
			}
		}
		if calls != 1 {
			t.Fatalf("invalid symlinks attempted %d uploads", calls-1)
		}
		result, err := node.artifactPublisher(valid)(t.Context(), tools.PublishFileRequest{Path: filepath.Join(root, "alias.csv")})
		if err != nil || result.Filename != "alias.csv" {
			t.Fatalf("internal symlink result = %+v, err = %v", result, err)
		}
	})
}

type artifactTestSink struct {
	bytes.Buffer
	header    handgrpc.ArtifactUploadHeader
	chunks    []int
	commit    handgrpc.ArtifactUploadCommit
	closed    chan struct{}
	writeGate <-chan struct{}
}

func (s *artifactTestSink) MaxBytes() int64 { return 1 << 20 }

func (s *artifactTestSink) Write(data []byte) (int, error) {
	if s.writeGate != nil {
		<-s.writeGate
	}
	s.chunks = append(s.chunks, len(data))
	return s.Buffer.Write(data)
}

func (s *artifactTestSink) Commit(_ context.Context, commit handgrpc.ArtifactUploadCommit) (handgrpc.ArtifactUploadResult, error) {
	s.commit = commit
	return handgrpc.ArtifactUploadResult{
		ArtifactID: "art_stream", SizeBytes: commit.TotalBytes, SHA256: commit.SHA256, MediaType: "application/octet-stream",
	}, nil
}

func (s *artifactTestSink) Close() error {
	close(s.closed)
	return nil
}

func TestHandArtifactRPCStreamsAndCancels(t *testing.T) {
	root := t.TempDir()
	data := bytes.Repeat([]byte("A"), 2*handgrpc.MaxArtifactUploadChunkBytes+17)
	if err := os.WriteFile(filepath.Join(root, "data.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	const label = "artifact-hand"
	control := hub.New()
	messages := make(chan protocol.Envelope, 8)
	uploads := make(chan *artifactTestSink, 2)
	control.OnMessage(func(_ *hub.Peer, env protocol.Envelope) { messages <- env })
	conn := testHandDialer(t, control, handgrpc.WithArtifactUpload(
		func(_ context.Context, cred handgrpc.Credentials) (handgrpc.ArtifactUploadIdentity, error) {
			peer := control.PeerByType(hub.PeerHand, label)
			if peer == nil || cred.Label != label || cred.Token != testToken || cred.ApplicationKey != testApplicationKey {
				return handgrpc.ArtifactUploadIdentity{}, fmt.Errorf("invalid Hand")
			}
			return handgrpc.ArtifactUploadIdentity{HandID: label, SessionID: peer.SessionID()}, nil
		},
		func(ctx context.Context, _ handgrpc.ArtifactUploadIdentity, header handgrpc.ArtifactUploadHeader) (handgrpc.ArtifactUploadSink, error) {
			sink := &artifactTestSink{header: header, closed: make(chan struct{})}
			if header.Ticket == "cancel-ticket" {
				sink.writeGate = ctx.Done()
			}
			uploads <- sink
			return sink, nil
		},
	))(label)
	node := New(conn, &config.Config{Hand: config.HandConfig{WorkDir: root}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go node.Serve(ctx)

	send := func(typ string, payload any) {
		t.Helper()
		env, err := protocol.NewEnvelope("", typ, payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := control.SendToType(hub.PeerHand, label, *env); err != nil {
			t.Fatal(err)
		}
	}
	read := func(typ string) protocol.Envelope {
		t.Helper()
		select {
		case result := <-messages:
			if result.Type != typ {
				t.Fatalf("message = %s, want %s", result.Type, typ)
			}
			return result
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out awaiting %s", typ)
			return protocol.Envelope{}
		}
	}
	upload := func() *artifactTestSink {
		t.Helper()
		select {
		case sink := <-uploads:
			return sink
		case <-time.After(5 * time.Second):
			t.Fatal("timed out awaiting upload")
			return nil
		}
	}
	closed := func(sink *artifactTestSink) {
		t.Helper()
		select {
		case <-sink.closed:
		case <-time.After(5 * time.Second):
			t.Fatal("upload stream did not close")
		}
	}
	rpc := func(run, ticket string) protocol.RPC {
		t.Helper()
		args := map[string]any{"path": "data.bin", "display_name": "结果.bin"}
		call := testRPC(run, "publish_file", args, 15*time.Second)
		digest, err := protocol.RPCApprovalDigest(call, label)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		call.Approval = &protocol.Approval{
			Approved: true, Source: "explicit_user", OneShot: true, ArgsDigest: digest,
			ApprovedAt: now.Add(-time.Second).UnixMilli(), ExpiresAt: now.Add(time.Minute).UnixMilli(),
		}
		call.Args[artifactTransferArg] = artifactTransfer{Ticket: ticket, MaxBytes: 1 << 20}
		return call
	}

	unapproved := rpc("invalid-approval", "sensitive-ticket")
	unapproved.Args["path"] = "other.bin"
	send(protocol.TypeRPC, unapproved)
	rejectEnv := read(protocol.TypeRPCRejected)
	rejected, err := protocol.DecodePayload[protocol.RPCRejected](&rejectEnv)
	if err != nil || rejected.Code != protocol.RejectApprovalDigestMismatch || strings.Contains(rejected.Reason, "sensitive-ticket") {
		t.Fatalf("reject = %+v, err = %v", rejected, err)
	}

	send(protocol.TypeRPC, rpc("publish-run", "test-ticket"))
	read(protocol.TypeRPCAccepted)
	sink := upload()
	resultEnv := read(protocol.TypeRPCResult)
	result, err := protocol.DecodePayload[protocol.RPCResult](&resultEnv)
	if err != nil || !result.Success || protocol.ValidateRPCResult(result) != nil || len(result.Blocks) != 1 ||
		result.Blocks[0].Kind != protocol.ToolResultBlockArtifact || strings.Contains(string(resultEnv.Payload), "test-ticket") {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	closed(sink)
	wantSHA := fmt.Sprintf("%x", sha256.Sum256(data))
	if sink.header.Ticket != "test-ticket" || sink.header.Filename != "结果.bin" ||
		sink.commit.SHA256 != wantSHA || sink.commit.TotalBytes != int64(len(data)) || !bytes.Equal(data, sink.Bytes()) ||
		len(sink.chunks) != 3 || sink.chunks[0] != handgrpc.MaxArtifactUploadChunkBytes || sink.chunks[1] != handgrpc.MaxArtifactUploadChunkBytes || sink.chunks[2] != 17 {
		t.Fatalf("header = %+v, commit = %+v, chunks = %v", sink.header, sink.commit, sink.chunks)
	}

	send(protocol.TypeRPC, rpc("cancel-publish", "cancel-ticket"))
	read(protocol.TypeRPCAccepted)
	sink = upload()
	send(protocol.TypeRPCCancel, protocol.RPCCancel{RunID: "cancel-publish"})
	cancelEnv := read(protocol.TypeRPCCancelResult)
	cancelled, err := protocol.DecodePayload[protocol.RPCCancelResult](&cancelEnv)
	if err != nil || cancelled.Status != protocol.CancelCancelled {
		t.Fatalf("cancel = %+v, err = %v", cancelled, err)
	}
	closed(sink)
	if sink.commit != (handgrpc.ArtifactUploadCommit{}) {
		t.Fatalf("cancelled stream committed %+v", sink.commit)
	}
}
