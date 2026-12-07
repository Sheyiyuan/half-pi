package lifecycle

import (
	"encoding/json"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
)

func TestHandDelegateNameRequiresOnlyRemoteApproval(t *testing.T) {
	catalog := coreexec.NewCatalog()
	catalog.MustRegister(coreexec.Tool{Name: delegation.ToolName, Check: func(json.RawMessage) (coreexec.Decision, string) {
		t.Error("a Hand delegate used the local delegate policy")
		return coreexec.DecisionAllow, ""
	}})
	approver := &countingApprover{decision: protocol.FaceApprovalAllowOnce}
	authorizer := NewMindAuthorizer("normal", nil, approver)
	authorizer.SetCatalog(catalog)
	runtime := coreexec.NewToolRuntimeWithCatalog(authorizer, nil, catalog)
	inv := coreexec.Invocation{
		Meta: corelifecycle.NewMeta(corelifecycle.SourceMind), Tool: delegation.ToolName,
		TargetNode: "hand", Args: json.RawMessage(`{"kind":"status"}`),
	}
	remote := coreexec.Tool{Name: delegation.ToolName}
	digest := func(frozen coreexec.FrozenInvocation) (string, error) { return frozen.ArgsDigest, nil }
	if prepared, outcome := runtime.PrepareExternal(t.Context(), inv, remote, digest); prepared != nil || outcome.DeliveryOutcome != corelifecycle.OutcomeDenied || approver.calls.Load() != 0 {
		t.Fatalf("Hand delegate without approval intent was accepted: %+v", outcome)
	}
	inv.ForceUserApproval = true
	prepared, outcome := runtime.PrepareExternal(t.Context(), inv, remote, digest)
	if prepared == nil || !prepared.Authorization().Allowed || approver.calls.Load() != 1 {
		t.Fatalf("Hand delegate with explicit approval was rejected: %+v", outcome)
	}
}
