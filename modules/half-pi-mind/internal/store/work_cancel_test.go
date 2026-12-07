package store

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func TestWorkCancellationWhileDisabledReleasesQuota(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	first := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	completeWorkFixtureChild(t, db, first, delegation.EvidenceLog)
	second := queueWorkFixtureStep(t, db, input, record.ID, input.BaselineTaskID, allowed)
	paused, err := db.ControlWork(t.Context(), workControlRequest(readControlWork(t, db, record), "pause", work.ControlTakeover))
	if err != nil || paused.ControlState != work.ControlPaused {
		t.Fatalf("pause before disable: %+v, %v", paused, err)
	}
	input.RequestID = "second-work"
	admitTestWork(t, db, input)
	input.RequestID = "third-work"
	if _, err := db.AdmitWork(t.Context(), input); !errors.Is(err, work.ErrCapacity) {
		t.Fatalf("paused work should occupy capacity, got %v", err)
	}
	disabled := func(context.Context, string, string) bool { return false }
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, false, disabled); err != nil {
		t.Fatal(err)
	}
	if got := readControlWork(t, db, record); !reflect.DeepEqual(got, paused) {
		t.Fatalf("disabling admissions changed a healthy paused work: %+v", got)
	}
	req := workControlRequest(paused, "permanent-cancel", work.ControlCancel)
	got, err := db.ControlWork(t.Context(), req)
	if err != nil || got.Status != work.StatusCancelled || got.ControlState != "" ||
		!reflect.DeepEqual(got.Steps, paused.Steps) || got.Steps[1].Attempt.DelegationID != second.ID {
		t.Fatalf("cancel did not preserve completed steps or stop retry: %+v, %v", got, err)
	}
	if replay, err := db.ControlWork(t.Context(), req); err != nil || !reflect.DeepEqual(replay, got) {
		t.Fatalf("cancellation replay: %+v, %v", replay, err)
	}
	if _, err := db.ControlWork(t.Context(), workControlRequest(got, "never-resume", work.ControlResume)); !errors.Is(err, work.ErrStateChanged) {
		t.Fatalf("cancelled work resumed: %v", err)
	}
	requireWorkReport(t, db, got, reports.OutcomeCancelled)
	admitTestWork(t, db, input)
}

func TestWorkCancellationReconcilesRunningAfterReopen(t *testing.T) {
	for _, test := range []struct {
		name    string
		outcome delegation.Outcome
		want    work.Status
	}{
		{"confirmed", delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, work.StatusCancelled},
		{"unconfirmed", delegation.Outcome{Status: delegation.StatusInterrupted, Reason: delegation.ReasonCancellationUnconfirmed}, work.StatusInterrupted},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, input := newWorkFixture(t)
			record := admitTestWork(t, db, input)
			allowed := func(context.Context, string, string) bool { return true }
			queued := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
			child, err := db.ClaimDelegation(t.Context(), queued.ID, queued.Version, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			req := workControlRequest(readControlWork(t, db, record), "cancel-running", work.ControlCancel)
			cancelling, err := db.ControlWork(t.Context(), req)
			if err != nil || cancelling.Status != work.StatusRunning || cancelling.ControlState != work.ControlCancelling || cancelling.ReportID != "" {
				t.Fatalf("work completed before child authority: %+v, %v", cancelling, err)
			}
			if err := db.CheckDelegationEvidence(t.Context(), child); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel allowed further work evidence: %v", err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = New(db.path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if replay, err := db.ControlWork(t.Context(), req); err != nil || !reflect.DeepEqual(replay, cancelling) {
				t.Fatalf("cancellation intent did not survive reopening: %+v, %v", replay, err)
			}
			if _, err := db.FinishDelegation(t.Context(), child.ID, delegation.StatusRunning, test.outcome, time.Now()); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, false, allowed); err != nil {
					t.Fatal(err)
				}
			}
			got := readControlWork(t, db, record)
			if got.Status != test.want || got.ControlState != "" || got.Steps[0].Status != work.StepInterrupted || got.Steps[1].Attempt != nil {
				t.Fatalf("unexpected authoritative outcome: %+v", got)
			}
			requireWorkReport(t, db, got, reports.Outcome(test.want))
		})
	}
}

func TestWorkRevokedOwnerReconcilesPausedWhileDisabled(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	paused, err := db.ControlWork(t.Context(), workControlRequest(record, "pause-revoked", work.ControlTakeover))
	if err != nil || paused.ControlState != work.ControlPaused {
		t.Fatalf("pause before revocation: %+v, %v", paused, err)
	}
	owner, err := strconv.ParseInt(record.PrincipalID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RemoveFaceToken(owner); err != nil {
		t.Fatal(err)
	}
	allowed := func(context.Context, string, string) bool { return false }
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, false, allowed); err != nil {
		t.Fatal(err)
	}
	got := readControlWork(t, db, record)
	if got.Status != work.StatusCancelled || got.ControlState != "" || got.Steps[0].Status != work.StepSkipped {
		t.Fatalf("revoked paused work stranded: %+v", got)
	}
	requireWorkReport(t, db, got, reports.OutcomeCancelled)
	var audits int
	if err := db.db.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE action_kind = 'work_control' AND reason_code = 'permission_revoked'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit durable revocation once, got %d, %v", audits, err)
	}
}

func TestWorkRevocationRecordsIntentForRunningChild(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	allowed := func(context.Context, string, string) bool { return true }
	queued := queueWorkFixtureStep(t, db, input, record.ID, input.FailedTaskID, allowed)
	child, err := db.ClaimDelegation(t.Context(), queued.ID, queued.Version, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RemoveFaceTokenByLabel("work-owner"); err != nil {
		t.Fatal(err)
	}
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	got := readControlWork(t, db, record)
	if got.ControlState != work.ControlCancelling || got.Status != work.StatusRunning || got.ReportID != "" {
		t.Fatalf("revocation failed to persist an unconfirmed cancellation: %+v", got)
	}
	if current, err := db.GetDelegation(t.Context(), child.ID); err != nil || current.CancelRequestedAt.IsZero() {
		t.Fatalf("revocation missed the running child intent: %+v, %v", current, err)
	}
	if _, err := db.FinishDelegation(t.Context(), child.ID, delegation.StatusRunning, delegation.Outcome{
		Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.AdvanceWorkDelegations(t.Context(), time.Now(), 32, true, allowed); err != nil {
		t.Fatal(err)
	}
	got = readControlWork(t, db, record)
	if got.Status != work.StatusCancelled || got.ControlState != "" {
		t.Fatalf("revoked running work stranded after child stopped: %+v", got)
	}
	requireWorkReport(t, db, got, reports.OutcomeCancelled)
}

func TestWorkAdminCancellationAuditRollsBack(t *testing.T) {
	db, input := newWorkFixture(t)
	record := admitTestWork(t, db, input)
	if err := db.RemoveFaceTokenByLabel("work-owner"); err != nil {
		t.Fatal(err)
	}
	audit := ManagementAudit{Source: "offline_cli", Actor: "local-admin", RequestID: "admin-cancel"}
	if _, err := db.db.Exec(`CREATE TRIGGER reject_admin_cancel BEFORE INSERT ON management_audits
		WHEN NEW.operation = 'work.cancel' BEGIN SELECT RAISE(ABORT, 'audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CancelWorkAsAdmin(t.Context(), record.ID, audit); err == nil {
		t.Fatal("admin cancellation succeeded without its audit")
	}
	if got := readControlWork(t, db, record); !reflect.DeepEqual(got, record) {
		t.Fatalf("work changed after audit rollback: %+v", got)
	}
	if _, err := db.db.Exec(`DROP TRIGGER reject_admin_cancel`); err != nil {
		t.Fatal(err)
	}
	got, err := db.CancelWorkAsAdmin(t.Context(), record.ID, audit)
	if err != nil || got.Status != work.StatusCancelled || got.ControlState != "" {
		t.Fatalf("local admin could not cancel after revocation: %+v, %v", got, err)
	}
	if replay, err := db.CancelWorkAsAdmin(t.Context(), record.ID, audit); err != nil || !reflect.DeepEqual(replay, got) {
		t.Fatalf("local admin retry changed result: %+v, %v", replay, err)
	}
	requireWorkReport(t, db, got, reports.OutcomeCancelled)
}

func requireWorkReport(t *testing.T, db *Store, record work.Record, outcome reports.Outcome) {
	t.Helper()
	page, err := db.ListConversationReports(t.Context(), reports.Query{ConversationID: record.ConversationID,
		VisibleKinds: []reports.SubjectKind{reports.SubjectWork}, Limit: 5})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != record.ReportID || page.Reports[0].Outcome != outcome {
		t.Fatalf("work did not commit one authoritative report: %+v, %v", page, err)
	}
}
