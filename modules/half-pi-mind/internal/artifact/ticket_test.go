package artifact

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func remoteBinding() Binding {
	return Binding{
		ConversationID: "conv", PrincipalID: "face", RequestID: "req",
		HandID: "hand", SessionID: "session", RunID: "run",
		Path: "out/report.csv", DisplayName: "report.csv", Validate: func() bool { return true },
	}
}

func issue(t *testing.T, svc *Service, binding Binding, declared int64) (TransferTicket, handgrpc.ArtifactUploadIdentity, handgrpc.ArtifactUploadHeader) {
	t.Helper()
	ticket, err := svc.Issue(t.Context(), binding)
	if err != nil {
		t.Fatal(err)
	}
	return ticket, handgrpc.ArtifactUploadIdentity{HandID: binding.HandID, SessionID: binding.SessionID},
		handgrpc.ArtifactUploadHeader{Ticket: ticket.Token, Filename: "report.csv", DeclaredSize: declared}
}

func TestArtifactTicketAuthenticationAndSingleUse(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1})
	data := bytes.Repeat([]byte("a,b\n"), 1<<17)
	binding := remoteBinding()
	var live atomic.Bool
	binding.Validate = live.Load
	ticket, identity, header := issue(t, svc, binding, int64(len(data)))
	if ticket.MaxBytes != DefaultMaxFileBytes || !validStorageID(ticket.ArtifactID) || ticket.Token == "" {
		t.Fatalf("invalid ticket fields: %+v", ticket)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := svc.BeginUpload(context.Background(), identity, header); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("upload without a deadline = %v", err)
	}
	if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("upload for inactive run = %v", err)
	}
	live.Store(true)
	for _, other := range []handgrpc.ArtifactUploadIdentity{
		{HandID: "other", SessionID: identity.SessionID}, {HandID: identity.HandID, SessionID: "reconnected"},
	} {
		if _, err := svc.BeginUpload(ctx, other, header); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("upload from wrong connection %+v = %v", other, err)
		}
	}
	type attempt struct {
		sink handgrpc.ArtifactUploadSink
		err  error
	}
	consumed := make(chan attempt, 2)
	for range 2 {
		go func() {
			sink, err := svc.BeginUpload(ctx, identity, header)
			consumed <- attempt{sink: sink, err: err}
		}()
	}
	var accepted handgrpc.ArtifactUploadSink
	for range 2 {
		attempt := <-consumed
		if attempt.err == nil {
			if accepted != nil {
				t.Fatal("ticket admitted two concurrent uploads")
			}
			accepted = attempt.sink
		} else if status.Code(attempt.err) != codes.PermissionDenied {
			t.Fatal(attempt.err)
		}
	}
	if accepted == nil {
		t.Fatal("valid ticket did not admit an upload")
	}
	if accepted.MaxBytes() != ticket.MaxBytes {
		t.Fatal("upload has wrong file size limit")
	}
	for offset := 0; offset < len(data); offset += handgrpc.MaxArtifactUploadChunkBytes {
		chunk := data[offset:min(offset+handgrpc.MaxArtifactUploadChunkBytes, len(data))]
		if n, err := accepted.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("write chunk = %d, %v", n, err)
		}
	}
	commit := newCommit(data)
	result, err := accepted.Commit(ctx, commit)
	if err != nil || result.ArtifactID != ticket.ArtifactID || result.SHA256 != commit.SHA256 ||
		result.SizeBytes != int64(len(data)) || result.MediaType != "text/csv" {
		t.Fatalf("upload receipt = %+v, %v", result, err)
	}
	if err := accepted.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("replayed ticket = %v", err)
	}
	record, err := db.GetArtifact(ctx, ticket.ArtifactID)
	if err != nil || record.ConversationID != binding.ConversationID || record.RequestID != binding.RequestID ||
		record.RunID != binding.RunID || record.HandID != binding.HandID || record.PrincipalID != binding.PrincipalID {
		t.Fatalf("committed record binding = %+v, %v", record, err)
	}
	file, _, err := svc.Open(ctx, ticket.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	svc.Revoke(ticket.Token)
	if err := svc.Delete(ctx, ticket.ArtifactID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Collect(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	verifyRemoved(t, db, dir, ticket.ArtifactID, "deleted")
}

func TestArtifactTicketFailureAndExpiry(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{GCInterval: -1})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	binding := remoteBinding()
	ticket, identity, header := issue(t, svc, binding, 0)
	svc.mu.Lock()
	expired := svc.tickets[ticket.Token]
	expired.ticket.ExpiresAt = time.Now().Add(-time.Second)
	svc.tickets[ticket.Token] = expired
	svc.mu.Unlock()
	if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expired ticket = %v", err)
	}
	verifyRemoved(t, db, dir, ticket.ArtifactID, store.ArtifactFailed)

	ticket, identity, header = issue(t, svc, binding, 0)
	if err := svc.Collect(ctx, time.Now().Add(TransferTicketTTL)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unused expired ticket survives GC: %v", err)
	}
	verifyRemoved(t, db, dir, ticket.ArtifactID, store.ArtifactFailed)

	ticket, identity, header = issue(t, svc, binding, 0)
	header.Filename = "../wrong.csv"
	if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unapproved filename = %v", err)
	}
	verifyRemoved(t, db, dir, ticket.ArtifactID, store.ArtifactFailed)

	for _, tc := range []struct {
		name   string
		commit handgrpc.ArtifactUploadCommit
		ended  bool
		want   codes.Code
	}{
		{"digest mismatch", newCommit([]byte("wrong")), false, codes.InvalidArgument},
		{"run revoked before commit", newCommit([]byte("hello")), true, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := true
			binding := remoteBinding()
			binding.Validate = func() bool { return live }
			ticket, identity, header := issue(t, svc, binding, 5)
			sink, err := svc.BeginUpload(ctx, identity, header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sink.Write([]byte("hello")); err != nil {
				t.Fatal(err)
			}
			live = !tc.ended
			if _, err := sink.Commit(ctx, tc.commit); status.Code(err) != tc.want {
				t.Fatalf("commit error = %v, want %v", err, tc.want)
			}
			if err := sink.Close(); err != nil {
				t.Fatal(err)
			}
			verifyRemoved(t, db, dir, ticket.ArtifactID, store.ArtifactFailed)
		})
	}
}

func TestArtifactUploadQuotaAndCancellation(t *testing.T) {
	svc, db, dir := newArtifactService(t, Options{
		GCInterval: -1, MaxFileBytes: 7, MaxConversationBytes: 8, MaxTotalBytes: 12,
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	reject := func(binding Binding, size int64) {
		t.Helper()
		ticket, identity, header := issue(t, svc, binding, size)
		if _, err := svc.BeginUpload(ctx, identity, header); status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("upload of %d bytes should exceed quota, got %v", size, err)
		}
		verifyRemoved(t, db, dir, ticket.ArtifactID, store.ArtifactFailed)
	}
	binding := remoteBinding()
	reject(binding, 8)
	ticket, identity, header := issue(t, svc, binding, 6)
	sink, err := svc.BeginUpload(ctx, identity, header)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := sink.Write([]byte("too big")); n != 0 || status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("write larger than declared = %d, %v", n, err)
	}
	reject(binding, 3) // 会话配额
	binding.ConversationID = "other"
	reject(binding, 7) // 磁盘总配额
	other, otherIdentity, otherHeader := issue(t, svc, binding, 5)
	otherCtx, cancelOther := context.WithCancel(ctx)
	otherSink, err := svc.BeginUpload(otherCtx, otherIdentity, otherHeader)
	if err != nil {
		t.Fatal(err)
	}
	reject(binding, 1) // 同一个 Hand 的并发上限
	svc.Revoke(ticket.Token)
	cancelOther()
	for _, item := range []struct {
		ticket TransferTicket
		sink   handgrpc.ArtifactUploadSink
	}{{ticket, sink}, {other, otherSink}} {
		if _, err := item.sink.Write([]byte("data")); !errors.Is(err, context.Canceled) {
			t.Fatalf("write after cancellation = %v", err)
		}
		if err := item.sink.Close(); err != nil {
			t.Fatal(err)
		}
		verifyRemoved(t, db, dir, item.ticket.ArtifactID, store.ArtifactFailed)
	}
	if _, total, err := db.ArtifactUsedBytes(ctx, "conv"); err != nil || total != 0 {
		t.Fatalf("usage after cancellation = %d, %v", total, err)
	}
}
