package facegateway

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

func visibleReportSubject(identity protocol.FaceIdentity, kind protocol.FaceReportSubjectKind) bool {
	if !hasScope(identity, protocol.FaceScopeSessionsRead) {
		return false
	}
	switch kind {
	case protocol.FaceReportSubjectTask, protocol.FaceReportSubjectDelegation, protocol.FaceReportSubjectRuleTrigger, protocol.FaceReportSubjectWork:
		return hasScope(identity, protocol.FaceScopeTasksRead)
	case protocol.FaceReportSubjectApproval:
		return hasScope(identity, protocol.FaceScopeApprove)
	default:
		return false
	}
}

func visibleReportSubjects(identity protocol.FaceIdentity, delegations, ruleReports, works bool) []reports.SubjectKind {
	var kinds []reports.SubjectKind
	for _, kind := range []protocol.FaceReportSubjectKind{protocol.FaceReportSubjectTask, protocol.FaceReportSubjectApproval} {
		if visibleReportSubject(identity, kind) {
			kinds = append(kinds, reports.SubjectKind(kind))
		}
	}
	if delegations && visibleReportSubject(identity, protocol.FaceReportSubjectDelegation) {
		kinds = append(kinds, reports.SubjectDelegation)
	}
	if ruleReports && visibleReportSubject(identity, protocol.FaceReportSubjectRuleTrigger) {
		kinds = append(kinds, reports.SubjectRuleTrigger)
	}
	if works && visibleReportSubject(identity, protocol.FaceReportSubjectWork) {
		kinds = append(kinds, reports.SubjectWork)
	}
	return kinds
}

func (g *Gateway) handleReportList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceReportList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureReports) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) || !g.requireConversation(state, meta) {
		return
	}
	kinds := visibleReportSubjects(identity, g.connectionHasFeature(state, protocol.FaceFeatureDelegations),
		g.connectionHasFeature(state, protocol.FaceFeatureRuleReports), g.connectionHasFeature(state, protocol.FaceFeatureWork))
	if len(kinds) == 0 {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "report subject scope is required", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationReportList, 0) {
		return
	}
	limit := request.Limit
	if limit == 0 {
		limit = protocol.DefaultFaceReportListLimit
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	defer cancel()
	includeRuleDelegations := g.connectionHasFeature(state, protocol.FaceFeatureRuleAnalysis)
	page, err := g.store.ListConversationReports(ctx, reports.Query{
		ConversationID: request.ConversationID, VisibleKinds: kinds, DelegationGroupID: g.conversations.GroupID(),
		RuleGroupID: g.conversations.GroupID(), IncludeRuleDelegations: includeRuleDelegations,
		WorkGroupID: g.conversations.GroupID(),
		Before:      request.Before, After: request.After, Limit: limit,
	})
	if errors.Is(err, reports.ErrInvalidCursor) {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInvalidRequest, "invalid report cursor")
		return
	}
	if err != nil {
		g.sendCommandFailure(state, meta, err, protocol.FaceErrorInternal, "conversation reports are unavailable")
		return
	}
	transparent := identity.Profile != protocol.FaceProfileObserver && g.connectionDetailMode(state) == protocol.FaceDetailModeTransparent
	for i := range page.Reports {
		if page.Reports[i].SubjectKind == reports.SubjectDelegation {
			g.filterDelegationReportEvidence(ctx, identity, &page.Reports[i], includeRuleDelegations, transparent)
		}
	}
	if (includeRuleDelegations || slices.Contains(kinds, reports.SubjectWork)) && !g.recheckReportAccess(state, meta, identity, kinds, transparent) {
		return
	}
	result, err := fitReportPage(meta, page, request.After != "", g.connectionHasFeature(state, protocol.FaceFeatureWorkCancel))
	if err == nil {
		err = g.sendHistoryResult(state, meta, protocol.FaceOperationReportList, result)
	}
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation report projection failed")
	}
}

func (g *Gateway) recheckReportAccess(state *connection, meta protocol.FaceCommandMeta, identity protocol.FaceIdentity, kinds []reports.SubjectKind, transparent bool, extraScopes ...protocol.FaceScope) bool {
	current, err := g.store.FaceIdentityByLabel(state.peer.ID)
	if err != nil {
		g.sendCommandFailure(state, meta, err, protocol.FaceErrorInternal, "Face identity lookup failed")
		return false
	}
	if current == nil || current.ID != identity.ID || current.ID != state.peer.PrincipalID {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorUnauthorized, "Face identity is no longer authorized")
		return false
	}
	if slices.ContainsFunc(kinds, func(kind reports.SubjectKind) bool {
		return !visibleReportSubject(*current, protocol.FaceReportSubjectKind(kind))
	}) || slices.ContainsFunc(extraScopes, func(scope protocol.FaceScope) bool { return !hasScope(*current, scope) }) ||
		transparent && (current.Profile == protocol.FaceProfileObserver || g.connectionDetailMode(state) != protocol.FaceDetailModeTransparent) ||
		hasScope(identity, protocol.FaceScopeRunsRead) && !hasScope(*current, protocol.FaceScopeRunsRead) {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorForbidden, "report access changed")
		return false
	}
	return true
}

func fitReportPage(meta protocol.FaceCommandMeta, page reports.Page, newer, workCancel bool) (protocol.FaceReportListResult, error) {
	result := protocol.FaceReportListResult{Reports: make([]protocol.FaceReport, len(page.Reports)), HasMore: page.HasMore}
	for i, report := range page.Reports {
		result.Reports[i] = projectReport(report, workCancel)
	}
	for len(result.Reports) > 0 {
		result.NewerCursor = result.Reports[len(result.Reports)-1].ReportID
		if !newer && result.HasMore {
			result.OlderCursor = result.Reports[0].ReportID
		}
		payload, err := historyResult(meta, result)
		if err != nil {
			return protocol.FaceReportListResult{}, err
		}
		size, err := historyJSONSize(payload)
		if err != nil {
			return protocol.FaceReportListResult{}, err
		}
		if size <= faceHistoryBudget {
			return result, nil
		}
		if len(result.Reports) == 1 {
			return protocol.FaceReportListResult{}, errFaceHistoryBudget
		}
		result.HasMore = true
		if newer {
			result.Reports = result.Reports[:len(result.Reports)-1]
		} else {
			result.Reports = result.Reports[1:]
		}
	}
	return result, nil
}

func projectReport(report reports.Report, workCancel bool) protocol.FaceReport {
	evidence := make([]protocol.FaceReportEvidenceRef, len(report.Evidence))
	for i, ref := range report.Evidence {
		evidence[i] = protocol.FaceReportEvidenceRef{Kind: protocol.FaceReportEvidenceKind(ref.Kind), ID: ref.ID}
	}
	outcome := protocol.FaceReportOutcome(report.Outcome)
	if report.SubjectKind == reports.SubjectWork && outcome == protocol.FaceReportOutcomeCancelled && !workCancel {
		outcome = protocol.FaceReportOutcomeInterrupted
	}
	return protocol.FaceReport{
		ReportID: report.ReportID, SubjectID: report.SubjectID, SubjectKind: protocol.FaceReportSubjectKind(report.SubjectKind),
		ReportKind: protocol.FaceReportKind(report.ReportKind), Outcome: outcome,
		NeedsAction: report.NeedsAction, Evidence: evidence, CreatedAt: report.CreatedAt, FinishedAt: report.FinishedAt,
	}
}

// PublishReportChanged 将已提交报告投影为受权限约束的补查提示。
func (g *Gateway) PublishReportChanged(report reports.Report) {
	session, err := g.store.GetSession(report.ConversationID)
	if err != nil || session == nil || session.GroupID != g.conversations.GroupID() {
		return
	}
	var ruleDelegation bool
	switch report.SubjectKind {
	case reports.SubjectDelegation:
		ctx, cancel := context.WithTimeout(context.Background(), taskQueryTimeout)
		defer cancel()
		record, err := g.store.GetFaceDelegation(ctx, report.ConversationID, session.GroupID, report.SubjectID, true)
		if err != nil {
			return
		}
		ruleDelegation = record.RuleOrigin != nil
	case reports.SubjectRuleTrigger:
		ctx, cancel := context.WithTimeout(context.Background(), taskQueryTimeout)
		defer cancel()
		trigger, err := g.store.GetRuleTrigger(ctx, report.SubjectID)
		if err != nil || trigger.ConversationID != report.ConversationID || trigger.GroupID != session.GroupID {
			return
		}
	case reports.SubjectWork:
		ctx, cancel := context.WithTimeout(context.Background(), taskQueryTimeout)
		defer cancel()
		item, err := g.store.GetWork(ctx, report.ConversationID, report.SubjectID)
		if err != nil || item.GroupID != session.GroupID || item.ReportID != report.ReportID {
			return
		}
	}
	g.publish(domainEvent{
		conversationID: report.ConversationID, typ: protocol.FaceEventReportChanged,
		source: "report", message: "Conversation report available",
		data:           protocol.FaceReportChangedEventData{ReportID: report.ReportID, SubjectKind: protocol.FaceReportSubjectKind(report.SubjectKind)},
		ruleDelegation: ruleDelegation,
	})
}

func (g *Gateway) matchesReportLocked(state *connection, event domainEvent) bool {
	data, ok := event.data.(protocol.FaceReportChangedEventData)
	if !ok {
		return false
	}
	if _, negotiated := state.features[protocol.FaceFeatureReports]; !negotiated || !visibleReportSubject(state.identity, data.SubjectKind) {
		return false
	}
	if _, delegated := state.features[protocol.FaceFeatureDelegations]; data.SubjectKind == protocol.FaceReportSubjectDelegation && !delegated {
		return false
	}
	if _, negotiated := state.features[protocol.FaceFeatureRuleReports]; data.SubjectKind == protocol.FaceReportSubjectRuleTrigger && !negotiated {
		return false
	}
	if _, negotiated := state.features[protocol.FaceFeatureWork]; data.SubjectKind == protocol.FaceReportSubjectWork && !negotiated {
		return false
	}
	if _, negotiated := state.features[protocol.FaceFeatureRuleAnalysis]; event.ruleDelegation && !negotiated {
		return false
	}
	identity, err := g.store.FaceIdentityByLabel(state.peer.ID)
	return err == nil && identity != nil && identity.ID == state.peer.PrincipalID && visibleReportSubject(*identity, data.SubjectKind)
}

func (g *Gateway) filterDelegationReportEvidence(ctx context.Context, identity protocol.FaceIdentity, report *reports.Report, includeRule, transparent bool) {
	evidence := report.Evidence
	report.Evidence = nil
	report.NeedsAction = report.Outcome == reports.OutcomeFailed || report.Outcome == reports.OutcomeInterrupted
	record, err := g.store.GetFaceDelegation(ctx, report.ConversationID, g.conversations.GroupID(), report.SubjectID, includeRule)
	if err != nil {
		return
	}
	requiresConclusion := record.Result != nil && (record.Result.NeedsUser || record.RuleOrigin != nil && slices.ContainsFunc(evidence,
		func(ref reports.EvidenceRef) bool { return ref.Kind == reports.EvidenceTaskResult }))
	readConclusion := requiresConclusion && g.canReadDelegationConclusion(ctx, record, transparent)
	if readConclusion && record.Result.NeedsUser {
		report.NeedsAction = true
	}
	for _, ref := range evidence {
		if record.RuleOrigin != nil && ref.Kind != reports.EvidenceTaskStatus && !readConclusion {
			continue
		}
		if kind, isTask := strings.CutPrefix(string(ref.Kind), "task_"); isTask &&
			g.delegationTaskEvidenceAllowed(ctx, record, delegation.EvidenceKind(kind), ref.ID, transparent) {
			report.Evidence = append(report.Evidence, ref)
		}
		if ref.Kind == reports.EvidenceRun && record.RuleOrigin == nil && g.delegationRunEvidenceAllowed(ctx, record, identity, ref.ID, transparent) {
			report.Evidence = append(report.Evidence, ref)
		}
	}
}

func (g *Gateway) delegationRunEvidenceAllowed(ctx context.Context, record delegation.Record, identity protocol.FaceIdentity,
	runID string, transparent bool) bool {
	if !transparent || record.DetailMode != protocol.FaceDetailModeTransparent || !hasScope(identity, protocol.FaceScopeRunsRead) {
		return false
	}
	run, err := g.store.GetRemoteRunContext(ctx, runID)
	return err == nil && run.SessionID == record.Parent.ConversationID && run.HandID == record.Grant.HandID
}
