package facegateway

import (
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/work"
)

func TestWorkCancelProjectionWithDisabledAdmissionAndLegacyClients(t *testing.T) {
	identity := protocol.FaceIdentity{ID: "1", Label: "owner", Scopes: []protocol.FaceScope{protocol.FaceScopeChat}}
	state := newGatewayTestConnection(1, identity)
	t.Cleanup(state.cancel)
	state.features = map[protocol.FaceFeature]struct{}{protocol.FaceFeatureWorkControl: {}}
	gateway := &Gateway{}
	item := work.Record{ID: "work", GroupID: "group", ConversationID: "conversation", PrincipalID: identity.ID,
		Version: 2, Status: work.StatusRunning, ControlState: work.ControlPaused}
	legacy := gateway.projectWork(t.Context(), state, identity, item, false)
	if legacy.CancelAllowed || legacy.ControlAllowed {
		t.Fatalf("legacy projection offered a control: %+v", legacy)
	}
	state.features[protocol.FaceFeatureWorkCancel] = struct{}{}
	current := gateway.projectWork(t.Context(), state, identity, item, false)
	if !current.CancelAllowed || current.ControlAllowed {
		t.Fatalf("owner cannot cancel a paused work when admission is disabled: %+v", current)
	}
	other := identity
	other.ID = "2"
	if view := gateway.projectWork(t.Context(), state, other, item, false); view.CancelAllowed {
		t.Fatalf("unrelated principal can cancel: %+v", view)
	}
	item.ControlState = work.ControlCancelling
	current = gateway.projectWork(t.Context(), state, identity, item, false)
	if current.ControlState != protocol.FaceWorkControlCancelling || current.CancelAllowed || current.ControlAllowed {
		t.Fatalf("incorrect negotiated in-flight cancellation: %+v", current)
	}
	delete(state.features, protocol.FaceFeatureWorkCancel)
	legacy = gateway.projectWork(t.Context(), state, identity, item, false)
	if legacy.ControlState != string(work.ControlStopping) || legacy.CancelAllowed || legacy.ControlAllowed {
		t.Fatalf("incorrect legacy in-flight cancellation: %+v", legacy)
	}
	item.Status, item.ControlState, item.ReportID = work.StatusCancelled, "", "report"
	legacy = gateway.projectWork(t.Context(), state, identity, item, false)
	if legacy.Status != string(work.StatusInterrupted) || legacy.ReportID != item.ReportID {
		t.Fatalf("incorrect legacy cancellation terminal: %+v", legacy)
	}
	report := reports.Report{ReportID: item.ReportID, SubjectKind: reports.SubjectWork, Outcome: reports.OutcomeCancelled}
	if legacy, current := projectReport(report, false), projectReport(report, true); legacy.Outcome != protocol.FaceReportOutcomeInterrupted ||
		current.Outcome != protocol.FaceReportOutcomeCancelled || legacy.ReportID != current.ReportID {
		t.Fatalf("incorrect cancellation report compatibility: legacy=%+v current=%+v", legacy, current)
	}
}
