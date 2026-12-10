package lifecycle

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
)

type expiredApprover struct{}

func (expiredApprover) Confirm(_ context.Context, _ approval.Request) approval.Resolution {
	return approval.Resolution{
		ApprovalID: "appr-expired-1",
		Status:     approval.StatusExpired,
		Reason:     "approval timed out",
	}
}

func TestAuthorizerDistinguishesApprovalExpiredFromUserDenied(t *testing.T) {
	catalog := coreexec.NewCatalog()
	if err := catalog.Register(coreexec.Tool{
		Name:           "publish_file",
		DefaultConfirm: true,
		Parameters: &coreexec.ObjectSchema{
			Properties: []coreexec.PropertySchema{{Name: "path", Type: "string", Review: coreexec.ReviewInclude}},
			Required:   []string{"path"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	auth := NewMindAuthorizer("normal", security.New(), expiredApprover{})
	auth.SetCatalog(catalog)
	res := auth.Authorize(context.Background(), coreexec.FrozenInvocation{
		Tool: "publish_file",
		Args: json.RawMessage(`{"path":"out.pdf"}`),
	})
	if res.Allowed {
		t.Fatalf("expected denied authorization on expiry, got %+v", res)
	}
	if res.ReasonCode != "approval_expired" {
		t.Fatalf("ReasonCode = %q, want approval_expired", res.ReasonCode)
	}
	if !strings.Contains(res.Reason, "approval_expired") {
		t.Fatalf("Reason = %q, want timeout message containing approval_expired", res.Reason)
	}
}
