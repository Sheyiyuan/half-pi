package artifact

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
)

func TestDownloadTicketBoundToRunAndConsumedOnce(t *testing.T) {
	svc, _, _ := newArtifactService(t, Options{GCInterval: -1})
	ctx := t.Context()
	data := "a,b\n1,2\n"
	ref, err := svc.UploadFromFace(ctx, "conv", "face", "input.csv", strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var live atomic.Bool
	binding := testDownloadBinding(ref.ArtifactID)
	binding.Validate = live.Load
	ticket, err := svc.IssueDownload(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	if ticket.Token == "" || ticket.ArtifactID != ref.ArtifactID || ticket.HandID != binding.HandID || ticket.RunID != binding.RunID ||
		ticket.MaxBytes != DefaultMaxFileBytes || time.Until(ticket.ExpiresAt) > TransferTicketTTL {
		t.Fatalf("ticket = %+v", ticket)
	}
	identity := handgrpc.ArtifactUploadIdentity{HandID: binding.HandID, SessionID: binding.SessionID}
	request := handgrpc.ArtifactDownloadRequest{ArtifactID: ref.ArtifactID, Ticket: ticket.Token}
	if _, _, err := svc.BeginDownload(ctx, identity, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("inactive run download = %v", err)
	}
	live.Store(true)
	if _, _, err := svc.BeginDownload(ctx, handgrpc.ArtifactUploadIdentity{HandID: "other", SessionID: identity.SessionID}, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong Hand download = %v", err)
	}
	if _, _, err := svc.BeginDownload(ctx, handgrpc.ArtifactUploadIdentity{HandID: identity.HandID, SessionID: "reconnected"}, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong connection download = %v", err)
	}
	wrongArtifact := handgrpc.ArtifactDownloadRequest{ArtifactID: "art_" + strings.Repeat("a", 32), Ticket: ticket.Token}
	if _, _, err := svc.BeginDownload(ctx, identity, wrongArtifact); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong artifact download = %v", err)
	}
	type result struct {
		header handgrpc.ArtifactDownloadHeader
		reader io.ReadCloser
		err    error
	}
	attempts := make(chan result, 2)
	for range 2 {
		go func() {
			header, reader, err := svc.BeginDownload(ctx, identity, request)
			attempts <- result{header: header, reader: reader, err: err}
		}()
	}
	accepted, rejected := <-attempts, <-attempts
	if accepted.err != nil {
		accepted, rejected = rejected, accepted
	}
	if accepted.err != nil || status.Code(rejected.err) != codes.PermissionDenied {
		t.Fatalf("download attempts = %v, %v", accepted.err, rejected.err)
	}
	defer accepted.reader.Close()
	want := handgrpc.ArtifactDownloadHeader{
		ArtifactID: ref.ArtifactID, Filename: ref.Filename, MediaType: ref.MediaType, TotalBytes: ref.SizeBytes, SHA256: ref.SHA256,
	}
	got, err := io.ReadAll(accepted.reader)
	if err != nil || accepted.header != want || string(got) != data {
		t.Fatalf("downloaded header %+v, body %q, error %v", accepted.header, got, err)
	}
	if _, _, err := svc.BeginDownload(ctx, identity, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("replayed ticket = %v", err)
	}
}

func TestDownloadTicketOwnershipExpiryAndRevocation(t *testing.T) {
	svc, _, dir := newArtifactService(t, Options{GCInterval: -1})
	ctx := t.Context()
	ref, err := svc.UploadFromFace(ctx, "conv", "face", "input.txt", strings.NewReader("test"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []DownloadBinding{
		{ArtifactID: ref.ArtifactID, PrincipalID: "other", ConversationID: "conv", RunID: "run", HandID: "hand", SessionID: "session", Validate: func() bool { return true }},
		{ArtifactID: ref.ArtifactID, PrincipalID: "face", ConversationID: "other", RunID: "run", HandID: "hand", SessionID: "session", Validate: func() bool { return true }},
	} {
		if _, err := svc.IssueDownload(ctx, test); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ticket for mismatched owner or conversation = %v", err)
		}
	}
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "out.txt"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	publication, err := svc.PublishLocal(ctx, Binding{ConversationID: "conv", PrincipalID: "face", Path: "out.txt"}, workDir)
	if err != nil {
		t.Fatal(err)
	}
	// 同会话同主体的 hand_to_face 产物可跨 Hand 通过 fetch_artifact 下载。
	crossHandTicket, err := svc.IssueDownload(ctx, testDownloadBinding(publication.ArtifactID))
	if err != nil {
		t.Fatalf("ticket for same-conversation Hand-to-Face artifact = %v", err)
	}
	_, crossStream, err := svc.BeginDownload(ctx, handgrpc.ArtifactUploadIdentity{HandID: "hand", SessionID: "session"},
		handgrpc.ArtifactDownloadRequest{ArtifactID: publication.ArtifactID, Ticket: crossHandTicket.Token})
	if err != nil {
		t.Fatalf("begin download for Hand-to-Face artifact = %v", err)
	}
	crossBytes, err := io.ReadAll(crossStream)
	_ = crossStream.Close()
	if err != nil || string(crossBytes) != "data" {
		t.Fatalf("cross-hand artifact body = %q, err = %v", crossBytes, err)
	}
	// 跨会话或不同主体的 hand_to_face 产物仍必须拒绝。
	for _, foreign := range []DownloadBinding{
		{ArtifactID: publication.ArtifactID, PrincipalID: "other", ConversationID: "conv", RunID: "run", HandID: "hand", SessionID: "session", Validate: func() bool { return true }},
		{ArtifactID: publication.ArtifactID, PrincipalID: "face", ConversationID: "other", RunID: "run", HandID: "hand", SessionID: "session", Validate: func() bool { return true }},
	} {
		if _, err := svc.IssueDownload(ctx, foreign); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign Hand-to-Face artifact ticket = %v, want ErrNotFound", err)
		}
	}
	binding := testDownloadBinding(ref.ArtifactID)
	identity := handgrpc.ArtifactUploadIdentity{HandID: binding.HandID, SessionID: binding.SessionID}
	issue := func() handgrpc.ArtifactDownloadRequest {
		t.Helper()
		ticket, err := svc.IssueDownload(ctx, binding)
		if err != nil {
			t.Fatal(err)
		}
		return handgrpc.ArtifactDownloadRequest{ArtifactID: ticket.ArtifactID, Ticket: ticket.Token}
	}
	request := issue()
	if err := svc.Collect(ctx, time.Now().Add(TransferTicketTTL)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.BeginDownload(ctx, identity, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expired ticket download = %v", err)
	}
	request = issue()
	svc.mu.Lock()
	limited := svc.downloadTickets[request.Ticket]
	limited.ticket.MaxBytes = ref.SizeBytes - 1
	svc.downloadTickets[request.Ticket] = limited
	svc.mu.Unlock()
	if _, _, err := svc.BeginDownload(ctx, identity, request); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("download beyond ticket size = %v", err)
	}
	request = issue()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(blobPath(ref.ArtifactID))), []byte("different length"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.BeginDownload(ctx, identity, request); err == nil {
		t.Fatal("download opened changed storage before streaming")
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(blobPath(ref.ArtifactID))), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	request = issue()
	_, stream, err := svc.BeginDownload(ctx, identity, request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	svc.RevokeDownload(request.Ticket)
	if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("revoked download read = %v", err)
	}
	request = issue()
	_, stream, err = svc.BeginDownload(ctx, identity, request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := io.ReadFull(stream, make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	request = issue()
	if err := svc.Delete(ctx, ref.ArtifactID); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Read(make([]byte, 1)); status.Code(err) != codes.NotFound {
		t.Fatalf("download EOF after artifact deletion = %v", err)
	}
	if _, _, err := svc.BeginDownload(ctx, identity, request); status.Code(err) != codes.NotFound {
		t.Fatalf("ticket download after artifact deletion = %v", err)
	}
	if _, err := svc.IssueDownload(ctx, binding); !errors.Is(err, ErrGone) {
		t.Fatalf("ticket for deleted artifact = %v", err)
	}
}

func testDownloadBinding(id string) DownloadBinding {
	return DownloadBinding{
		ArtifactID: id, ConversationID: "conv", PrincipalID: "face", HandID: "hand", RunID: "run", SessionID: "session",
		Validate: func() bool { return true },
	}
}
