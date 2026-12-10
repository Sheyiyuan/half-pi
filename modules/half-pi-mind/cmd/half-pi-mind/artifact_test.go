package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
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
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/agentcore"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestPublishFileDispatchCommitsAuthenticatedHandUpload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const conversation, request, principal = "conversation", "request", "face-principal"
	db, err := store.New(filepath.Join(t.TempDir(), "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	workspace := t.TempDir()
	group, err := db.UpsertGroup(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(group.ID, conversation); err != nil {
		t.Fatal(err)
	}
	ready := make(chan protocol.ArtifactRef, 1)
	service, err := artifact.New(ctx, db, filepath.Join(t.TempDir(), "artifacts"), artifact.Options{
		OnReady: func(ref protocol.ArtifactRef) { ready <- ref },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	h := hub.New()
	authority := remoteexec.NewAuthority(h, remoteexec.NewRegistry(db), nil)
	defer authority.Close()
	configureRemoteArtifacts(authority, service)
	const label, token, key = "node", "11111111111111111111111111111111", "22222222222222222222222222222222"
	h.OnHandshake(func(peer hub.PeerKey) (hub.Authentication, error) {
		if peer.Type != hub.PeerHand || peer.Label != label {
			return hub.Authentication{}, fmt.Errorf("unknown Hand")
		}
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: "hand-principal"}, nil
	})
	connected := make(chan struct{})
	h.OnConnect(func(*hub.Peer) { close(connected) })
	h.OnMessage(authority.HandleHandMessage)
	tlsConfig, caFile := testGatewayTLS(t)
	server, err := startHubServer(config.ServerConfig{Host: "127.0.0.1"}, h, tlsConfig, hubArtifactServices{
		authenticate: authority.AuthenticateArtifactUpload, begin: service.BeginUpload,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.shutdown(context.Background())
	cert, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("missing test trust anchor")
	}
	info := protocol.HandInfo{OS: "linux", Arch: "amd64", Hostname: label, WorkDir: workspace}
	hand, err := handgrpc.Dial(ctx, strings.TrimPrefix(server.handURL, "grpcs://"), &tls.Config{RootCAs: roots}, handgrpc.Credentials{
		Label: label, Token: token, ApplicationKey: key, Info: info,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hand.Close()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	body := bytes.Repeat([]byte("artifact data\n"), 40_000)
	remoteDone := make(chan error, 1)
	go func(runCtx context.Context) { remoteDone <- respondToPublishFile(runCtx, hand, info, body) }(ctx)
	bridge := &local.RemoteBridge{Hub: h, Authority: authority, Runs: authority.Registry}
	core, err := agentcore.New(llm.NewScriptedProvider(), local.New(bridge))
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := lifecycle.NewCoordinator(lifecycle.Config{Auditor: lifecycle.NewStoreAuditor(db)})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetLifecycleRegistry(coordinator.Registry); err != nil {
		t.Fatal(err)
	}
	defer core.CloseLifecycle(context.Background())
	if err := core.SetStore(db, conversation); err != nil {
		t.Fatal(err)
	}
	if err := core.SetMode("yolo"); err != nil {
		t.Fatal(err)
	}
	bridge.SessionID, bridge.PrepareRemote = core.SessionID, core.PrepareRemoteTool
	ctx = requestctx.WithRequestID(requestctx.WithPrincipalID(ctx, principal), request)
	rejected := core.ExecuteTool(ctx, "publish_file", json.RawMessage(`{"path":"result.csv","hand_id":"node","_artifact_transfer":{}}`))
	if rejected.Success || !strings.Contains(rejected.Error, "保留") {
		t.Fatalf("model-supplied ticket was accepted: %+v", rejected)
	}
	result := core.ExecuteTool(ctx, "publish_file", json.RawMessage(`{"path":"result.csv","title":"Results","hand_id":"node"}`))
	if !result.Success || len(result.Blocks) != 1 {
		select {
		case err := <-remoteDone:
			t.Fatalf("publish_file = %+v, Hand error = %v", result, err)
		default:
			t.Fatalf("publish_file = %+v", result)
		}
	}
	if err := <-remoteDone; err != nil {
		t.Fatal(err)
	}
	publication, err := executor.ParseArtifactBlock(result.Blocks[0])
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ref := <-ready:
		digest := sha256.Sum256(body)
		if ref.ArtifactID != publication.ArtifactID || ref.RunID == "" || ref.ConversationID != conversation ||
			ref.HandID != label || ref.Filename != "result.csv" || ref.Title != "Results" ||
			ref.SizeBytes != int64(len(body)) || ref.SHA256 != hex.EncodeToString(digest[:]) || ref.Previewable {
			t.Fatalf("ready artifact = %+v", ref)
		}
		f, record, err := service.Open(ctx, ref.ArtifactID)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		saved, err := io.ReadAll(f)
		if err != nil || !bytes.Equal(saved, body) || record.RequestID != request || record.PrincipalID != principal {
			t.Fatalf("read committed artifact = %d bytes, %+v, %v", len(saved), record, err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func respondToPublishFile(ctx context.Context, hand *handgrpc.Client, info protocol.HandInfo, body []byte) error {
	send := func(typ string, payload any) error {
		env, err := protocol.NewEnvelope("", typ, payload)
		if err != nil {
			return err
		}
		return hand.Send(*env)
	}
	definition, ok := executor.FindTool("publish_file")
	if !ok {
		return fmt.Errorf("publish_file is not registered")
	}
	for {
		env, err := hand.Read()
		if err != nil {
			return err
		}
		if env.Type == protocol.TypeHandInfoReq {
			query, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
			if err != nil {
				return err
			}
			if err := send(protocol.TypeHandInfoResp, protocol.HandInfoResp{
				ID: query.ID, OS: info.OS, Host: info.Hostname, WorkDir: info.WorkDir,
				Tools: []protocol.ToolInfo{{Name: definition.Name, Parameters: definition.SchemaParameters()}},
			}); err != nil {
				return err
			}
			continue
		}
		if env.Type != protocol.TypeRPC {
			return fmt.Errorf("unexpected Hand message: %s", env.Type)
		}
		rpc, err := protocol.DecodePayload[protocol.RPC](&env)
		if err != nil {
			return err
		}
		transfer, _ := rpc.Args[remoteexec.ArtifactTransferArgument].(map[string]any)
		ticket, _ := transfer["ticket"].(string)
		delete(rpc.Args, remoteexec.ArtifactTransferArgument)
		if err := protocol.ValidateRPCApproval(rpc.Approval, rpc, info.Hostname, time.Now()); err != nil {
			return err
		}
		if err := send(protocol.TypeRPCAccepted, protocol.RPCAccepted{RunID: rpc.RunID, StartedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		uploaded, err := hand.UploadArtifact(ctx, handgrpc.ArtifactUploadHeader{
			Filename: "result.csv", Ticket: ticket, DeclaredSize: int64(len(body)),
		}, bytes.NewReader(body))
		if err != nil {
			return err
		}
		publication, err := json.Marshal(executor.ArtifactPublication{
			ArtifactID: uploaded.ArtifactID, Filename: "result.csv", MediaType: uploaded.MediaType,
			SizeBytes: uploaded.SizeBytes, SHA256: uploaded.SHA256,
		})
		if err != nil {
			return err
		}
		return send(protocol.TypeRPCResult, protocol.RPCResult{RunID: rpc.RunID, Success: true,
			Blocks: []protocol.ToolResultBlock{{
				Kind: protocol.ToolResultBlockArtifact, Content: string(publication), Bytes: len(publication),
			}},
		})
	}
}
