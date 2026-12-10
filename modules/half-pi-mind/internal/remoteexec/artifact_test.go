package remoteexec

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func TestArtifactTransferBindsApprovedRunAndCurrentHand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h := hub.New()
	defer h.Close()
	authority := NewAuthority(h, NewRegistry(), nil)
	key := hub.PeerKey{Type: hub.PeerHand, Label: "node"}
	credentials := handgrpc.Credentials{Label: key.Label, Token: strings.Repeat("a", 32), ApplicationKey: strings.Repeat("b", 32)}
	var revoked atomic.Bool
	h.OnHandshake(func(hub.PeerKey) (hub.Authentication, error) {
		if revoked.Load() {
			return hub.Authentication{}, errors.New("revoked")
		}
		return hub.Authentication{Token: credentials.Token, ApplicationKey: credentials.ApplicationKey, PrincipalID: "principal"}, nil
	})
	if _, err := authority.AuthenticateArtifactUpload(ctx, credentials); !errors.Is(err, hub.ErrTransportUnauthenticated) {
		t.Fatalf("offline Hand was authenticated: %v", err)
	}
	connected := make(chan *hub.Peer, 1)
	h.OnConnect(func(peer *hub.Peer) { connected <- peer })
	stopped := make(chan error, 1)
	transportCtx, closeTransport := context.WithCancel(ctx)
	defer closeTransport()
	go func() {
		stopped <- h.ServeTransport(ctx, key, credentials.Token, credentials.ApplicationKey,
			&protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: "node"},
			artifactTestTransport{ctx: transportCtx, close: closeTransport})
	}()
	var peer *hub.Peer
	select {
	case peer = <-connected:
	case err := <-stopped:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	identity, err := authority.AuthenticateArtifactUpload(ctx, credentials)
	if err != nil || identity.HandID != peer.ID || identity.SessionID != peer.SessionID() {
		t.Fatalf("authenticated upload identity = %+v, %v", identity, err)
	}
	bad := credentials
	bad.ApplicationKey = strings.Repeat("c", 32)
	if _, err := authority.AuthenticateArtifactUpload(ctx, bad); !errors.Is(err, hub.ErrTransportUnauthenticated) {
		t.Fatalf("wrong application key was authenticated: %v", err)
	}

	rpc := protocol.RPC{RunID: "run", Tool: "publish_file", Args: map[string]any{"path": "result.csv"}}
	if err := authority.Registry.CreateForPeer(rpc.RunID, "conversation", peer.ID, peer.SessionID(), rpc.Tool, AuditMetadata{}); err != nil {
		t.Fatal(err)
	}
	var stillActive func() bool
	var ticketRevoked bool
	authority.SetArtifactService(func(_ context.Context, run Run, request tools.PublishFileRequest, validate func() bool) (string, int64, func(), error) {
		if run.ID != rpc.RunID || run.SessionID != "conversation" || run.ConnectionID != peer.SessionID() || request.Path != "result.csv" {
			t.Fatalf("unbound upload grant: %+v, %+v", run, request)
		}
		stillActive = validate
		return "fixture-ticket", 50 << 20, func() { ticketRevoked = true }, nil
	}, nil)
	if _, err := authority.PrepareArtifactTransfer(ctx, peer, &rpc); err == nil {
		t.Fatal("unapproved run received a ticket")
	}
	if err := authority.Registry.Transition(rpc.RunID, protocol.RunApproved); err != nil {
		t.Fatal(err)
	}
	revokeTicket, err := authority.PrepareArtifactTransfer(ctx, peer, &rpc)
	if err != nil || stillActive() {
		t.Fatalf("upload admitted before dispatch: %v", err)
	}
	if field, _ := rpc.Args[ArtifactTransferArgument].(map[string]any); field["ticket"] != "fixture-ticket" || field["max_bytes"] != int64(50<<20) {
		t.Fatal("missing trusted transfer field")
	}
	if err := authority.Registry.Transition(rpc.RunID, protocol.RunSent); err != nil {
		t.Fatal(err)
	}
	if !stillActive() {
		t.Fatal("sent run cannot upload")
	}
	revoked.Store(true)
	if _, err := authority.AuthenticateArtifactUpload(ctx, credentials); !errors.Is(err, hub.ErrTransportUnauthenticated) {
		t.Fatalf("revoked Hand was authenticated: %v", err)
	}
	if err := authority.Registry.Transition(rpc.RunID, protocol.RunCancelRequested); err != nil {
		t.Fatal(err)
	}
	if stillActive() {
		t.Fatal("cancelling run can still upload")
	}
	revokeTicket()
	if !ticketRevoked {
		t.Fatal("unused ticket remained valid")
	}

	revoked.Store(false)
	download := protocol.RPC{RunID: "download", Tool: "fetch_artifact", Args: map[string]any{"artifact_id": "art_fixture", "path": "input.csv"}}
	if err := authority.Registry.CreateForPeer(download.RunID, "conversation", peer.ID, peer.SessionID(), download.Tool, AuditMetadata{PrincipalID: "face"}); err != nil {
		t.Fatal(err)
	}
	ticketRevoked = false
	stillActive = nil
	authority.SetArtifactDownloadIssuer(func(_ context.Context, run Run, artifactID string, validate func() bool) (string, int64, func(), error) {
		if run.ID != download.RunID || run.Metadata.PrincipalID != "face" || artifactID != "art_fixture" {
			t.Fatalf("unbound download grant: %+v, %q", run, artifactID)
		}
		stillActive = validate
		return "download-ticket", 100, func() { ticketRevoked = true }, nil
	})
	var faceRevoked bool
	downloadCtx := requestctx.WithAccess(requestctx.WithSource(ctx, "face"), func(context.Context) (requestctx.Access, error) {
		if faceRevoked {
			return requestctx.Access{}, nil
		}
		return requestctx.Access{ConversationID: "conversation", GroupID: "group", PrincipalID: "face", FaceScopes: []protocol.FaceScope{protocol.FaceScopeChat}}, nil
	})
	if _, err := authority.PrepareArtifactTransfer(downloadCtx, peer, &download); err == nil {
		t.Fatal("unapproved run received a download ticket")
	}
	if err := authority.Registry.Transition(download.RunID, protocol.RunApproved); err != nil {
		t.Fatal(err)
	}
	faceRevoked = true
	if _, err := authority.PrepareArtifactTransfer(downloadCtx, peer, &download); err == nil || stillActive != nil {
		t.Fatal("revoked Face obtained a download ticket")
	}
	faceRevoked = false
	revokeDownload, err := authority.PrepareArtifactTransfer(downloadCtx, peer, &download)
	if err != nil || stillActive() {
		t.Fatalf("download admitted before dispatch: %v", err)
	}
	if field, _ := download.Args[ArtifactTransferArgument].(map[string]any); field["ticket"] != "download-ticket" || field["max_bytes"] != int64(100) {
		t.Fatalf("download transfer field = %v", field)
	}
	if err := authority.Registry.Transition(download.RunID, protocol.RunSent); err != nil {
		t.Fatal(err)
	}
	if !stillActive() {
		t.Fatal("sent run cannot download")
	}
	faceRevoked = true
	if stillActive() {
		t.Fatal("revoked Face can still download")
	}
	revokeDownload()
	if !ticketRevoked {
		t.Fatal("download ticket remained valid")
	}
}

type artifactTestTransport struct {
	ctx   context.Context
	close context.CancelFunc
}

func (t artifactTestTransport) Ready(string) error { return nil }

func (t artifactTestTransport) Read() (protocol.Envelope, error) {
	<-t.ctx.Done()
	return protocol.Envelope{}, t.ctx.Err()
}

func (t artifactTestTransport) SendContext(context.Context, protocol.Envelope) error { return nil }
func (t artifactTestTransport) Close() error                                         { t.close(); return nil }

func TestAuthorityAcceptsOnlyCommittedArtifactReceipts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tool      string
		recordRun string
		want      protocol.RunStatus
	}{
		{"verified publication", "publish_file", "run", protocol.RunSucceeded},
		{"foreign run receipt", "publish_file", "another-run", protocol.RunFailed},
		{"receipt from another tool", "read_file", "run", protocol.RunSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewRegistry()
			authority := NewAuthority(hub.New(), registry, nil)
			peer := &hub.Peer{Type: hub.PeerHand, ID: "hand"}
			const runID, conversation = "run", "conversation"
			if err := registry.Create(runID, conversation, peer.ID, tc.tool); err != nil {
				t.Fatal(err)
			}
			for _, transition := range []protocol.RunStatus{protocol.RunApproved, protocol.RunSent} {
				if err := registry.Transition(runID, transition); err != nil {
					t.Fatal(err)
				}
			}
			if err := registry.ApplyAccepted(peer.ID, protocol.RPCAccepted{RunID: runID, StartedAt: time.Now().UnixMilli()}); err != nil {
				t.Fatal(err)
			}
			digest := strings.Repeat("a", 64)
			authority.SetArtifactService(nil, func(context.Context, string) (protocol.ArtifactRef, error) {
				return protocol.ArtifactRef{
					ConversationID: conversation, RunID: tc.recordRun, HandID: peer.ID,
					SHA256: digest, SizeBytes: 32, Filename: "committed.txt", MediaType: "text/plain",
				}, nil
			})
			receipt, err := json.Marshal(protocol.ArtifactPublication{
				ArtifactID: "art_fixture", Filename: "claimed.png", MediaType: "image/png", SizeBytes: 32, SHA256: digest,
			})
			if err != nil {
				t.Fatal(err)
			}
			event, err := protocol.NewEnvelope("", protocol.TypeRPCResult, protocol.RPCResult{
				RunID: runID, Success: true, Output: "claimed preview",
				Blocks: []protocol.ToolResultBlock{{
					Kind: protocol.ToolResultBlockArtifact, Content: string(receipt), Bytes: len(receipt),
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			authority.HandleHandMessage(peer, *event)
			run, _ := registry.Snapshot(runID)
			if run.Status != tc.want || run.Result == nil {
				t.Fatalf("run status = %s, result = %+v", run.Status, run.Result)
			}
			if tc.name == "verified publication" {
				if len(run.Result.Blocks) != 1 || !strings.Contains(run.Result.Blocks[0].Content, "committed.txt") ||
					!strings.Contains(run.Result.Output, "committed.txt") || strings.Contains(run.Result.Output, "claimed") {
					t.Fatalf("result used Hand metadata: %+v", run.Result)
				}
			} else if len(run.Result.Blocks) != 0 {
				t.Fatalf("result retained unauthorized artifact blocks: %+v", run.Result)
			}
		})
	}
}
