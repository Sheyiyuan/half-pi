package delegation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func TestNormalizeRequestBounds(t *testing.T) {
	defaulted, err := (Request{Brief: " 查看构建结果 "}).normalize()
	if err != nil || defaulted.Brief != "查看构建结果" || defaulted.Budget != (Budget{
		ModelRequests: 4, EvidenceReads: 8, TimeoutMS: 90000, Tokens: 24000,
	}) {
		t.Fatalf("default delegation request = %+v, %v", defaulted, err)
	}
	reduced := Request{Brief: "查看构建结果", Budget: Budget{
		ModelRequests: 2, EvidenceReads: 3, TimeoutMS: 20000, Tokens: 8000,
	}}
	if actual, err := reduced.normalize(); err != nil || actual != reduced {
		t.Fatalf("reduced delegation request = %+v, %v", actual, err)
	}
	for _, request := range []Request{
		{Brief: " "}, {Brief: string([]byte{0xff})}, {Brief: strings.Repeat("界", MaxBriefBytes/3+1)},
		{Brief: "ok", Budget: Budget{ModelRequests: 5}}, {Brief: "ok", Budget: Budget{EvidenceReads: -1}},
		{Brief: "ok", Budget: Budget{TimeoutMS: 90001}}, {Brief: "ok", Budget: Budget{Tokens: 24001}},
	} {
		if _, err := request.normalize(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("out-of-bounds delegation request accepted: %v", err)
		}
	}
}

type noAdmission struct{}

func (noAdmission) AdmitDelegation(context.Context, Admission) (Record, error) {
	panic("unbound calls must not reach persistence")
}

func TestGrantFreezesSelectionAndRequiresHostDispatch(t *testing.T) {
	ids := []string{"feedfacecafebeef", "0123456789abcdef", "feedfacecafebeef"}
	ctx := requestctx.WithSource(t.Context(), corelifecycle.SourceFace)
	ctx = requestctx.WithPrincipalID(ctx, "face-principal")
	ctx = requestctx.WithRequestID(ctx, "chat-alias")
	ctx = requestctx.WithFaceChatCheckpoint(ctx, "client-request")
	withGrant := WithGrant(ctx, NewService(noAdmission{}), Grant{
		HandID: "build-hand", WorkspaceDigest: corelifecycle.HashString("workspace"), TaskIDs: ids,
	})
	ids[0] = "aaaaaaaaaaaaaaaa"
	selection := withGrant.Value(grantKey{}).(grantedAdmission).grant.TaskIDs
	if !slices.Equal(selection, []string{"0123456789abcdef", "feedfacecafebeef"}) {
		t.Fatalf("frozen selection = %v", selection)
	}
	if !HasGrant(withGrant) || HasCall(withGrant) {
		t.Fatal("selection without a call sequence should make the tool visible without authorizing execution")
	}
	for _, changed := range []context.Context{
		requestctx.WithRequestID(withGrant, "another-chat"), requestctx.WithPrincipalID(withGrant, "another-face"),
		requestctx.WithFaceChatCheckpoint(withGrant, "another-request"),
	} {
		if HasGrant(changed) {
			t.Fatal("selection escaped its parent Chat binding")
		}
	}
	version := executor.NewCatalog().Version()
	if HasCall(WithCallSequence(ctx, 1, version)) || HasCall(WithCallSequence(withGrant, 0, version)) {
		t.Fatal("an incomplete dispatch was authorized")
	}
	bound := WithCallSequence(withGrant, 1, version)
	if !HasCall(bound) {
		t.Fatal("missing bound host dispatch")
	}
	if _, err := Submit(bound, Request{Brief: "查看结果"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("call outside ToolRuntime returned %v", err)
	}
}
