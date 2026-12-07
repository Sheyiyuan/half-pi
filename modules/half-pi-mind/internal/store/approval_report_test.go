package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func TestApprovalReportRetriesTogetherWithExpiredAudit(t *testing.T) {
	s := newTestStore(t)
	const conversationID = "approval-report-expired"
	createApprovalTestSession(t, s, conversationID)
	injectApprovalReportFailure(t, s)
	broker := newApprovalReportBroker(t, s, 30*time.Millisecond)
	reportUpdates := make(chan reports.Report, 2)
	t.Cleanup(s.SubscribeConversationReports(func(value reports.Report) { reportUpdates <- value }))

	pending, confirmed := beginApprovalReportTest(t, broker, context.Background(), conversationID)
	if resolution := awaitApprovalReportTest(t, confirmed); resolution.Allowed() {
		t.Fatalf("expired approval unexpectedly allowed tool execution: %+v", resolution)
	}
	if _, err := broker.Resolve(pending.ApprovalID, approval.Actor{ID: "operator", Source: "face"}, protocol.FaceApprovalAllowOnce, "", approval.ResolveHooks{}); !errors.Is(err, approval.ErrExpired) {
		t.Fatalf("expired approval can still be resolved: %v", err)
	}
	audit, found, err := s.LookupApproval(pending.ApprovalID)
	if err != nil || !found || audit.Status != approval.StatusPending {
		t.Fatalf("audit was not rolled back after report write failed: %+v, %t, %v", audit, found, err)
	}
	select {
	case report := <-reportUpdates:
		t.Fatalf("failed transaction announced a report: %+v", report)
	default:
	}

	clearApprovalReportFailure(t, s)
	var report reports.Report
	select {
	case report = <-reportUpdates:
	case <-time.After(3 * time.Second):
		t.Fatal("pending report insertion was not retried")
	}
	wantEvidence := []reports.EvidenceRef{{Kind: reports.EvidenceChat, ID: pending.RequestID}, {Kind: reports.EvidenceRun, ID: pending.RunID}}
	if report.SubjectID != pending.ApprovalID || report.Outcome != reports.OutcomeExpired || !report.NeedsAction ||
		!slices.Equal(report.Evidence, wantEvidence) || report.ReportID == "" || report.FinishedAt.Before(pending.ExpiresAt.Truncate(time.Millisecond)) {
		t.Fatalf("persisted expiration report = %+v", report)
	}
	audit, found, err = s.LookupApproval(pending.ApprovalID)
	if err != nil || !found || audit.Status != approval.StatusExpired || !audit.ResolvedAt.Equal(report.FinishedAt) {
		t.Fatalf("report was announced without committed audit: %+v, %t, %v", audit, found, err)
	}
	if err := s.FinishApproval(pending.ApprovalID, approval.StatusExpired, approval.Resolution{ResolvedAt: time.Now()}); err == nil {
		t.Fatal("repeated expiration updated terminal audit")
	}
	page, err := s.ListConversationReports(context.Background(), reports.Query{
		ConversationID: conversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectApproval}, Limit: 2,
	})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != report.ReportID {
		t.Fatalf("durable reports = %+v, %v", page, err)
	}
}

func TestApprovalReportsDistinguishShutdownFromRequestCancellation(t *testing.T) {
	s := newTestStore(t)
	const conversationID = "approval-report-shutdown"
	createApprovalTestSession(t, s, conversationID)
	broker := newApprovalReportBroker(t, s, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled, cancelledResolution := beginApprovalReportTest(t, broker, ctx, conversationID)
	cancel()
	if resolution := awaitApprovalReportTest(t, cancelledResolution); resolution.CancellationCause != "" || resolution.Allowed() {
		t.Fatalf("user cancellation resolution = %+v", resolution)
	}
	interrupted, interruptedResolution := beginApprovalReportTest(t, broker, context.Background(), conversationID)
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	if resolution := awaitApprovalReportTest(t, interruptedResolution); resolution.CancellationCause != approval.CancellationProcessInterrupted || resolution.Allowed() {
		t.Fatalf("interrupted approval resolution = %+v", resolution)
	}
	page, err := s.ListConversationReports(context.Background(), reports.Query{
		ConversationID: conversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectApproval}, Limit: 2,
	})
	if err != nil || len(page.Reports) != 1 || page.Reports[0].Outcome != reports.OutcomeInterrupted ||
		page.Reports[0].SubjectID != interrupted.ApprovalID || !page.Reports[0].NeedsAction {
		t.Fatalf("reports for %s, %s = %+v, %v", cancelled.ApprovalID, interrupted.ApprovalID, page, err)
	}
}

func createApprovalTestSession(t *testing.T, s *Store, conversationID string) {
	t.Helper()
	group, err := s.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(group.ID, conversationID); err != nil {
		t.Fatal(err)
	}
}

func newApprovalReportBroker(t *testing.T, s *Store, ttl time.Duration) *approval.Broker {
	t.Helper()
	broker, err := approval.New(approval.Config{Auditor: s, TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	return broker
}

func beginApprovalReportTest(t *testing.T, broker *approval.Broker, ctx context.Context, conversationID string) (protocol.ApprovalRequest, <-chan approval.Resolution) {
	t.Helper()
	pending := make(chan protocol.ApprovalRequest, 1)
	stop := broker.Subscribe(func(request protocol.ApprovalRequest) { pending <- request }, nil)
	defer stop()
	result := make(chan approval.Resolution, 1)
	go func() {
		result <- broker.Confirm(ctx, approval.Request{
			ConversationID: conversationID, RequestID: "request", RunID: "run",
			Tool: "exec_command", Reason: "requires approval", ArgsDigest: "sha256:args",
		})
	}()
	select {
	case request := <-pending:
		return request, result
	case <-time.After(3 * time.Second):
		t.Fatal("broker did not publish an approval request")
		return protocol.ApprovalRequest{}, nil
	}
}

func awaitApprovalReportTest(t *testing.T, resolutions <-chan approval.Resolution) approval.Resolution {
	t.Helper()
	select {
	case resolution := <-resolutions:
		return resolution
	case <-time.After(3 * time.Second):
		t.Fatal("broker did not finish approval")
		return approval.Resolution{}
	}
}

func injectApprovalReportFailure(t *testing.T, s *Store) {
	t.Helper()
	_, err := s.db.Exec(`CREATE TRIGGER fail_approval_report BEFORE INSERT ON conversation_reports
		WHEN NEW.subject_kind = 'approval' BEGIN SELECT RAISE(ABORT, 'injected report failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
}

func clearApprovalReportFailure(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.Exec(`DROP TRIGGER fail_approval_report`); err != nil {
		t.Fatal(err)
	}
}
