package store

import (
	"errors"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestDelegationResultCommitRevalidatesEvidenceAndPrincipal(t *testing.T) {
	for _, condition := range []string{"status", "legacy-log", "revoked"} {
		t.Run(condition, func(t *testing.T) {
			ctx := t.Context()
			db := newTestStore(t)
			input := seedDelegationAdmission(t, db, "result-conversation", "result-face", "result-request")
			queued := admitDelegationForExecution(t, db, input)
			at := queued.CreatedAt.Add(time.Second)
			running, err := db.ClaimDelegation(ctx, queued.ID, queued.Version, at)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.CheckDelegationEvidence(ctx, running); err != nil {
				t.Fatal(err)
			}
			ref := delegation.EvidenceRef{TaskID: input.Grant.TaskIDs[0], Kind: delegation.EvidenceStatus}
			want := delegation.ReasonCompleted
			switch condition {
			case "legacy-log":
				ref.Kind, ref.Limit = delegation.EvidenceLog, 24
				want = delegation.ReasonEvidenceUnavailable
			case "revoked":
				if _, err := db.db.Exec(`DELETE FROM face_tokens WHERE id = ?`, running.Parent.PrincipalID); err != nil {
					t.Fatal(err)
				}
				if err := db.CheckDelegationEvidence(ctx, running); !errors.Is(err, delegation.ErrForbidden) {
					t.Fatalf("evidence check after revocation: %v", err)
				}
				want = delegation.ReasonPermissionRevoked
			}
			outcome := delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted,
				Result: &delegation.Result{Summary: "status confirmed; token=example-secret", Evidence: []delegation.EvidenceRef{ref}, ReadEvidence: []delegation.EvidenceRef{ref}}}
			if _, err := db.FinishDelegation(ctx, running.ID, delegation.StatusRunning, outcome, at.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			stored, err := db.GetDelegation(ctx, running.ID)
			if err != nil || stored.Reason != want || stored.ReportID == "" {
				t.Fatalf("stored terminal: %+v, %v", stored, err)
			}
			page, err := db.ListConversationReports(ctx, reports.Query{ConversationID: input.Parent.ConversationID,
				VisibleKinds: []reports.SubjectKind{reports.SubjectDelegation}, Limit: 2})
			if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != stored.ReportID {
				t.Fatalf("terminal report: %+v, %v", page, err)
			}
			if want == delegation.ReasonCompleted {
				if stored.Result == nil || stored.Result.Summary != "status confirmed; token=<redacted>" ||
					len(page.Reports[0].Evidence) != 1 || page.Reports[0].Evidence[0].Kind != reports.EvidenceTaskStatus {
					t.Fatalf("result or status reference missing: %+v, %+v", stored.Result, page.Reports)
				}
			} else if stored.Result != nil || len(page.Reports[0].Evidence) != 0 || stored.Status != delegation.StatusFailed {
				t.Fatalf("out-of-scope result persisted: %+v, %+v", stored, page.Reports)
			}
		})
	}
}
