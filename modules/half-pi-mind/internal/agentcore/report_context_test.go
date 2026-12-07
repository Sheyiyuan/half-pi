package agentcore

import (
	"context"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func TestModelReportProjectionUsesActualRemainingRequestBudget(t *testing.T) {
	core, ctx, _ := modelReportTestCore(t)
	meta := core.newChatMeta(ctx)
	supplemented, err := core.preflightModelRequest(ctx, meta)
	if err != nil {
		t.Fatal(err)
	}
	if len(supplemented.reports.audit.Reports) != reports.MaxModelContextReports ||
		len(supplemented.request.System)-len(supplemented.reports.baseSystem) > modelReportContextBytes ||
		!strings.Contains(supplemented.request.System, `"has_more":true`) {
		t.Fatalf("report projection length/count = %d/%d", len(supplemented.request.System), len(supplemented.reports.audit.Reports))
	}
	base, err := core.preflightModelRequest(context.WithValue(ctx, chatReportSelectionKey{}, nil), meta)
	if err != nil {
		t.Fatal(err)
	}
	if supplemented.fingerprint.SystemDigest == base.fingerprint.SystemDigest || supplemented.fingerprint.MessageDigest != base.fingerprint.MessageDigest {
		t.Fatalf("report block should change only the system fingerprint: %+v vs %+v", supplemented.fingerprint, base.fingerprint)
	}
	environment, err := core.CompactEnvironmentSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	compactRequest, err := environment.BuildRequest(ctx, nil, nil)
	if err != nil || compactRequest.System != supplemented.request.System || len(compactRequest.Messages) != 0 {
		t.Fatalf("Compact context disagrees with the model request: %v", err)
	}
	core.SetCompactRuntime(compact.RuntimeConfig{MainContextWindow: base.estimated, MainMaxTokens: 64}, nil)
	fitted, err := core.preflightModelRequest(ctx, meta)
	if err != nil {
		t.Fatal(err)
	}
	if fitted.estimated > base.estimated || fitted.reports.audit.Version != 0 || fitted.request.System != base.request.System {
		t.Fatalf("report block exceeded remaining model budget: %+v", fitted.reports.audit)
	}
}

func TestModelReportRevocationInvalidatesPreparedRequest(t *testing.T) {
	core, ctx, access := modelReportTestCore(t)
	meta := core.newChatMeta(ctx)
	prepared, err := core.preflightModelRequest(ctx, meta)
	if err != nil {
		t.Fatal(err)
	}
	if !core.modelReportContextUnchanged(ctx, prepared) {
		t.Fatal("report context did not match original scopes")
	}
	access.FaceScopes = []protocol.FaceScope{protocol.FaceScopeSessionsRead}
	if err := core.admitModelRequest(ctx, meta, prepared); err == nil {
		t.Fatal("prepared request retained revoked report access")
	}
	narrowed, err := core.preflightModelRequest(ctx, meta)
	if err != nil {
		t.Fatal(err)
	}
	if narrowed.reports.audit.Version != 0 || narrowed.fingerprint.SystemDigest == prepared.fingerprint.SystemDigest {
		t.Fatalf("revocation did not remove reports from model request: %+v", narrowed.reports.audit)
	}
}

func TestDisabledModelReportContextSkipsReportAccessAndInjection(t *testing.T) {
	core, ctx, _ := modelReportTestCore(t)
	core.SetContextEvidenceControls(false, true)
	ctx = requestctx.WithAccess(ctx, func(context.Context) (requestctx.Access, error) {
		t.Fatal("disabled model report context looked up report access")
		return requestctx.Access{}, nil
	})
	ctx, err := core.freezeChatReports(ctx, "read the last report", "read the last report")
	if err != nil {
		t.Fatal(err)
	}
	request, err := core.preflightModelRequest(ctx, core.newChatMeta(ctx))
	if err != nil || request.reports.audit.Version != 0 || strings.Contains(request.request.System, reportContextPrefix) {
		t.Fatalf("disabled report projection was sent: %v", err)
	}
}

func modelReportTestCore(t *testing.T) (*Core, context.Context, *requestctx.Access) {
	t.Helper()
	db, sessionID := newContextTestStore(t)
	core, err := New(&captureProvider{}, &stubExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	session, err := db.GetSession(sessionID)
	if err != nil || session == nil {
		t.Fatalf("read test session: %v", err)
	}
	access := &requestctx.Access{ConversationID: sessionID, GroupID: session.GroupID, PrincipalID: "face-principal",
		FaceScopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead}}
	ctx := requestctx.WithAccess(t.Context(), func(context.Context) (requestctx.Access, error) { return *access, nil })
	var candidates []reports.Report
	for range reports.MaxModelContextReports + 1 {
		candidates = append(candidates, reports.Report{ReportID: protocol.MustNewMsgID(), ConversationID: sessionID,
			SubjectKind: reports.SubjectTask, Outcome: reports.OutcomeSucceeded})
	}
	return core, context.WithValue(ctx, chatReportSelectionKey{}, chatReportSelection{
		conversationID: sessionID, groupID: session.GroupID, page: reports.Page{Reports: candidates},
		kinds: []reports.SubjectKind{reports.SubjectTask},
	}), access
}
