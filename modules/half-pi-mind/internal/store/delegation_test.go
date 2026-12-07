package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
)

func TestAdmitDelegationConcurrentReplayAndParentQuota(t *testing.T) {
	db := newTestStore(t)
	input := seedDelegationAdmission(t, db, "same-conversation", "test-face", "same-request")
	const attempts = 12
	type result struct {
		record delegation.Record
		err    error
	}
	start := make(chan struct{})
	results := make(chan result, attempts)
	for range attempts {
		go func() {
			<-start
			record, err := db.AdmitDelegation(t.Context(), input)
			results <- result{record: record, err: err}
		}()
	}
	close(start)
	var original delegation.Record
	for range attempts {
		got := <-results
		if got.err != nil || got.record.ID == "" || got.record.Status != delegation.StatusQueued {
			t.Fatalf("admission = %+v, %v", got.record, got.err)
		}
		if original.ID == "" {
			original = got.record
		}
		if !reflect.DeepEqual(got.record, original) {
			t.Fatalf("replay returned another record: %+v != %+v", got.record, original)
		}
	}
	changed := input
	changed.Request.Brief = "different intent"
	changed.IntentDigest = corelifecycle.HashString(changed.Request.Brief)
	if _, err := db.AdmitDelegation(t.Context(), changed); !errors.Is(err, delegation.ErrConflict) {
		t.Fatalf("same call and different digest = %v", err)
	}
	changed.Parent.CallSeq++
	if _, err := db.AdmitDelegation(t.Context(), changed); !errors.Is(err, delegation.ErrParentQuota) {
		t.Fatalf("second call in one parent Chat = %v", err)
	}
	assertDelegationRowCounts(t, db, 1)
}

func TestDelegationMigrationAndDistinctParentsAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	open := func() *Store {
		db, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	first := seedDelegationAdmission(t, db, "same-conversation", "first-face", "same-request")
	second := seedDelegationAdmission(t, db, "same-conversation", "second-face", "same-request")
	if first.Parent.ChatID == second.Parent.ChatID {
		t.Fatal("parent Chat receipts did not isolate same request ID")
	}
	// 模拟接纳表尚未添加的旧数据库，已有回执和来源任务继续使用原行。
	if _, err := db.db.Exec(`DROP TABLE delegations`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	ctx := t.Context()
	one, err := db.AdmitDelegation(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	two, err := db.AdmitDelegation(ctx, second)
	if err != nil || one.ID == two.ID {
		t.Fatalf("second principal reused delegation: %+v, %v", two, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	for _, want := range []delegation.Record{one, two} {
		parent := want.Parent
		parent.CallSeq = 0
		if got, err := db.GetDelegationByParent(ctx, parent); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("reopened record = %+v, %v; want %+v", got, err, want)
		}
	}
	mismatch := first.Parent
	mismatch.ChatID = second.Parent.ChatID
	if _, err := db.GetDelegationByParent(ctx, mismatch); !errors.Is(err, delegation.ErrNotFound) {
		t.Fatalf("cross-principal lookup = %v", err)
	}
	assertDelegationRowCounts(t, db, 2)
}

func TestAdmitDelegationRollsBackWithOutboxAndRedactsEvidence(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	input := seedDelegationAdmission(t, db, "audit-conversation", "audit-face", "audit-chat")
	if _, err := db.db.Exec(`CREATE TRIGGER refuse_delegation_outbox
		BEFORE INSERT ON lifecycle_outbox BEGIN SELECT RAISE(ABORT, 'outbox unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdmitDelegation(ctx, input); err == nil || !strings.Contains(err.Error(), "outbox unavailable") {
		t.Fatalf("broken outbox admission = %v", err)
	}
	if _, err := db.GetDelegationByParent(ctx, input.Parent); !errors.Is(err, delegation.ErrNotFound) {
		t.Fatalf("partially committed delegation = %v", err)
	}
	assertDelegationRowCounts(t, db, 0)
	if _, err := db.db.Exec(`DROP TRIGGER refuse_delegation_outbox`); err != nil {
		t.Fatal(err)
	}
	record, err := db.AdmitDelegation(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	assertDelegationRowCounts(t, db, 1)
	events, err := db.DueOutbox(ctx, time.Now().Add(time.Second), 10)
	if err != nil || len(events) != 1 || events[0].ID == input.Meta.EventID || events[0].SpanID != input.Meta.SpanID {
		t.Fatalf("admission audit did not preserve attribution and generate a distinct event: %+v, %v", events, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["resource_name"] != record.ID || payload["input_digest"] != input.IntentDigest ||
		payload["action_kind"] != "delegation_admission" || payload["request_id"] != input.Parent.ChatID {
		t.Fatalf("incorrect admission facts: %+v", payload)
	}
	for _, private := range []string{input.Request.Brief, input.Grant.TaskIDs[0], input.Grant.WorkspaceDigest} {
		if strings.Contains(string(events[0].Payload), private) {
			t.Fatalf("outbox includes private admission data %q", private)
		}
	}
}

func TestAdmitDelegationChecksSourcesAndCurrentScopes(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	input := seedDelegationAdmission(t, db, "owned-conversation", "scope-face", "active-request")
	other := seedDelegationAdmission(t, db, "other-conversation", "other-face", "active-request")
	wrongSource, wrongHand, wrongGroup := input, input, input
	wrongSource.Grant.TaskIDs = other.Grant.TaskIDs
	wrongHand.Grant.HandID = "another-hand"
	wrongGroup.Parent.GroupID = "another-group"
	for _, invalid := range []delegation.Admission{wrongSource, wrongHand, wrongGroup} {
		if _, err := db.AdmitDelegation(ctx, invalid); !errors.Is(err, delegation.ErrForbidden) {
			t.Fatalf("mismatched authority admission = %v", err)
		}
	}
	if err := db.CompleteFaceChatReceipt(other.Parent.PrincipalID, protocol.FaceResult{
		RequestID: other.Parent.RequestID, ConversationID: other.Parent.ConversationID, Status: protocol.FaceResultCancelled,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdmitDelegation(ctx, other); !errors.Is(err, delegation.ErrForbidden) {
		t.Fatalf("new admission after parent Chat ended = %v", err)
	}
	assertDelegationRowCounts(t, db, 0)
	first, err := db.AdmitDelegation(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	completion := protocol.FaceResult{
		RequestID: input.Parent.RequestID, ConversationID: input.Parent.ConversationID, Status: protocol.FaceResultCancelled,
	}
	if err := db.CompleteFaceChatReceipt(input.Parent.PrincipalID, completion, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// 已接纳的委派与原 Chat 生命周期独立，重放由原身份恢复冻结值。
	input.Grant.WorkspaceDigest = corelifecycle.HashString("new-workspace-digest")
	got, err := db.AdmitDelegation(ctx, input)
	if err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("replayed after Chat ended = %+v, %v", got, err)
	}
	_, encoded, err := encodeFaceScopes([]protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`UPDATE face_tokens SET scopes = ? WHERE id = ?`, encoded, input.Parent.PrincipalID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdmitDelegation(ctx, input); !errors.Is(err, delegation.ErrForbidden) {
		t.Fatalf("replay after task scope revoked = %v", err)
	}
	assertDelegationRowCounts(t, db, 1)
}

func seedDelegationAdmission(t *testing.T, db *Store, conversationID, label, requestID string) delegation.Admission {
	t.Helper()
	existing, err := db.GetSession(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	var groupID string
	if existing == nil {
		group, err := db.UpsertGroup(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		groupID = group.ID
		if err := db.CreateSession(groupID, conversationID); err != nil {
			t.Fatal(err)
		}
	} else {
		groupID = existing.GroupID
	}
	face, err := db.AddFaceToken(label, []protocol.FaceScope{
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	principalID := strconv.FormatInt(face.ID, 10)
	chatID, _, err := db.CreateFaceChatReceiptWithReportWatermark(FaceChatReceipt{
		ConversationID: conversationID, RequestID: requestID, PrincipalID: principalID, AcceptedAt: time.Now().UTC(),
	})
	if err != nil || chatID == "" {
		t.Fatalf("seed admission receipt = %q, %v", chatID, err)
	}
	taskID := protocol.MustNewMsgID()
	now := time.Now().UTC()
	const handID = "test-hand"
	if err := db.CreateRemoteTask(remoteexec.Task{
		TaskID: taskID, SessionID: conversationID, HandID: handID, Tool: "exec_command", Status: protocol.TaskRunning,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return delegation.Admission{
		Parent: delegation.Parent{ConversationID: conversationID, GroupID: groupID, ChatID: chatID, RequestID: requestID, PrincipalID: principalID, CallSeq: 1},
		Grant:  delegation.Grant{HandID: handID, WorkspaceDigest: corelifecycle.HashString("/workspace"), TaskIDs: []string{taskID}},
		Request: delegation.Request{Brief: "read-only build diagnosis", Budget: delegation.Budget{
			ModelRequests: 2, EvidenceReads: 3, TimeoutMS: 12000, Tokens: 1024,
		}},
		CatalogVersion: executor.CatalogVersion{Revision: 3, Digest: corelifecycle.HashString("catalog")},
		IntentDigest:   corelifecycle.HashString("canonical request"), DetailMode: protocol.FaceDetailModeSummary,
		Meta: corelifecycle.NewMeta(corelifecycle.SourceMind),
	}
}

func assertDelegationRowCounts(t *testing.T, db *Store, want int) {
	t.Helper()
	for _, query := range []string{
		`SELECT COUNT(*) FROM delegations`,
		`SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'delegation_admission'`,
		`SELECT COUNT(*) FROM lifecycle_outbox WHERE event_type = 'security.decision'`,
	} {
		var count int
		if err := db.db.QueryRow(query).Scan(&count); err != nil || count != want {
			t.Fatalf("delegation transaction count = %d, %v; want %d", count, err, want)
		}
	}
}
