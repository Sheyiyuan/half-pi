package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type delegationTimeline struct {
	byID    map[string]protocol.FaceDelegation
	order   []string
	parent  string
	cursor  string
	next    string
	loading bool
	dirty   bool
}

func (m *Model) delegationsAvailable() bool {
	return m.hasFeature(protocol.FaceFeatureDelegations) && m.hasScope(protocol.FaceScopeSessionsRead) && m.hasScope(protocol.FaceScopeTasksRead)
}

func (m *Model) canDelegate() bool {
	return m.activeID != "" && m.delegationsAvailable() && m.hasScope(protocol.FaceScopeChat)
}

func commandDelegate(m *Model, command ParsedCommand) (tea.Cmd, error) {
	if !m.canDelegate() {
		return nil, fmt.Errorf("delegation requires an open conversation and delegation permission")
	}
	authorization := protocol.FaceDelegationAuthorization{
		HandID: command.Args[0], TaskIDs: strings.Split(command.Args[1], ","),
	}
	if err := protocol.ValidateFaceDelegationAuthorization(authorization); err != nil {
		return nil, err
	}
	conversation := m.activeConversation()
	if conversation == nil {
		return nil, fmt.Errorf("conversation is unavailable")
	}
	for _, taskID := range authorization.TaskIDs {
		if task, known := conversation.Tasks[taskID]; known && task.HandID != authorization.HandID {
			return nil, fmt.Errorf("task %s belongs to a different Hand", sanitizeRemoteText(taskID))
		}
	}
	brief := strings.TrimSpace(strings.Join(command.Args[2:], " "))
	if brief == "" {
		return nil, fmt.Errorf("delegation needs a diagnosis brief")
	}
	return m.submitChat(brief, &authorization)
}

func (m *Model) openDelegations(command ParsedCommand) (tea.Cmd, error) {
	parent := ""
	if len(command.Args) != 0 {
		parent = command.Args[0]
	}
	cmd, err := m.requestDelegationPage(m.activeID, parent, "")
	if err == nil {
		m.showDelegations()
	}
	return cmd, err
}

func (m *Model) showDelegations() {
	m.overlay, m.focus, m.activityTab = overlayActivity, focusOverlay, tabDelegations
	m.selectedActivity, m.activityDetail = 0, false
}

func (m *Model) openDelegation(id string) (tea.Cmd, error) {
	cmd, err := m.requestDelegation(id, false)
	if err == nil {
		m.showDelegations()
		m.activityDetail = true
	}
	return cmd, err
}

func (m *Model) resetDelegations() {
	for _, conversation := range m.conversations {
		conversation.Delegations = delegationTimeline{}
	}
	if m.activityTab == tabDelegations {
		m.selectedActivity, m.activityDetail = 0, false
		m.activityViewport.SetContent("")
		m.selection = nil
	}
}

func (m *Model) syncDelegations(conversationID string) tea.Cmd {
	if conversationID != m.activeID || !m.delegationsAvailable() {
		return nil
	}
	cmd, err := m.requestDelegationPage(conversationID, "", "")
	m.setCommandError(err)
	return cmd
}

func (m *Model) requestDelegationPage(conversationID, parent, cursor string) (tea.Cmd, error) {
	conversation := m.conversations[conversationID]
	if conversation == nil || !m.delegationsAvailable() {
		return nil, fmt.Errorf("delegation queries are unavailable")
	}
	timeline := &conversation.Delegations
	if timeline.loading {
		if parent != timeline.parent || cursor != timeline.cursor {
			return nil, fmt.Errorf("delegation page is still loading")
		}
		return nil, nil
	}
	requestID, err := m.nextRequestID()
	if err != nil {
		return nil, err
	}
	query := protocol.FaceDelegationList{RequestID: requestID, ConversationID: conversationID, ParentChatID: parent, Cursor: cursor}
	cmd, err := m.sendRequest(requestID, protocol.TypeFaceDelegationList, query,
		pendingRequest{Operation: protocol.FaceOperationDelegationList, ConversationID: conversationID, TargetID: cursor})
	if err == nil {
		if timeline.parent != parent || timeline.cursor != cursor {
			timeline.byID, timeline.order, timeline.next = nil, nil, ""
		}
		timeline.parent, timeline.cursor, timeline.loading, timeline.dirty = parent, cursor, true, false
	}
	return cmd, err
}

func (m *Model) requestDelegation(id string, cancel bool) (tea.Cmd, error) {
	if m.activeID == "" || !m.delegationsAvailable() {
		return nil, fmt.Errorf("delegation queries are unavailable")
	}
	operation := protocol.FaceOperationDelegationGet
	if cancel {
		if !m.hasScope(protocol.FaceScopeTasksCancel) {
			return nil, fmt.Errorf("task cancellation permission is required")
		}
		operation = protocol.FaceOperationDelegationCancel
	}
	for _, pending := range m.pending {
		if pending.ConversationID == m.activeID && pending.Operation == operation && pending.TargetID == id {
			return nil, nil
		}
	}
	requestID, err := m.nextRequestID()
	if err != nil {
		return nil, err
	}
	pending := pendingRequest{Operation: operation, ConversationID: m.activeID, TargetID: id, Mutation: cancel}
	if cancel {
		return m.sendRequest(requestID, protocol.TypeFaceDelegationCancel, protocol.FaceDelegationCancel{
			RequestID: requestID, ConversationID: m.activeID, DelegationID: id,
		}, pending)
	}
	return m.sendRequest(requestID, protocol.TypeFaceDelegationGet, protocol.FaceDelegationGet{
		RequestID: requestID, ConversationID: m.activeID, DelegationID: id,
	}, pending)
}

func (m *Model) pageDelegations(older bool) (tea.Cmd, error) {
	conversation := m.activeConversation()
	if conversation == nil {
		return nil, nil
	}
	timeline := &conversation.Delegations
	cursor := timeline.next
	if !older {
		cursor = ""
	} else if cursor == "" {
		return nil, nil
	}
	return m.requestDelegationPage(m.activeID, timeline.parent, cursor)
}

func (m *Model) applyDelegationChanged(conversationID string, event protocol.FaceDelegationChangedEventData) tea.Cmd {
	if conversationID != m.activeID || !m.delegationsAvailable() {
		return nil
	}
	conversation := m.conversations[conversationID]
	if conversation == nil {
		return nil
	}
	timeline := &conversation.Delegations
	if timeline.byID[event.DelegationID].Version >= event.Version {
		return nil
	}
	if timeline.loading {
		timeline.dirty = true
		return nil
	}
	cmd, err := m.requestDelegationPage(conversationID, timeline.parent, timeline.cursor)
	m.setCommandError(err)
	return cmd
}

func (m *Model) installDelegationPage(pending pendingRequest, page protocol.FaceDelegationListResult) tea.Cmd {
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil || !m.delegationsAvailable() {
		return nil
	}
	timeline := &conversation.Delegations
	if len(page.Delegations) > protocol.DefaultFaceDelegationListLimit || page.NextCursor != "" && page.NextCursor == pending.TargetID {
		return m.disconnect(fmt.Errorf("Mind sent an uncorrelated delegation page"))
	}
	byID := make(map[string]protocol.FaceDelegation, len(page.Delegations))
	order := make([]string, 0, len(page.Delegations))
	for _, delegation := range page.Delegations {
		if !m.negotiatedDelegation(delegation) {
			return m.disconnect(fmt.Errorf("Mind sent an unnegotiated delegation approval"))
		}
		if timeline.parent != "" && delegation.ParentChatID != timeline.parent {
			return m.disconnect(fmt.Errorf("Mind sent a delegation for an unrelated parent Chat"))
		}
		id := delegation.DelegationID
		if prior, known := timeline.byID[id]; known && prior.Version > delegation.Version {
			delegation = prior
		}
		byID[id] = delegation
		order = append(order, id)
	}
	if pending.ConversationID == m.activeID && m.activityTab == tabDelegations {
		if m.selectedActivity < len(timeline.order) {
			index := slices.Index(order, timeline.order[m.selectedActivity])
			if index >= 0 {
				m.selectedActivity = index
			}
		}
		m.selectedActivity = min(m.selectedActivity, max(0, len(order)-1))
	}
	timeline.byID, timeline.order, timeline.next, timeline.loading = byID, order, page.NextCursor, false
	var detail tea.Cmd
	if pending.ConversationID == m.activeID && m.activityTab == tabDelegations && m.activityDetail && len(order) > 0 {
		var err error
		detail, err = m.requestDelegation(order[m.selectedActivity], false)
		m.setCommandError(err)
	}
	if timeline.dirty && pending.ConversationID == m.activeID {
		cmd, err := m.requestDelegationPage(pending.ConversationID, timeline.parent, timeline.cursor)
		m.setCommandError(err)
		return tea.Batch(cmd, detail)
	}
	return detail
}

func (m *Model) installDelegationView(pending pendingRequest, delegation protocol.FaceDelegation) tea.Cmd {
	if delegation.DelegationID != pending.TargetID {
		return m.disconnect(fmt.Errorf("Mind sent an uncorrelated delegation result"))
	}
	if !m.negotiatedDelegation(delegation) {
		return m.disconnect(fmt.Errorf("Mind sent an unnegotiated delegation approval"))
	}
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil || !m.delegationsAvailable() {
		return nil
	}
	timeline := &conversation.Delegations
	if timeline.byID == nil {
		timeline.byID = make(map[string]protocol.FaceDelegation)
	}
	id := delegation.DelegationID
	if prior, found := timeline.byID[id]; !found || prior.Version < delegation.Version ||
		prior.Version == delegation.Version && pending.Operation == protocol.FaceOperationDelegationGet {
		timeline.byID[id] = delegation
	}
	index := slices.Index(timeline.order, id)
	if index < 0 {
		if len(timeline.order) >= protocol.DefaultFaceDelegationListLimit {
			delete(timeline.byID, timeline.order[len(timeline.order)-1])
			timeline.order = timeline.order[:len(timeline.order)-1]
		}
		timeline.order = slices.Insert(timeline.order, 0, id)
		index = 0
	}
	if pending.ConversationID == m.activeID && m.activityTab == tabDelegations && m.activityDetail {
		m.selectedActivity = index
	}
	if pending.Operation == protocol.FaceOperationDelegationCancel {
		current := timeline.byID[id]
		switch {
		case current.Status == protocol.FaceDelegationCancelled:
			m.status = "Delegation cancelled"
		case current.Status.Terminal():
			m.status = "Delegation already finished"
		default:
			m.status = "Delegation cancellation requested"
		}
	}
	return nil
}

func (m *Model) failDelegationRequest(pending pendingRequest, code protocol.FaceErrorCode) {
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil {
		return
	}
	if pending.Operation == protocol.FaceOperationDelegationList {
		conversation.Delegations.loading = false
	}
	if code == protocol.FaceErrorForbidden || code == protocol.FaceErrorConversationNotFound {
		conversation.Delegations = delegationTimeline{}
		if pending.ConversationID == m.activeID && m.activityTab == tabDelegations {
			m.selectedActivity, m.activityDetail = 0, false
			m.activityViewport.SetContent("")
			m.selection = nil
		}
	}
}

func (m *Model) negotiatedDelegation(delegation protocol.FaceDelegation) bool {
	return (delegation.Origin != protocol.FaceDelegationOriginRuleTrigger || m.hasFeature(protocol.FaceFeatureRuleAnalysis)) &&
		(delegation.Status != protocol.FaceDelegationAwaitingApproval || m.hasFeature(protocol.FaceFeatureDelegationApprovals)) &&
		(!delegation.ApprovalGranted || m.hasFeature(protocol.FaceFeatureDelegationApprovalState))
}

func delegationLabel(delegation protocol.FaceDelegation) string {
	status := strings.ReplaceAll(string(delegation.Status), "_", " ")
	switch {
	case delegation.CancelRequestedAt != nil && !delegation.Status.Terminal():
		status = "cancellation requested"
	case delegation.ApprovalGranted:
		status = "approved, waiting for execution slot"
	}
	return status + " · " + sanitizeRemoteText(delegation.HandID) + " · " + sanitizeRemoteText(delegation.DelegationID)
}

func (m *Model) renderDelegationDetail(conversation *conversationState, delegation protocol.FaceDelegation) string {
	lines := []string{delegationLabel(delegation)}
	if delegation.Origin == protocol.FaceDelegationOriginRuleTrigger {
		lines = append(lines, "Rule trigger "+sanitizeRemoteText(delegation.TriggerID), "Source report "+sanitizeRemoteText(delegation.SourceReportID))
	} else {
		lines = append(lines, "Parent Chat "+sanitizeRemoteText(delegation.ParentChatID))
	}
	if approval, pending := m.pendingDelegationApproval(conversation, delegation); pending {
		lines = append(lines, "Approval "+sanitizeRemoteText(approval.ApprovalID)+" · press A")
	}
	if delegation.Reason != "" {
		lines = append(lines, strings.ReplaceAll(delegation.Reason, "_", " "))
	}
	if delegation.Conclusion != "" {
		lines = append(lines, "", sanitizeRemoteText(delegation.Conclusion))
	}
	if delegation.NeedsAction {
		lines = append(lines, "Action required")
	}
	for _, ref := range delegation.Evidence {
		lines = append(lines, strings.ReplaceAll(string(ref.Kind), "_", " ")+" "+sanitizeRemoteText(ref.ID))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) openDelegationApproval() {
	conversation := m.activeConversation()
	if conversation == nil || m.selectedActivity >= len(conversation.Delegations.order) {
		return
	}
	delegation := conversation.Delegations.byID[conversation.Delegations.order[m.selectedActivity]]
	approval, pending := m.pendingDelegationApproval(conversation, delegation)
	if !pending {
		m.status = "No pending approval for this delegation"
		return
	}
	m.modal = &approvalModal{Approval: approval}
	m.focus = focusModal
}

func (m *Model) pendingDelegationApproval(conversation *conversationState, delegation protocol.FaceDelegation) (protocol.ApprovalRequest, bool) {
	if delegation.Status != protocol.FaceDelegationAwaitingApproval || delegation.ApprovalGranted ||
		delegation.ApprovalID == "" || delegation.CancelRequestedAt != nil {
		return protocol.ApprovalRequest{}, false
	}
	approval, found := conversation.Approvals[delegation.ApprovalID]
	return approval, found && m.canReadApproval(approval) && approval.Delegation != nil &&
		approval.Delegation.DelegationID == delegation.DelegationID && time.Now().Before(approval.ExpiresAt)
}
