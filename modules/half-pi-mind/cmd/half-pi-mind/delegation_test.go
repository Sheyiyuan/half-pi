package main

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestDelegationChildrenChecksOwnershipAndConfirmedStates(t *testing.T) {
	db, err := store.New(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	const sessionID, handID, runID = "session", "build-hand", "delegation-run"
	now := time.Now().UTC()
	if err := db.CreateRemoteRun(remoteexec.AuditRun{
		ID: runID, SessionID: sessionID, HandID: handID, Tool: "list_files", Status: protocol.RunCreated, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	children := delegationChildren{store: db}
	owned := delegation.Record{Parent: delegation.Parent{ConversationID: sessionID}, Grant: delegation.Grant{HandID: handID}}
	step := delegation.Step{Sequence: 1, RunID: runID}
	foreign := owned
	foreign.Grant.HandID = "other-hand"
	foreignSession := owned
	foreignSession.Parent.ConversationID = "other-session"
	for _, record := range []delegation.Record{foreign, foreignSession} {
		if state, err := children.Cancel(t.Context(), record, step); state != delegation.ChildUnknown || !errors.Is(err, delegation.ErrForbidden) {
			t.Fatalf("foreign cancellation state = %s, %v", state, err)
		}
	}
	if stopped, err := children.Observe(t.Context(), owned, step); err != nil || stopped != delegation.ChildStopped {
		t.Fatalf("unsent child state = %s, %v", stopped, err)
	}
	for _, transition := range []remoteexec.AuditTransition{
		{FromStatus: protocol.RunCreated, ToStatus: protocol.RunApproved},
		{FromStatus: protocol.RunApproved, ToStatus: protocol.RunSent},
		{FromStatus: protocol.RunSent, ToStatus: protocol.RunLost},
	} {
		transition.RunID, transition.At = runID, now
		if err := db.TransitionRemoteRun(transition); err != nil {
			t.Fatal(err)
		}
	}
	if state, err := children.Observe(t.Context(), owned, step); err != nil || state != delegation.ChildUnknown {
		t.Fatalf("lost dispatch must not confirm stop: %s, %v", state, err)
	}
}
