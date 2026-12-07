package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestDelegationApprovalReconcilesAfterBrokerRetriesExhausted(t *testing.T) {
	for _, test := range []struct {
		name   string
		status approval.Status
		result delegation.Outcome
		report reports.Outcome
	}{
		{"expired", approval.StatusExpired, delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonApprovalExpired}, reports.OutcomeExpired},
		{"cancelled", approval.StatusCancelled, delegation.Outcome{Status: delegation.StatusCancelled, Reason: delegation.ReasonCancelled}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 7*time.Second)
			defer stop()
			db := newTestStore(t)
			input := seedDelegationAdmission(t, db, "approval-reconcile", "reconcile-owner", "request")
			running := claimDelegationForApprovalTest(t, db, input)
			source := delegationApprovalForTest(running, running.StartedAt)
			probe := &approvalInvalidationProbe{Store: db, attempts: make(chan error, 8)}
			ttl := 200 * time.Millisecond
			if test.status == approval.StatusCancelled {
				ttl = time.Minute
			}
			broker, err := approval.New(approval.Config{Auditor: probe, TTL: ttl})
			if err != nil {
				t.Fatal(err)
			}
			defer broker.Close()
			requested := make(chan protocol.ApprovalRequest, 1)
			broker.Subscribe(func(request protocol.ApprovalRequest) { requested <- request }, nil)
			if _, err := db.db.Exec(`CREATE TRIGGER fail_expired_approval_report BEFORE INSERT ON conversation_reports
				BEGIN SELECT RAISE(ABORT, 'approval report write unavailable'); END`); err != nil {
				t.Fatal(err)
			}
			approvalCtx, cancelApproval := context.WithCancel(ctx)
			defer cancelApproval()
			finished := make(chan approval.Resolution, 1)
			go func() {
				finished <- broker.Confirm(approvalCtx, approval.Request{
					Meta: source.Meta, ConversationID: source.Request.ConversationID, RequestID: source.Request.RequestID,
					Tool: source.Request.Tool, Reason: source.Request.Reason, ArgsDigest: source.Request.ArgsDigest, Delegation: source.Delegation,
				})
			}()
			var request protocol.ApprovalRequest
			select {
			case request = <-requested:
			case <-ctx.Done():
				t.Fatal("approval did not enter the waiting state")
			}
			parked, err := db.GetDelegation(ctx, running.ID)
			if err != nil || parked.ApprovalState != delegation.ApprovalPending {
				t.Fatalf("parked delegation approval state = %q, %v", parked.ApprovalState, err)
			}
			if _, err := db.FinishDelegation(ctx, parked.ID, parked.Status,
				delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonApprovalExpired}, request.ExpiresAt.Add(-50*time.Millisecond)); !errors.Is(err, delegation.ErrStateChanged) {
				t.Fatalf("valid pending approval was invalidated: %v", err)
			}
			if test.status == approval.StatusCancelled {
				if _, err := db.RequestDelegationCancel(ctx, parked.Parent.ConversationID, parked.ID, time.Now()); err != nil {
					t.Fatal(err)
				}
				cancelApproval()
			}
			select {
			case resolution := <-finished:
				if resolution.Status != test.status {
					t.Fatalf("broker terminal state = %s, want %s", resolution.Status, test.status)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish invalidating the approval")
			}
			// 首次持久化和 Broker 的四次重试都失败后才恢复表写入。
			for range 5 {
				select {
				case attempt := <-probe.attempts:
					if attempt == nil {
						t.Fatal("approval write succeeded during injected failure")
					}
				case <-ctx.Done():
					t.Fatal("broker did not exhaust its invalidation retries")
				}
			}
			if pending, err := broker.Pending(parked.Parent.ConversationID); err != nil || len(pending) != 0 {
				t.Fatalf("broker still serves the invalidated approval: %v, %v", pending, err)
			}
			stored, found, err := db.LookupApproval(request.ApprovalID)
			if err != nil || !found || stored.Status != approval.StatusPending {
				t.Fatalf("fault did not leave the approval pending on disk: %+v, %v", stored, err)
			}
			admitDelegationForExecution(t, db, nextParentDelegation(t, db, input, "next"))
			third := nextParentDelegation(t, db, input, "third")
			if _, err := db.AdmitDelegation(ctx, third); !errors.Is(err, delegation.ErrPrincipalQuota) {
				t.Fatalf("stuck approval did not retain its quota before reconciliation: %v", err)
			}
			if _, err := db.db.Exec(`DROP TRIGGER fail_expired_approval_report`); err != nil {
				t.Fatal(err)
			}
			finishedAt := time.Now()
			terminal, err := db.FinishDelegation(ctx, parked.ID, parked.Status, test.result, finishedAt)
			if err != nil || terminal.Status != test.result.Status || terminal.Reason != test.result.Reason || terminal.ReportID == "" || terminal.ApprovalState != "" {
				t.Fatalf("reconciled terminal = %+v, %v", terminal, err)
			}
			assertDelegationApprovalReports(t, db, terminal, test.report)
			admitDelegationForExecution(t, db, third)
			if err := db.FinishApproval(request.ApprovalID, test.status, approval.Resolution{ResolvedAt: finishedAt.Add(time.Second)}); err != nil {
				t.Fatalf("delayed broker invalidation was not idempotent: %v", err)
			}
			stored, found, err = db.LookupApproval(request.ApprovalID)
			if err != nil || !found || stored.Status != test.status || stored.ResolvedAt.UnixMilli() != finishedAt.UnixMilli() {
				t.Fatalf("delayed retry changed approval audit: %+v, %v", stored, err)
			}
			assertDelegationApprovalReports(t, db, terminal, test.report)
		})
	}
}

type approvalInvalidationProbe struct {
	*Store
	attempts chan error
}

func (p *approvalInvalidationProbe) FinishApproval(id string, status approval.Status, resolution approval.Resolution) error {
	err := p.Store.FinishApproval(id, status, resolution)
	p.attempts <- err
	return err
}

func TestDelegationApprovalRestartsAfterSuccessfulRead(t *testing.T) {
	for _, decision := range []string{"allow", "succeeded"} {
		t.Run(decision, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "state.db")
			db, err := New(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			running := claimDelegationForApprovalTest(t, db, seedDelegationAdmission(t, db, "approval-recovery", "read-owner", "request"))
			audit := delegationApprovalForTest(running, running.StartedAt.Add(time.Second))
			parked := parkDelegationForApprovalTest(t, db, running, audit)
			now := audit.CreatedAt.Add(time.Second)
			resolution := delegationResolutionForTest(audit, protocol.FaceApprovalAllowOnce, now)
			if err := db.FinishApproval(parked.ApprovalID, approval.StatusResolved, resolution); err != nil {
				t.Fatal(err)
			}
			approved, err := db.GetDelegation(ctx, running.ID)
			if err != nil || approved.ApprovalState != delegation.ApprovalGranted {
				t.Fatalf("granted delegation approval state = %q, %v", approved.ApprovalState, err)
			}
			if _, err := db.ResumeDelegation(ctx, running.ID, approved.ApprovalID, approved.Version, now); err != nil {
				t.Fatal(err)
			}
			meta := lifecycle.NewMeta(lifecycle.SourceMind).WithRequest(running.ID).WithConversation(running.Parent.ConversationID)
			if err := db.AppendSecurityDecision(ctx, lifecycle.AuditMutation{
				Meta: meta, ActionKind: "tool", ResourceName: audit.Request.Tool, ApprovalID: approved.ApprovalID, Decision: decision,
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = New(path)
			if err != nil {
				t.Fatal(err)
			}
			scheduler := delegation.NewScheduler(db, nil, nil, nil)
			if err := scheduler.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			terminal, err := db.GetDelegation(ctx, running.ID)
			if err != nil || terminal.Status != delegation.StatusInterrupted {
				t.Fatalf("recovered terminal = %+v, %v", terminal, err)
			}
			wantApprovalReport := reports.OutcomeInterrupted
			if decision == "succeeded" {
				wantApprovalReport = ""
			}
			assertDelegationApprovalReports(t, db, terminal, wantApprovalReport)
		})
	}
}
