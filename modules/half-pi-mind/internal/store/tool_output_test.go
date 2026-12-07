package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestToolOutputsPersistWithMessageAndReadUTF8Pages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "evidence.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range []string{"one", "two"} {
		if err := s.CreateSession(group.ID, session); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "sk-testsecret123456789"
	output, err := NewToolOutput("A汉B token="+secret, protocol.FaceDetailModeTransparent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	message := Message{Role: "tool", ToolID: "call", Content: "short result", Seq: 1, ToolOutput: output}
	if err := s.AppendMessages("one", 0, []Message{message}); err != nil {
		t.Fatal(err)
	}
	message.Seq = 2
	if err := s.AppendMessages("one", 1, []Message{message}); !errors.Is(err, ErrToolOutputWrite) {
		t.Fatalf("duplicate evidence = %v", err)
	}
	messages, err := s.GetMessages("one")
	if err != nil || len(messages) != 1 || messages[0].Content != "short result" {
		t.Fatalf("message rollback = %#v, %v", messages, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	access := ToolOutputAccess{GroupID: group.ID, ConversationID: "one"}
	first, err := s.ReadToolOutput(ctx, access, output.ID, 0, 2)
	if err != nil || first.Details != "A" || first.NextOffset != 1 || first.EOF {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	second, err := s.ReadToolOutput(ctx, access, output.ID, first.NextOffset, 3)
	if err != nil || second.Details != "汉" || second.NextOffset != 4 || second.Digest != first.Digest {
		t.Fatalf("second page = %+v, %v", second, err)
	}
	repeated, err := s.ReadToolOutput(ctx, access, output.ID, first.NextOffset, 3)
	if err != nil || repeated != second {
		t.Fatalf("repeat = %+v, %v", repeated, err)
	}
	last, err := s.ReadToolOutput(ctx, access, output.ID, second.NextOffset, 0)
	if err != nil || !last.EOF || strings.Contains(last.Details, secret) || !strings.Contains(last.Details, "<redacted>") {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	if _, err := s.ReadToolOutput(ctx, access, output.ID, 2, 0); !errors.Is(err, ErrToolOutputPosition) {
		t.Fatalf("non-character boundary = %v", err)
	}
	if _, err := s.ReadToolOutput(ctx, ToolOutputAccess{GroupID: group.ID, ConversationID: "two"}, output.ID, 0, 0); !errors.Is(err, ErrToolOutputNotFound) {
		t.Fatalf("cross-conversation = %v", err)
	}
	if _, err := s.ReadToolOutput(ctx, ToolOutputAccess{GroupID: "other-group", ConversationID: "one"}, output.ID, 0, 0); !errors.Is(err, ErrToolOutputNotFound) {
		t.Fatalf("cross-workspace = %v", err)
	}
}

func TestToolOutputKeepsStatusAfterExpiration(t *testing.T) {
	s := newTestStore(t)
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(group.ID, "conversation"); err != nil {
		t.Fatal(err)
	}
	old, err := NewToolOutput("retained text", protocol.FaceDetailModeTransparent, time.Now().Add(-2*toolOutputRetention))
	if err != nil {
		t.Fatal(err)
	}
	unsupported, err := NewToolOutput("not text\x00", protocol.FaceDetailModeTransparent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	unavailable, err := NewToolOutput(strings.Repeat("a", MaxToolOutputCaptureBytes+1), protocol.FaceDetailModeTransparent, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	entries := []*ToolOutput{old, unsupported, unavailable}
	for i, entry := range entries {
		if err := s.AppendMessages("conversation", i, []Message{
			{Role: "tool", ToolID: "result", Seq: i + 1, ToolOutput: entry},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i, status := range []protocol.ToolOutputStatus{protocol.ToolOutputExpired, protocol.ToolOutputUnsupported, protocol.ToolOutputUnavailable} {
		entry := entries[i]
		page, err := s.ReadToolOutput(context.Background(), ToolOutputAccess{GroupID: group.ID, ConversationID: "conversation"}, entry.ID, 1, 4)
		if err != nil || page.Status != status || page.Details != "" || !page.EOF || page.Digest != entry.Digest {
			t.Fatalf("status page = %+v, %v", page, err)
		}
	}
}

func TestExpireToolOutputsClearsBodyWithoutAnotherWrite(t *testing.T) {
	s := newTestStore(t)
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const conversation = "idle-output-cleanup"
	if err := s.CreateSession(group.ID, conversation); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cutoff := now.Add(time.Hour)
	due, err := NewToolOutput("old evidence", protocol.FaceDetailModeTransparent, cutoff.Add(-toolOutputRetention))
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := NewToolOutput("fresh evidence", protocol.FaceDetailModeTransparent, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendMessages(conversation, 0, []Message{
		{Role: "tool", ToolID: "old", Seq: 1, ToolOutput: due},
		{Role: "tool", ToolID: "fresh", Seq: 2, ToolOutput: fresh},
	}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	access := ToolOutputAccess{GroupID: group.ID, ConversationID: conversation}
	page, err := s.ReadToolOutput(ctx, access, due.ID, 0, 0)
	if err != nil || page.Details != string(due.Content) {
		t.Fatalf("output before cleanup = %+v, %v", page, err)
	}
	if err := s.ExpireToolOutputs(ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	var removed bool
	if err := s.db.QueryRowContext(ctx, `SELECT content IS NULL FROM tool_outputs WHERE output_id = ?`, due.ID).Scan(&removed); err != nil || !removed {
		t.Fatalf("expired output body removed = %v, %v", removed, err)
	}
	page, err = s.ReadToolOutput(ctx, access, due.ID, 0, 0)
	if err != nil || page.Status != protocol.ToolOutputExpired || page.Details != "" || !page.EOF ||
		page.OutputID != due.ID || page.Digest != due.Digest || page.TotalBytes != len(due.Content) {
		t.Fatalf("expired output metadata = %+v, %v", page, err)
	}
	page, err = s.ReadToolOutput(ctx, access, fresh.ID, 0, 0)
	if err != nil || page.Status != protocol.ToolOutputAvailable || page.Details != string(fresh.Content) {
		t.Fatalf("fresh output after cleanup = %+v, %v", page, err)
	}
}

func TestToolOutputQuotaRemovesOldestBodyButPreservesReference(t *testing.T) {
	s := newTestStore(t)
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(group.ID, "conversation"); err != nil {
		t.Fatal(err)
	}
	payload := []byte(strings.Repeat("a", MaxToolOutputCaptureBytes))
	digest := toolOutputDigest(payload)
	now := time.Now().Add(-time.Minute)
	for i := 1; i <= toolOutputConversationQuota/MaxToolOutputCaptureBytes+1; i++ {
		output := &ToolOutput{
			ID: fmt.Sprintf("%032x", i), Content: payload, Digest: digest,
			CreatedAt: now.Add(time.Duration(i) * time.Second), DetailMode: protocol.FaceDetailModeTransparent,
			Status: protocol.ToolOutputAvailable,
		}
		if err := s.AppendMessages("conversation", i-1, []Message{{Role: "tool", ToolID: "tool", Seq: i, ToolOutput: output}}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ListToolOutputs(context.Background(), ToolOutputAccess{GroupID: group.ID, ConversationID: "conversation"}, 0, 0)
	if err != nil || len(list.Outputs) != toolOutputConversationQuota/MaxToolOutputCaptureBytes+1 {
		t.Fatalf("output list=%+v, %v", list, err)
	}
	oldest := list.Outputs[len(list.Outputs)-1]
	if oldest.MessageSeq != 1 || oldest.Status != protocol.ToolOutputExpired || oldest.Digest != digest {
		t.Fatalf("oldest evidence=%+v", oldest)
	}
	if list.Outputs[0].Status != protocol.ToolOutputAvailable {
		t.Fatalf("newest body unexpectedly evicted: %+v", list.Outputs[0])
	}
}
