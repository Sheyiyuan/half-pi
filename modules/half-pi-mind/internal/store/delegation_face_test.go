package store

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestFaceDelegationCancelReceiptRollsBackAndSurvivesReopen(t *testing.T) {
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
	ctx := t.Context()
	input := seedDelegationAdmission(t, db, "delegation-parent", "delegation-author", "first-chat")
	first := admitDelegationForExecution(t, db, input)
	second := admitDelegationForExecution(t, db, nextParentDelegation(t, db, input, "second-chat"))
	credential, err := db.AddFaceToken("delegation-operator", []protocol.FaceScope{
		protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeTasksCancel,
	})
	if err != nil {
		t.Fatal(err)
	}
	principal := strconv.FormatInt(credential.ID, 10)
	request := func(id string) (delegation.Record, error) {
		return db.CancelFaceDelegation(ctx, principal, "cancel-request", input.Parent.ConversationID, input.Parent.GroupID, id, time.Now())
	}
	if _, err := db.db.Exec(`CREATE TRIGGER fail_cancel_receipt BEFORE INSERT ON face_delegation_cancel_receipts
		BEGIN SELECT RAISE(ABORT, 'receipt unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := request(first.ID); err == nil {
		t.Fatal("missing cancel receipt did not roll back")
	}
	if record, err := db.GetDelegation(ctx, first.ID); err != nil || record.Status != delegation.StatusQueued ||
		!record.CancelRequestedAt.IsZero() || record.ReportID != "" {
		t.Fatalf("record after rollback = %+v, %v", record, err)
	}
	if _, err := db.db.Exec(`DROP TRIGGER fail_cancel_receipt`); err != nil {
		t.Fatal(err)
	}
	cancelled, err := request(first.ID)
	if err != nil || cancelled.Status != delegation.StatusCancelled || cancelled.ReportID == "" {
		t.Fatalf("first cancel = %+v, %v", cancelled, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	replay, err := request(first.ID)
	if err != nil || replay.ReportID != cancelled.ReportID || replay.Version != cancelled.Version ||
		!replay.CancelRequestedAt.Equal(cancelled.CancelRequestedAt) {
		t.Fatalf("reopened cancel replay = %+v, %v", replay, err)
	}
	if _, err := request(second.ID); !errors.Is(err, delegation.ErrConflict) {
		t.Fatalf("reopened cancel conflict = %v", err)
	}
	query := reports.Query{ConversationID: input.Parent.ConversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectDelegation}, Limit: 10}
	page, err := db.ListConversationReports(ctx, query)
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != cancelled.ReportID {
		t.Fatalf("cancel report uniqueness = %+v, %v", page, err)
	}
	query.DelegationGroupID = "another-group"
	query.After = cancelled.ReportID
	if _, err := db.ListConversationReports(ctx, query); !errors.Is(err, reports.ErrInvalidCursor) {
		t.Fatalf("delegation report cursor crossed group scope: %v", err)
	}
	_, encoded, err := encodeFaceScopes([]protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`UPDATE face_tokens SET scopes = ? WHERE id = ?`, encoded, credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := request(first.ID); !errors.Is(err, delegation.ErrForbidden) {
		t.Fatalf("receipt replay after scope revocation = %v", err)
	}
}
