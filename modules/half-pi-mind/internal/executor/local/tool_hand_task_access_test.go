package local

import (
	"context"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func TestFaceModelTaskEvidenceUsesCurrentScopeAndDetailMode(t *testing.T) {
	ctx := requestctx.WithSource(t.Context(), "face")
	if canReadModelTask(ctx, "conversation", false) {
		t.Fatal("Face Chat without an authenticated access source could read task evidence")
	}
	access := requestctx.Access{ConversationID: "conversation", GroupID: "group", PrincipalID: "face",
		FaceScopes:     []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead},
		ToolDetailMode: protocol.FaceDetailModeSummary}
	ctx = requestctx.WithAccess(ctx, func(context.Context) (requestctx.Access, error) { return access, nil })
	if !canReadModelTask(ctx, "conversation", false) || canReadModelTask(ctx, "conversation", true) || canReadModelTask(ctx, "another", false) {
		t.Fatal("summary-only authorization widened the evidence read")
	}
	access.ToolDetailMode = protocol.FaceDetailModeTransparent
	if !canReadModelTask(ctx, "conversation", true) {
		t.Fatal("transparent authorization did not permit the evidence read")
	}
	access.FaceScopes = []protocol.FaceScope{protocol.FaceScopeSessionsRead}
	if canReadModelTask(ctx, "conversation", false) || canReadModelTask(ctx, "conversation", true) {
		t.Fatal("task scope revocation did not remove evidence access")
	}
}
