package hand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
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

type artifactDownloadTestConnection struct {
	Connection
	download func(context.Context, handgrpc.ArtifactDownloadRequest, int64, io.Writer) (handgrpc.ArtifactDownloadHeader, error)
}

func (c artifactDownloadTestConnection) DownloadArtifact(ctx context.Context, request handgrpc.ArtifactDownloadRequest, limit int64, dst io.Writer) (handgrpc.ArtifactDownloadHeader, error) {
	return c.download(ctx, request, limit, dst)
}

func (c artifactDownloadTestConnection) LocalID() string { return "artifact-hand" }

func testArtifactFetchRPC(t *testing.T, label, run, path, ticket, artifactID string) protocol.RPC {
	t.Helper()
	call := testRPC(run, "fetch_artifact", map[string]any{"artifact_id": artifactID, "path": path}, 15*time.Second)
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

func TestHandArtifactFetcherHonorsBothLimits(t *testing.T) {
	for _, limits := range []struct{ hand, ticket int64 }{{20, 4}, {4, 20}} {
		work := t.TempDir()
		conn := artifactDownloadTestConnection{download: func(_ context.Context, request handgrpc.ArtifactDownloadRequest, limit int64, dst io.Writer) (handgrpc.ArtifactDownloadHeader, error) {
			if limit != 4 || request.ArtifactID != "art_file" || request.Ticket != "test-ticket" {
				t.Fatalf("unexpected request %+v, limit %d", request, limit)
			}
			_, err := io.WriteString(dst, "12345")
			return handgrpc.ArtifactDownloadHeader{}, err
		}}
		node := New(conn, &config.Config{Hand: config.HandConfig{WorkDir: work, Limits: config.LimitsConfig{MaxArtifactBytes: limits.hand}}})
		fetch := node.artifactFetcher(artifactTransfer{Ticket: "test-ticket", MaxBytes: limits.ticket})
		if _, err := fetch(t.Context(), tools.FetchArtifactRequest{ArtifactID: "art_file", Path: "attachment.csv"}); err == nil {
			t.Fatal("oversized attachment was accepted")
		}
		if entries, err := os.ReadDir(work); err != nil || len(entries) != 0 {
			t.Fatalf("oversized attachment left workspace entries %v, err = %v", entries, err)
		}
	}
}

func TestHandFetchArtifactChecksApprovalBeforeDownload(t *testing.T) {
	work := t.TempDir()
	const content = "dataset\n"
	calls := 0
	conn := artifactDownloadTestConnection{download: func(_ context.Context, request handgrpc.ArtifactDownloadRequest, _ int64, dst io.Writer) (handgrpc.ArtifactDownloadHeader, error) {
		calls++
		_, err := io.WriteString(dst, content)
		return handgrpc.ArtifactDownloadHeader{
			ArtifactID: request.ArtifactID, Filename: "dataset.csv", MediaType: "text/csv", TotalBytes: int64(len(content)),
			SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content))),
		}, err
	}}
	node := New(conn, &config.Config{Hand: config.HandConfig{WorkDir: work}})
	var messages []any
	node.send = func(_ string, message any) error {
		messages = append(messages, message)
		return nil
	}
	send := func(rpc protocol.RPC) {
		t.Helper()
		env, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
		if err != nil {
			t.Fatal(err)
		}
		node.handleRPC(t.Context(), *env)
	}
	rejected := testArtifactFetchRPC(t, conn.LocalID(), "invalid-run", "dataset.csv", "private-ticket", "art_file")
	rejected.Args["path"] = "unapproved.csv"
	send(rejected)
	if len(messages) != 1 || calls != 0 {
		t.Fatalf("unapproved call sent %d responses and started %d downloads", len(messages), calls)
	}
	if reject, ok := messages[0].(protocol.RPCRejected); !ok || reject.Code != protocol.RejectApprovalDigestMismatch || strings.Contains(reject.Reason, "private-ticket") {
		t.Fatalf("unexpected rejection: %+v", messages[0])
	}
	messages = nil
	send(testArtifactFetchRPC(t, conn.LocalID(), "valid-run", "dataset.csv", "private-ticket", "art_file"))
	if len(messages) != 2 || calls != 1 {
		t.Fatalf("approved call sent %d responses and started %d downloads", len(messages), calls)
	}
	if result, ok := messages[1].(protocol.RPCResult); !ok || !result.Success || strings.Contains(result.Output, "private-ticket") {
		t.Fatalf("unexpected fetch result: %+v", messages[1])
	}
	stored, err := os.ReadFile(filepath.Join(work, "dataset.csv"))
	if err != nil || string(stored) != content {
		t.Fatalf("workspace file = %q, err = %v", stored, err)
	}
}

func TestHandFetchArtifactRPC(t *testing.T) {
	work := t.TempDir()
	data := bytes.Repeat([]byte("A"), 2*handgrpc.MaxArtifactDownloadChunkBytes+17)
	const label = "artifact-hand"
	const artifactID = "art_stream"
	control := hub.New()
	messages := make(chan protocol.Envelope, 8)
	requests := make(chan handgrpc.ArtifactDownloadRequest, 8)
	control.OnMessage(func(_ *hub.Peer, env protocol.Envelope) { messages <- env })
	conn := testHandDialer(t, control, handgrpc.WithArtifactDownload(
		func(_ context.Context, cred handgrpc.Credentials) (handgrpc.ArtifactTransferIdentity, error) {
			peer := control.PeerByType(hub.PeerHand, label)
			if peer == nil || cred.Label != label || cred.Token != testToken || cred.ApplicationKey != testApplicationKey {
				return handgrpc.ArtifactTransferIdentity{}, errors.New("invalid Hand")
			}
			return handgrpc.ArtifactTransferIdentity{HandID: label, SessionID: peer.SessionID()}, nil
		},
		func(ctx context.Context, _ handgrpc.ArtifactTransferIdentity, request handgrpc.ArtifactDownloadRequest) (handgrpc.ArtifactDownloadHeader, io.ReadCloser, error) {
			requests <- request
			digest := fmt.Sprintf("%x", sha256.Sum256(data))
			switch request.Ticket {
			case "cancel-ticket":
				<-ctx.Done()
				return handgrpc.ArtifactDownloadHeader{}, nil, ctx.Err()
			case "corrupt-ticket":
				digest = fmt.Sprintf("%x", sha256.Sum256(nil))
			}
			return handgrpc.ArtifactDownloadHeader{
				ArtifactID: request.ArtifactID, Filename: "uploaded.bin", MediaType: "application/octet-stream", TotalBytes: int64(len(data)), SHA256: digest,
			}, io.NopCloser(bytes.NewReader(data)), nil
		},
	))(label)
	node := New(conn, &config.Config{Hand: config.HandConfig{WorkDir: work}})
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
		case env := <-messages:
			if env.Type != typ {
				t.Fatalf("message = %s, want %s", env.Type, typ)
			}
			return env
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out awaiting %s", typ)
			return protocol.Envelope{}
		}
	}
	for _, tc := range []struct {
		ticket  string
		success bool
	}{{"valid-ticket", true}, {"corrupt-ticket", false}, {"cancel-ticket", false}} {
		path := tc.ticket + ".bin"
		send(protocol.TypeRPC, testArtifactFetchRPC(t, label, tc.ticket, path, tc.ticket, artifactID))
		read(protocol.TypeRPCAccepted)
		select {
		case request := <-requests:
			if request.ArtifactID != artifactID || request.Ticket != tc.ticket {
				t.Fatalf("unexpected download request: %+v", request)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("download did not reach authenticated handler")
		}
		if tc.ticket == "cancel-ticket" {
			send(protocol.TypeRPCCancel, protocol.RPCCancel{RunID: tc.ticket})
			env := read(protocol.TypeRPCCancelResult)
			result, err := protocol.DecodePayload[protocol.RPCCancelResult](&env)
			if err != nil || result.Status != protocol.CancelCancelled {
				t.Fatalf("cancellation response = %+v, err = %v", result, err)
			}
		} else {
			env := read(protocol.TypeRPCResult)
			result, err := protocol.DecodePayload[protocol.RPCResult](&env)
			if err != nil || result.Success != tc.success || len(result.Blocks) != 0 || strings.Contains(string(env.Payload), `"ticket":`) {
				t.Fatalf("fetch response = %+v, err = %v", result, err)
			}
		}
		stored, err := os.ReadFile(filepath.Join(work, path))
		if tc.success && (err != nil || !bytes.Equal(data, stored)) || !tc.success && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("workspace file %s has %d bytes, err = %v", path, len(stored), err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := os.ReadDir(work)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 1 && entries[0].Name() == "valid-ticket.bin" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("workspace retains unexpected entries: %v", entries)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
