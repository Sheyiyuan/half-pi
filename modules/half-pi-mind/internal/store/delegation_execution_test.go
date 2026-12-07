package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestDelegationExecutionMigratesExistingD1Queue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delegation.db")
	db, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	input := seedDelegationAdmission(t, db, "old-queue", "old-face", "old-chat")
	queued := admitDelegationForExecution(t, db, input)
	// D1 的接纳行已有 sequence，但还没有 D2 的运行状态列。
	for _, column := range []string{"version", "started_at", "cancel_requested_at", "finished_at", "finish_reason", "report_id"} {
		if _, err := db.db.Exec(`ALTER TABLE delegations DROP COLUMN ` + column); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	got, err := reopened.GetDelegationByParent(t.Context(), input.Parent)
	if err != nil || !reflect.DeepEqual(got, queued) {
		t.Fatalf("旧接纳行升级后 = %+v, %v; want %+v", got, err, queued)
	}
	claimed, err := reopened.ClaimDelegation(t.Context(), got.ID, got.Version, got.CreatedAt.Add(time.Second))
	if err != nil || claimed.Status != delegation.StatusRunning || claimed.Version != 2 {
		t.Fatalf("领取升级行 = %+v, %v", claimed, err)
	}
}

func TestDelegationAdmissionCapacityAndReplay(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	first := seedDelegationAdmission(t, db, "capacity", "capacity-face", "one")
	original := admitDelegationForExecution(t, db, first)
	second := nextParentDelegation(t, db, first, "two")
	admitDelegationForExecution(t, db, second)
	third := nextParentDelegation(t, db, first, "three")
	if _, err := db.AdmitDelegation(ctx, third); !errors.Is(err, delegation.ErrPrincipalQuota) {
		t.Fatalf("主体配额后接纳 = %v", err)
	}
	if _, err := db.ClaimDelegation(ctx, original.ID, original.Version, original.CreatedAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdmitDelegation(ctx, third); !errors.Is(err, delegation.ErrPrincipalQuota) {
		t.Fatalf("运行中委派仍应占用主体配额: %v", err)
	}
	newQueued := admitDelegationForExecution(t, db, seedDelegationAdmission(t, db, "capacity", "queue-face", "queue-chat"))
	for i := 2; i < maxQueuedDelegations; i++ {
		admitDelegationForExecution(t, db, seedDelegationAdmission(t, db, "capacity", fmt.Sprintf("queue-face-%d", i), "queue-chat"))
	}
	full := seedDelegationAdmission(t, db, "capacity", "queue-overflow", "queue-chat")
	if _, err := db.AdmitDelegation(ctx, full); !errors.Is(err, delegation.ErrQueueFull) {
		t.Fatalf("队列满后接纳 = %v", err)
	}
	if got, err := db.AdmitDelegation(ctx, second); err != nil || got.ID == "" || got.Sequence >= newQueued.Sequence {
		t.Fatalf("队列满仍应返回原接纳: %+v, %v", got, err)
	}
	queued, err := db.ListQueuedDelegations(ctx)
	if err != nil || len(queued) != maxQueuedDelegations {
		t.Fatalf("排队数量 = %d, %v", len(queued), err)
	}
	if _, err := db.RequestDelegationCancel(ctx, newQueued.Parent.ConversationID, newQueued.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	admitDelegationForExecution(t, db, full)
}

func TestClaimDelegationDeviceSlotAndCurrentAuthorization(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	first := admitDelegationForExecution(t, db, seedDelegationAdmission(t, db, "claim", "claim-one", "first"))
	second := admitDelegationForExecution(t, db, seedDelegationAdmission(t, db, "claim", "claim-two", "second"))
	at := second.CreatedAt.Add(time.Second)
	if _, err := db.ClaimDelegation(ctx, first.ID, first.Version+1, at); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("旧版本领取 = %v", err)
	}
	if _, err := db.ClaimDelegation(ctx, second.ID, second.Version, at); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("同设备未按接纳顺序领取 = %v", err)
	}
	if _, err := db.ClaimDelegation(ctx, first.ID, first.Version, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimDelegation(ctx, second.ID, second.Version, at); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("同设备重复领取 = %v", err)
	}
	if _, err := db.FinishDelegation(ctx, first.ID, delegation.StatusRunning,
		delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimDelegation(ctx, second.ID, second.Version, second.CreatedAt.Add(delegation.QueueTTL)); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("排队已过期仍可领取 = %v", err)
	}
	_, scopes, err := encodeFaceScopes([]protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsRead})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`UPDATE face_tokens SET scopes = ? WHERE id = ?`, scopes, second.Parent.PrincipalID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimDelegation(ctx, second.ID, second.Version, at); !errors.Is(err, delegation.ErrForbidden) {
		t.Fatalf("撤权后的任务可领取 = %v", err)
	}
}

func TestDelegationCancellationAndReportCommit(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	input := seedDelegationAdmission(t, db, "cancel", "cancel-face", "first")
	queued := admitDelegationForExecution(t, db, input)
	at := queued.CreatedAt.Add(time.Second)
	if _, err := db.db.Exec(`CREATE TRIGGER fail_delegation_report BEFORE INSERT ON conversation_reports
		WHEN NEW.subject_kind = 'delegation' BEGIN SELECT RAISE(ABORT, 'delegation report unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RequestDelegationCancel(ctx, input.Parent.ConversationID, queued.ID, at); err == nil {
		t.Fatal("报告失败时取消提交成功")
	}
	if got, err := db.GetDelegation(ctx, queued.ID); err != nil || !reflect.DeepEqual(got, queued) {
		t.Fatalf("报告失败后委派行 = %+v, %v", got, err)
	}
	if _, err := db.db.Exec(`DROP TRIGGER fail_delegation_report`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RequestDelegationCancel(ctx, "other-conversation", queued.ID, at); !errors.Is(err, delegation.ErrNotFound) {
		t.Fatalf("跨会话取消 = %v", err)
	}
	first, err := db.RequestDelegationCancel(ctx, input.Parent.ConversationID, queued.ID, at)
	if err != nil || first.Status != delegation.StatusCancelled || first.ReportID == "" ||
		!first.StartedAt.IsZero() || !first.CancelRequestedAt.Equal(at) || first.Version != queued.Version+1 {
		t.Fatalf("排队取消 = %+v, %v", first, err)
	}
	if _, err := db.ClaimDelegation(ctx, queued.ID, queued.Version, at); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("取消后仍可以领取 = %v", err)
	}
	if got, err := db.RequestDelegationCancel(ctx, input.Parent.ConversationID, queued.ID, at.Add(time.Second)); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("重复取消返回新的裁决 = %+v, %v", got, err)
	}
	query := reports.Query{ConversationID: input.Parent.ConversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectTask, reports.SubjectApproval}, Limit: 8}
	if page, err := db.ListConversationReports(ctx, query); err != nil || len(page.Reports) != 0 {
		t.Fatalf("既有报告能力收到委派主体 = %+v, %v", page, err)
	}
	query.VisibleKinds = []reports.SubjectKind{reports.SubjectDelegation}
	page, err := db.ListConversationReports(ctx, query)
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != first.ReportID || page.Reports[0].Outcome != reports.OutcomeCancelled {
		t.Fatalf("委派报告 = %+v, %v", page, err)
	}
	chatPage, err := db.ChatReportCandidates(ctx, reports.ChatQuery{
		ConversationID: input.Parent.ConversationID, VisibleKinds: query.VisibleKinds, Watermark: page.Reports[0].Sequence,
	})
	if err != nil || len(chatPage.Reports) != 0 {
		t.Fatalf("C5 Chat 报告上下文收到委派主体 = %+v, %v", chatPage, err)
	}
	second := admitDelegationForExecution(t, db, nextParentDelegation(t, db, input, "second"))
	running, err := db.ClaimDelegation(ctx, second.ID, second.Version, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.FinishDelegation(ctx, running.ID, delegation.StatusRunning,
		delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, at); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("缺少持久取消意图仍提交取消终态 = %v", err)
	}
	pending, err := db.RequestDelegationCancel(ctx, input.Parent.ConversationID, running.ID, at.Add(time.Second))
	if err != nil || pending.Status != delegation.StatusRunning || pending.CancelRequestedAt.IsZero() || pending.ReportID != "" {
		t.Fatalf("运行中取消意图 = %+v, %v", pending, err)
	}
	completion, err := db.FinishDelegation(ctx, running.ID, delegation.StatusRunning,
		delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted}, at.Add(2*time.Second))
	if err != nil || completion.Status != delegation.StatusSucceeded || completion.ReportID == "" {
		t.Fatalf("知悉完成结果后收束 = %+v, %v", completion, err)
	}
	if replay, err := db.FinishDelegation(ctx, running.ID, delegation.StatusRunning,
		delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, at.Add(3*time.Second)); err != nil || !reflect.DeepEqual(replay, completion) {
		t.Fatalf("取消覆盖已提交终态 = %+v, %v", replay, err)
	}
}

func admitDelegationForExecution(t *testing.T, db *Store, input delegation.Admission) delegation.Record {
	t.Helper()
	record, err := db.AdmitDelegation(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func nextParentDelegation(t *testing.T, db *Store, input delegation.Admission, requestID string) delegation.Admission {
	t.Helper()
	chatID, _, err := db.CreateFaceChatReceiptWithReportWatermark(FaceChatReceipt{
		ConversationID: input.Parent.ConversationID, RequestID: requestID, PrincipalID: input.Parent.PrincipalID, AcceptedAt: time.Now().UTC(),
	})
	if err != nil || chatID == "" {
		t.Fatalf("fixture parent Chat = %q, %v", chatID, err)
	}
	input.Parent.RequestID, input.Parent.ChatID = requestID, chatID
	return input
}
