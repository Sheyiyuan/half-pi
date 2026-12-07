package delegation

import (
	"errors"
	"testing"

	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

func TestDelegationDispatchKeepsHostScope(t *testing.T) {
	ctx := t.Context()
	if step, err := DispatchStep(ctx, "session", "hand"); err != nil || (step != StepBinding{}) {
		t.Fatalf("ordinary call inherited delegation context: %#v, %v", step, err)
	}
	workspace := corelifecycle.HashString("workspace")
	ctx = withWorker(ctx, Record{ID: "delegation", Parent: Parent{ConversationID: "session"},
		Grant: Grant{HandID: "hand", WorkspaceDigest: workspace}})
	if _, err := DispatchStep(ctx, "session", "hand"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("missing host sequence was accepted: %v", err)
	}
	ctx = WithStepSequence(ctx, 1)
	for _, input := range []struct{ conversationID, handID string }{
		{"other-session", "hand"}, {"session", "other-hand"}, {"session", ""},
	} {
		if _, err := DispatchStep(ctx, input.conversationID, input.handID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("unbound target %+v was accepted: %v", input, err)
		}
	}
	if step, err := DispatchStep(ctx, "session", "hand"); err != nil || step != (StepBinding{
		DelegationID: "delegation", Sequence: 1, WorkspaceDigest: workspace,
	}) {
		t.Fatalf("bound call = %#v, %v", step, err)
	}
}
