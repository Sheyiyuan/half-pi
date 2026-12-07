package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestDelegationApprovalParksAtomicallyAndReclaimsOnce(t *testing.T) {
	db := newTestStore(t)
	ctx := t.Context()
	input := seedDelegationAdmission(t, db, "approval-delegation", "approval-owner", "request")
	running := claimDelegationForApprovalTest(t, db, input)
	audit := delegationApprovalForTest(running, running.StartedAt.Add(time.Second))
	if _, err := db.db.Exec(`CREATE TRIGGER fail_approval_park BEFORE UPDATE ON delegations
		WHEN NEW.status = 'awaiting_approval' BEGIN SELECT RAISE(ABORT, 'injected suspension failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateApproval(audit); err == nil {
		t.Fatal("approval suspension succeeded despite a failed status transition")
	}
	if _, found, err := db.LookupApproval(audit.Request.ApprovalID); err != nil || found {
		t.Fatalf("approval survived rollback: found=%t, err=%v", found, err)
	}
	reread, err := db.GetDelegation(ctx, running.ID)
	if err != nil || reread.Status != delegation.StatusRunning || reread.Version != running.Version {
		t.Fatalf("delegation after rollback = %+v, %v", reread, err)
	}
	if _, err := db.db.Exec(`DROP TRIGGER fail_approval_park`); err != nil {
		t.Fatal(err)
	}
	parked := parkDelegationForApprovalTest(t, db, running, audit)
	stored, found, err := db.LookupApproval(parked.ApprovalID)
	if err != nil || !found || stored.Delegation != audit.Delegation || stored.Request.ArgsDigest != audit.Request.ArgsDigest {
		t.Fatalf("persisted approval binding = %+v, %v", stored, err)
	}
	blocker := claimDelegationForApprovalTest(t, db, nextParentDelegation(t, db, input, "blocker"))
	if _, err := db.ResumeDelegation(ctx, parked.ID, parked.ApprovalID, parked.Version, audit.CreatedAt); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("pending approval allowed resume: %v", err)
	}
	resolution := delegationResolutionForTest(audit, protocol.FaceApprovalAllowSession, audit.CreatedAt.Add(time.Second))
	if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); !errors.Is(err, delegation.ErrForbidden) {
		t.Fatalf("session approval eligible for delegation: %v", err)
	}
	resolution.Decision = protocol.FaceApprovalAllowOnce
	if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); err != nil {
		t.Fatal(err)
	}
	approved, err := db.GetDelegation(ctx, parked.ID)
	if err != nil || approved.Status != delegation.StatusAwaitingApproval || approved.Version != parked.Version+1 {
		t.Fatalf("approved delegation bypassed the slot or missed its version update: %+v, %v", approved, err)
	}
	if _, err := db.ResumeDelegation(ctx, approved.ID, approved.ApprovalID, approved.Version, resolution.ResolvedAt); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("approved delegation claimed an occupied Hand: %v", err)
	}
	completed := delegation.Outcome{Status: delegation.StatusSucceeded, Reason: delegation.ReasonCompleted}
	if _, err := db.FinishDelegation(ctx, blocker.ID, delegation.StatusRunning, completed, resolution.ResolvedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ResumeDelegation(ctx, approved.ID, "replacement-approval", approved.Version, resolution.ResolvedAt); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("unbound approval resumed a delegation: %v", err)
	}
	resumed, err := db.ResumeDelegation(ctx, approved.ID, approved.ApprovalID, approved.Version, resolution.ResolvedAt)
	if err != nil || resumed.Status != delegation.StatusRunning || !resumed.StartedAt.Equal(running.StartedAt) {
		t.Fatalf("resumed delegation = %+v, %v", resumed, err)
	}
	if _, err := db.ResumeDelegation(ctx, approved.ID, approved.ApprovalID, approved.Version, resolution.ResolvedAt); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("approval replay reused an occupied slot: %v", err)
	}
	duplicate := delegationApprovalForTest(resumed, resolution.ResolvedAt)
	if err := db.CreateApproval(duplicate); !errors.Is(err, delegation.ErrStateChanged) {
		t.Fatalf("a second approval for the same step was accepted: %v", err)
	}
	if _, found, err := db.LookupApproval(duplicate.Request.ApprovalID); err != nil || found {
		t.Fatalf("duplicate binding left an audit: found=%t, err=%v", found, err)
	}
}

func TestDelegationApprovalCancellationWinsBeforeResume(t *testing.T) {
	for _, approveFirst := range []bool{false, true} {
		name := "cancel-pending"
		if approveFirst {
			name = "cancel-approved"
		}
		t.Run(name, func(t *testing.T) {
			db := newTestStore(t)
			running := claimDelegationForApprovalTest(t, db, seedDelegationAdmission(t, db, "cancel-delegation", "cancel-owner", "request"))
			audit := delegationApprovalForTest(running, running.StartedAt.Add(time.Second))
			parked := parkDelegationForApprovalTest(t, db, running, audit)
			now := audit.CreatedAt.Add(time.Second)
			resolution := delegationResolutionForTest(audit, protocol.FaceApprovalAllowOnce, now)
			if approveFirst {
				if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); err != nil {
					t.Fatal(err)
				}
			}
			cancelled, err := db.RequestDelegationCancel(t.Context(), parked.Parent.ConversationID, parked.ID, now)
			if err != nil || cancelled.CancelRequestedAt.IsZero() {
				t.Fatalf("waiting cancellation did not commit: %+v, %v", cancelled, err)
			}
			if !approveFirst {
				if cancelled.Status != delegation.StatusAwaitingApproval {
					t.Fatalf("unconfirmed cancellation became terminal: %+v", cancelled)
				}
				if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); err != nil {
					t.Fatal(err)
				}
			}
			final, err := db.GetDelegation(t.Context(), parked.ID)
			if err != nil || final.Status != delegation.StatusCancelled || final.ReportID == "" {
				t.Fatalf("cancelled approval did not settle: %+v, %v", final, err)
			}
			if _, err := db.ResumeDelegation(t.Context(), final.ID, final.ApprovalID, final.Version, now); !errors.Is(err, delegation.ErrStateChanged) {
				t.Fatalf("cancelled delegation resumed: %v", err)
			}
			assertDelegationApprovalReports(t, db, final, "")
		})
	}
}

func TestDelegationApprovalRejectsRevokedFaceAtResolutionAndResume(t *testing.T) {
	db := newTestStore(t)
	running := claimDelegationForApprovalTest(t, db, seedDelegationAdmission(t, db, "revoke-delegation", "revoke-owner", "request"))
	audit := delegationApprovalForTest(running, running.StartedAt.Add(time.Second))
	parked := parkDelegationForApprovalTest(t, db, running, audit)
	withApproval := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeApprove}
	withoutApproval := []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}
	face, err := db.AddFaceToken("delegation-approver", withApproval)
	if err != nil {
		t.Fatal(err)
	}
	updateScopes := func(scopes []protocol.FaceScope) {
		t.Helper()
		_, encoded, err := encodeFaceScopes(scopes)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec(`UPDATE face_tokens SET scopes = ? WHERE id = ?`, encoded, face.ID); err != nil {
			t.Fatal(err)
		}
	}
	now := audit.CreatedAt.Add(time.Second)
	resolution := delegationResolutionForTest(audit, protocol.FaceApprovalAllowOnce, now)
	resolution.Actor = approval.Actor{ID: strconv.FormatInt(face.ID, 10), Label: face.Label, Source: "face"}
	updateScopes(withoutApproval)
	if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); !errors.Is(err, approval.ErrNotOwned) {
		t.Fatalf("revoked actor settled approval: %v", err)
	}
	stored, found, err := db.LookupApproval(parked.ApprovalID)
	if err != nil || !found || stored.Status != approval.StatusPending {
		t.Fatalf("revoked approval attempt left a decision: %+v, %v", stored, err)
	}
	updateScopes(withApproval)
	if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); err != nil {
		t.Fatal(err)
	}
	approved, err := db.GetDelegation(t.Context(), parked.ID)
	if err != nil {
		t.Fatal(err)
	}
	updateScopes(withoutApproval)
	terminal, err := db.ResumeDelegation(t.Context(), approved.ID, approved.ApprovalID, approved.Version, now)
	if err != nil || terminal.Status != delegation.StatusFailed || terminal.Reason != delegation.ReasonPermissionRevoked {
		t.Fatalf("revoked actor's old approval allowed resume: %+v, %v", terminal, err)
	}
	assertDelegationApprovalReports(t, db, terminal, "")
}

func TestDelegationApprovalWaitingQuotaIncludesOriginalPrincipalAndHasGlobalBound(t *testing.T) {
	db := newTestStore(t)
	var first delegation.Admission
	for index := range maxWaitingDelegations + 1 {
		input := seedDelegationAdmission(t, db, fmt.Sprintf("delegation-wait-%d", index), fmt.Sprintf("delegation-owner-%d", index), "request")
		if index == 0 {
			first = input
		}
		running := claimDelegationForApprovalTest(t, db, input)
		audit := delegationApprovalForTest(running, running.StartedAt.Add(time.Second))
		if index < maxWaitingDelegations {
			parkDelegationForApprovalTest(t, db, running, audit)
			continue
		}
		if err := db.CreateApproval(audit); !errors.Is(err, delegation.ErrQueueFull) {
			t.Fatalf("global approval waiting quota did not apply: %v", err)
		}
		unchanged, err := db.GetDelegation(t.Context(), running.ID)
		if err != nil || unchanged.Status != delegation.StatusRunning || unchanged.Version != running.Version {
			t.Fatalf("waiting quota failure released a still-running slot: %+v, %v", unchanged, err)
		}
	}
	admitDelegationForExecution(t, db, nextParentDelegation(t, db, first, "principal-second"))
	if _, err := db.AdmitDelegation(t.Context(), nextParentDelegation(t, db, first, "principal-third")); !errors.Is(err, delegation.ErrPrincipalQuota) {
		t.Fatalf("principal quota omitted parked delegations: %v", err)
	}
}

func TestDelegationApprovalExpiryRollbackAndRecovery(t *testing.T) {
	for _, mode := range []string{"expired-pending", "expired-approved", "recover-pending", "recover-approved", "recover-resumed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "state.db")
			db, err := New(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			running := claimDelegationForApprovalTest(t, db, seedDelegationAdmission(t, db, "recover-delegation", "recover-owner", "request"))
			audit := delegationApprovalForTest(running, running.StartedAt.Add(time.Second))
			parked := parkDelegationForApprovalTest(t, db, running, audit)
			approved := mode == "expired-approved" || mode == "recover-approved" || mode == "recover-resumed"
			if approved {
				resolution := delegationResolutionForTest(audit, protocol.FaceApprovalAllowOnce, audit.CreatedAt.Add(time.Second))
				if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); err != nil {
					t.Fatal(err)
				}
				parked, err = db.GetDelegation(ctx, parked.ID)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "recover-resumed" {
					parked, err = db.ResumeDelegation(ctx, parked.ID, parked.ApprovalID, parked.Version, resolution.ResolvedAt)
					if err != nil || parked.Status != delegation.StatusRunning {
						t.Fatalf("resume before restart = %+v, %v", parked, err)
					}
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = New(path)
			if err != nil {
				t.Fatal(err)
			}
			now := audit.Request.ExpiresAt.Add(time.Second)
			settle := func() error {
				switch mode {
				case "expired-pending":
					return db.FinishApproval(parked.ApprovalID, approval.StatusExpired, approval.Resolution{ResolvedAt: now})
				case "expired-approved":
					_, err := db.ResumeDelegation(ctx, parked.ID, parked.ApprovalID, parked.Version, now)
					return err
				case "recover-pending":
					_, err := db.RecoverApprovals(now)
					return err
				case "recover-approved":
					return db.RecoverDelegationApprovals(ctx, now)
				default:
					_, err := db.FinishDelegation(ctx, parked.ID, delegation.StatusRunning,
						delegation.Outcome{Status: delegation.StatusInterrupted, Reason: delegation.ReasonInterrupted}, now)
					return err
				}
			}
			injectApprovalReportFailure(t, db)
			if err := settle(); err == nil {
				t.Fatal("delegate terminal state was committed despite a report failure")
			}
			unchanged, err := db.GetDelegation(ctx, parked.ID)
			if err != nil || unchanged.Status != parked.Status || unchanged.Version != parked.Version || unchanged.ReportID != "" {
				t.Fatalf("terminal rollback = %+v, %v", unchanged, err)
			}
			stored, found, err := db.LookupApproval(parked.ApprovalID)
			wantAuditStatus := approval.StatusPending
			if approved {
				wantAuditStatus = approval.StatusResolved
			}
			if err != nil || !found || stored.Status != wantAuditStatus {
				t.Fatalf("approval rollback = %+v, %v", stored, err)
			}
			clearApprovalReportFailure(t, db)
			if err := settle(); err != nil {
				t.Fatal(err)
			}
			if err := db.RecoverDelegationApprovals(ctx, now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			terminal, err := db.GetDelegation(ctx, parked.ID)
			wantReason, wantReport := delegation.ReasonInterrupted, reports.OutcomeInterrupted
			if mode == "expired-pending" || mode == "expired-approved" {
				wantReason, wantReport = delegation.ReasonApprovalExpired, reports.OutcomeExpired
			}
			if err != nil || !terminal.Status.Terminal() || terminal.Reason != wantReason {
				t.Fatalf("recovered delegate terminal state = %+v, %v", terminal, err)
			}
			assertDelegationApprovalReports(t, db, terminal, wantReport)
		})
	}
}

func claimDelegationForApprovalTest(t *testing.T, db *Store, input delegation.Admission) delegation.Record {
	t.Helper()
	queued := admitDelegationForExecution(t, db, input)
	record, err := db.ClaimDelegation(t.Context(), queued.ID, queued.Version, queued.CreatedAt.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func delegationApprovalForTest(record delegation.Record, now time.Time) approval.AuditRecord {
	return approval.AuditRecord{
		Request: protocol.ApprovalRequest{
			ApprovalID: protocol.MustNewMsgID(), ConversationID: record.Parent.ConversationID, RequestID: record.Parent.ChatID,
			Tool: "read_task_log", Reason: "inspect the authorized task log", ArgsDigest: lifecycle.HashString("frozen args"), ExpiresAt: now.Add(time.Minute),
			Delegation: &protocol.DelegationApprovalBinding{DelegationID: record.ID, HandID: record.Grant.HandID, PolicyVersion: "v1", Step: 1},
		},
		Meta:       lifecycle.NewMeta(lifecycle.SourceMind).WithGroup(record.Parent.GroupID).WithPrincipal(record.Parent.PrincipalID),
		Delegation: approval.DelegationBinding{ID: record.ID, HandID: record.Grant.HandID, PolicyVersion: "v1", Step: 1},
		Status:     approval.StatusPending, CreatedAt: now,
	}
}

func parkDelegationForApprovalTest(t *testing.T, db *Store, running delegation.Record, audit approval.AuditRecord) delegation.Record {
	t.Helper()
	if err := db.CreateApproval(audit); err != nil {
		t.Fatal(err)
	}
	parked, err := db.GetDelegation(t.Context(), running.ID)
	if err != nil || parked.Status != delegation.StatusAwaitingApproval || parked.Version != running.Version+1 ||
		parked.ApprovalID != audit.Request.ApprovalID || !parked.ApprovalExpiresAt.Equal(audit.Request.ExpiresAt) {
		t.Fatalf("parked delegation = %+v, %v", parked, err)
	}
	return parked
}

func delegationResolutionForTest(audit approval.AuditRecord, decision protocol.FaceApprovalDecision, now time.Time) approval.Resolution {
	return approval.Resolution{ApprovalID: audit.Request.ApprovalID, ConversationID: audit.Request.ConversationID,
		Decision: decision, Actor: approval.Actor{ID: "repl", Source: "repl"}, ResolvedAt: now}
}

func assertDelegationApprovalReports(t *testing.T, db *Store, record delegation.Record, b6Outcome reports.Outcome) {
	t.Helper()
	page, err := db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: record.Parent.ConversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectDelegation}, Limit: 10,
	})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != record.ReportID ||
		page.Reports[0].Outcome != reports.Outcome(record.Status) {
		t.Fatalf("delegation terminal report = %+v, %v", page, err)
	}
	page, err = db.ListConversationReports(t.Context(), reports.Query{
		ConversationID: record.Parent.ConversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectApproval}, Limit: 10,
	})
	if err != nil || (b6Outcome == "" && len(page.Reports) != 0) ||
		(b6Outcome != "" && (len(page.Reports) != 1 || page.Reports[0].SubjectID != record.ApprovalID || page.Reports[0].Outcome != b6Outcome)) {
		t.Fatalf("B6 report after delegation approval = %+v, %v", page, err)
	}
}
