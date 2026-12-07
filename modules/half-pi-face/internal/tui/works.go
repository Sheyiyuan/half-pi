package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type workTimeline struct {
	byID          map[string]protocol.FaceWork
	order         []string
	before        string
	next          string
	inspected     string
	detail        *protocol.FaceWork
	creates       map[[2]string]string
	staleControls map[string]int64
}

func (m *Model) worksAvailable() bool {
	return m.activeID != "" && m.hasFeature(protocol.FaceFeatureWorkControl) &&
		m.hasFeature(protocol.FaceFeatureWork) && m.hasFeature(protocol.FaceFeatureReports) &&
		m.hasScope(protocol.FaceScopeSessionsRead) && m.hasScope(protocol.FaceScopeTasksRead)
}

func (m *Model) showWorks() {
	m.overlay, m.focus, m.activityTab = overlayActivity, focusOverlay, tabWorks
	m.selectedActivity, m.activityDetail = 0, false
	m.activityViewport.GotoTop()
	m.selection = nil
}

func (m *Model) openWorks(_ ParsedCommand) (tea.Cmd, error) {
	m.showWorks()
	return m.requestWorkPage("")
}

func (m *Model) openWork(command ParsedCommand) (tea.Cmd, error) {
	m.showWorks()
	return m.inspectWork(command.Args[0])
}

func (m *Model) inspectWork(id string) (tea.Cmd, error) {
	cmd, err := m.requestWorkDetail(id)
	if err == nil {
		conversation := m.activeConversation()
		conversation.Works.inspected = id
		m.activityDetail = true
		m.selectWork(id)
	}
	return cmd, err
}

func (m *Model) createWork(command ParsedCommand) (tea.Cmd, error) {
	conversation := m.activeConversation()
	if conversation == nil || !m.worksAvailable() || !m.hasScope(protocol.FaceScopeChat) {
		return nil, fmt.Errorf("work creation requires an open conversation and Chat permission")
	}
	tasks := [2]string{command.Args[0], command.Args[1]}
	timeline := &conversation.Works
	meta := protocol.FaceCommandMeta{RequestID: timeline.creates[tasks], ConversationID: m.activeID}
	if meta.RequestID == "" {
		id, err := m.nextRequestID()
		if err != nil {
			return nil, err
		}
		meta.RequestID = id
	} else if _, pending := m.pending[meta.RequestID]; pending {
		m.status = "Work creation is already pending"
		return nil, nil
	}
	cmd, err := m.sendRequest(meta.RequestID, protocol.TypeFaceWorkCreate, protocol.FaceWorkCreate{
		FaceCommandMeta: meta, FailedTaskID: tasks[0], BaselineTaskID: tasks[1],
	}, pendingRequest{
		Operation: protocol.FaceOperationWorkCreate, ConversationID: meta.ConversationID,
		Mutation: true, WorkTasks: tasks,
	})
	if err == nil {
		if timeline.creates == nil {
			timeline.creates = make(map[[2]string]string)
		}
		timeline.creates[tasks] = meta.RequestID
		m.showWorks()
	}
	return cmd, err
}

func (m *Model) workRequestMeta() (protocol.FaceCommandMeta, error) {
	id, err := m.nextRequestID()
	return protocol.FaceCommandMeta{RequestID: id, ConversationID: m.activeID}, err
}

func (m *Model) requestWorkPage(before string) (tea.Cmd, error) {
	if !m.worksAvailable() || m.activeConversation() == nil {
		return nil, fmt.Errorf("work queries are unavailable")
	}
	for _, pending := range m.pending {
		if pending.ConversationID == m.activeID && pending.Operation == protocol.FaceOperationWorkList {
			if before != pending.TargetID {
				return nil, fmt.Errorf("work page is still loading")
			}
			return nil, nil
		}
	}
	meta, err := m.workRequestMeta()
	if err != nil {
		return nil, err
	}
	query := protocol.FaceWorkList{FaceCommandMeta: meta, Before: before, Limit: protocol.DefaultFaceWorkListLimit}
	return m.sendRequest(meta.RequestID, protocol.TypeFaceWorkList, query, pendingRequest{
		Operation: protocol.FaceOperationWorkList, ConversationID: meta.ConversationID, TargetID: before,
	})
}

func (m *Model) requestWorkDetail(id string) (tea.Cmd, error) {
	if !m.worksAvailable() || m.activeConversation() == nil {
		return nil, fmt.Errorf("work queries are unavailable")
	}
	for _, pending := range m.pending {
		if pending.ConversationID == m.activeID && pending.Operation == protocol.FaceOperationWorkGet && pending.TargetID == id {
			return nil, nil
		}
	}
	_, refresh := m.activeConversation().Works.staleControls[id]
	return m.sendWorkDetail(id, refresh)
}

func (m *Model) sendWorkDetail(id string, refresh bool) (tea.Cmd, error) {
	meta, err := m.workRequestMeta()
	if err != nil {
		return nil, err
	}
	return m.sendRequest(meta.RequestID, protocol.TypeFaceWorkGet, protocol.FaceWorkGet{FaceCommandMeta: meta, WorkID: id},
		pendingRequest{Operation: protocol.FaceOperationWorkGet, ConversationID: meta.ConversationID, TargetID: id, WorkFreshView: refresh})
}

func (m *Model) workIDs(conversation *conversationState) []string {
	if conversation == nil {
		return nil
	}
	timeline := &conversation.Works
	if m.activityDetail && timeline.inspected != "" && !slices.Contains(timeline.order, timeline.inspected) {
		return append([]string{timeline.inspected}, timeline.order...)
	}
	return timeline.order
}

func (m *Model) selectWork(id string) {
	if index := slices.Index(m.workIDs(m.activeConversation()), id); index >= 0 {
		m.selectedActivity = index
	}
}

func (m *Model) currentWork() (protocol.FaceWork, bool) {
	conversation := m.activeConversation()
	ids := m.workIDs(conversation)
	if m.selectedActivity < 0 || m.selectedActivity >= len(ids) {
		return protocol.FaceWork{}, false
	}
	item := conversation.Works.get(ids[m.selectedActivity])
	return item, item.WorkID != ""
}

func (timeline *workTimeline) get(id string) protocol.FaceWork {
	summary := timeline.byID[id]
	if timeline.detail != nil && timeline.detail.WorkID == id && timeline.detail.Version >= summary.Version {
		return *timeline.detail
	}
	return summary
}

func (m *Model) pageWorks(older bool) (tea.Cmd, error) {
	conversation := m.activeConversation()
	if conversation != nil && older {
		if conversation.Works.next == "" {
			return nil, nil
		}
		return m.requestWorkPage(conversation.Works.next)
	}
	return m.requestWorkPage("")
}

func (m *Model) workControlAllowed(work protocol.FaceWork, operation protocol.FaceOperation) bool {
	if m.state != stateReady || !m.worksAvailable() || !m.hasScope(protocol.FaceScopeChat) ||
		(work.Status != "queued" && work.Status != "running") {
		return false
	}
	if _, stale := m.activeConversation().Works.staleControls[work.WorkID]; stale {
		return false
	}
	switch operation {
	case protocol.FaceOperationWorkCancel:
		return m.hasFeature(protocol.FaceFeatureWorkCancel) && work.CancelAllowed && work.ControlState != protocol.FaceWorkControlCancelling
	case protocol.FaceOperationWorkResume:
		return work.ControlAllowed && work.ControlState == "paused"
	case protocol.FaceOperationWorkTakeover:
		return work.ControlAllowed && work.ControlState == ""
	default:
		return false
	}
}

func (m *Model) requestWorkControl(operation protocol.FaceOperation) (tea.Cmd, error) {
	work, found := m.currentWork()
	if !found || !m.workControlAllowed(work, operation) {
		return nil, fmt.Errorf("work control is unavailable for this selection")
	}
	for _, pending := range m.pending {
		if pending.ConversationID == m.activeID && pending.TargetID == work.WorkID && pending.Mutation {
			return nil, nil
		}
	}
	meta, err := m.workRequestMeta()
	if err != nil {
		return nil, err
	}
	messageType := protocol.TypeFaceWorkTakeover
	switch operation {
	case protocol.FaceOperationWorkResume:
		messageType = protocol.TypeFaceWorkResume
	case protocol.FaceOperationWorkCancel:
		messageType = protocol.TypeFaceWorkCancel
	}
	return m.sendRequest(meta.RequestID, messageType, protocol.FaceWorkControl{
		FaceCommandMeta: meta, WorkID: work.WorkID, ExpectedVersion: work.Version,
	}, pendingRequest{Operation: operation, ConversationID: meta.ConversationID, TargetID: work.WorkID,
		Mutation: true, WorkVersion: work.Version})
}

func (m *Model) handleWorkActivityKey(key string) (tea.Cmd, bool) {
	var cmd tea.Cmd
	var err error
	switch key {
	case "t":
		cmd, err = m.requestWorkControl(protocol.FaceOperationWorkTakeover)
	case "r":
		cmd, err = m.requestWorkControl(protocol.FaceOperationWorkResume)
	case "e":
		if !m.activityDetail {
			return nil, false
		}
		cmd, err = m.loadWorkEvidence()
	case "pgup", "pgdown":
		if m.activityDetail {
			return nil, false
		}
		cmd, err = m.pageWorks(key == "pgup")
	default:
		return nil, false
	}
	m.setCommandError(err)
	return cmd, true
}

func (m *Model) syncWorks(conversationID string) tea.Cmd {
	if conversationID != m.activeID || !m.worksAvailable() {
		return nil
	}
	return m.refreshWorkView()
}

func (m *Model) refreshWorkView() tea.Cmd {
	conversation := m.activeConversation()
	if conversation == nil || !m.worksAvailable() {
		return nil
	}
	timeline := &conversation.Works
	page, _ := m.requestWorkPage(timeline.before)
	if m.overlay != overlayActivity || m.activityTab != tabWorks || !m.activityDetail || timeline.inspected == "" {
		return page
	}
	detail, _ := m.requestWorkDetail(timeline.inspected)
	return tea.Batch(page, detail)
}

func (m *Model) resetWorks() {
	for _, conversation := range m.conversations {
		conversation.Works = workTimeline{inspected: conversation.Works.inspected, creates: conversation.Works.creates}
	}
	if m.activityTab == tabWorks {
		m.selectedActivity = 0
		m.activityViewport.SetContent("")
		m.selection = nil
	}
}

func (m *Model) installWorkPage(pending pendingRequest, page protocol.FaceWorkListResult) tea.Cmd {
	if !m.hasFeature(protocol.FaceFeatureWorkControl) || !m.hasFeature(protocol.FaceFeatureWorkCancel) &&
		slices.ContainsFunc(page.Works, protocol.FaceWork.UsesCancellation) || pending.TargetID != "" && (page.NextBefore == pending.TargetID ||
		slices.ContainsFunc(page.Works, func(work protocol.FaceWork) bool { return work.WorkID == pending.TargetID })) {
		return m.disconnect(fmt.Errorf("Mind sent an uncorrelated work page"))
	}
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil {
		return nil
	}
	timeline := &conversation.Works
	selected, _ := m.currentWork()
	byID := make(map[string]protocol.FaceWork, len(page.Works))
	order := make([]string, 0, len(page.Works))
	for _, work := range page.Works {
		if prior, found := timeline.byID[work.WorkID]; found && prior.Version > work.Version {
			work = prior
		}
		if detail := timeline.detail; detail != nil && detail.WorkID == work.WorkID &&
			(detail.Version < work.Version || detail.Version == work.Version &&
				(detail.ControlAllowed && !work.ControlAllowed || detail.CancelAllowed && !work.CancelAllowed)) {
			// 权限变化未必写入工作版本。丢弃旧投影及其可复制文本。
			timeline.detail = nil
			m.clearWorkSelection(pending.ConversationID)
		}
		if stale, found := timeline.staleControls[work.WorkID]; found && work.Version > stale {
			delete(timeline.staleControls, work.WorkID)
		}
		byID[work.WorkID] = work
		order = append(order, work.WorkID)
	}
	timeline.byID, timeline.order, timeline.before, timeline.next = byID, order, pending.TargetID, page.NextBefore
	if pending.ConversationID == m.activeID && m.activityTab == tabWorks {
		m.selectWork(selected.WorkID)
		ids := m.workIDs(conversation)
		m.selectedActivity = min(m.selectedActivity, max(0, len(ids)-1))
	}
	return nil
}

func (m *Model) installWorkView(pending pendingRequest, work protocol.FaceWork) tea.Cmd {
	if !m.hasFeature(protocol.FaceFeatureWorkControl) || work.Version < pending.WorkVersion ||
		!m.hasFeature(protocol.FaceFeatureWorkCancel) && (work.UsesCancellation() || pending.Operation == protocol.FaceOperationWorkCancel) {
		return m.disconnect(fmt.Errorf("Mind sent an uncorrelated work result"))
	}
	if pending.Operation == protocol.FaceOperationWorkCreate {
		if work.Steps[0].TaskID != pending.WorkTasks[0] || work.Steps[1].TaskID != pending.WorkTasks[1] {
			return m.disconnect(fmt.Errorf("Mind sent work for unrelated tasks"))
		}
	} else if work.WorkID != pending.TargetID {
		return m.disconnect(fmt.Errorf("Mind sent an uncorrelated work result"))
	}
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil {
		return nil
	}
	timeline := &conversation.Works
	if pending.WorkFreshView {
		delete(timeline.staleControls, work.WorkID)
	}
	if pending.Operation == protocol.FaceOperationWorkCreate {
		delete(timeline.creates, pending.WorkTasks)
	}
	if timeline.get(work.WorkID).Version > work.Version {
		return nil
	}
	if timeline.byID == nil {
		timeline.byID = make(map[string]protocol.FaceWork)
	}
	if pending.Operation == protocol.FaceOperationWorkCreate {
		if m.overlay == overlayActivity && m.activityTab == tabWorks && pending.ConversationID == m.activeID {
			m.activityDetail, timeline.inspected = true, work.WorkID
			m.selectWork(work.WorkID)
		}
		m.status = "Work created · " + sanitizeRemoteText(work.WorkID)
	}
	if pending.Operation == protocol.FaceOperationWorkCancel {
		m.status = "Work cancellation requested"
		if work.ReportID != "" {
			m.status = "Work " + sanitizeRemoteText(work.Status)
		}
	}
	summary := work
	summary.Steps = slices.Clone(work.Steps)
	for i := range summary.Steps {
		summary.Steps[i].Conclusion, summary.Steps[i].Evidence = "", nil
	}
	timeline.byID[work.WorkID] = summary
	if timeline.inspected == work.WorkID {
		if detail := timeline.detail; detail != nil && !slices.EqualFunc(detail.Steps, work.Steps, func(left, right protocol.FaceWorkStep) bool {
			return left.Conclusion == right.Conclusion && slices.Equal(left.Evidence, right.Evidence)
		}) {
			m.clearWorkSelection(pending.ConversationID)
		}
		timeline.detail = &work
	}
	if pending.Operation == protocol.FaceOperationWorkCreate && pending.ConversationID == m.activeID {
		return m.refreshWorkView()
	}
	return nil
}

func (m *Model) clearWorkSelection(conversationID string) {
	if conversationID == m.activeID && m.activityTab == tabWorks && m.selection != nil && m.selection.Panel == selectionActivity {
		m.selection = nil
	}
}

func (m *Model) failWorkRequest(pending pendingRequest, code protocol.FaceErrorCode) tea.Cmd {
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil {
		return nil
	}
	timeline := &conversation.Works
	if pending.Operation == protocol.FaceOperationWorkCreate {
		switch code {
		case protocol.FaceErrorForbidden, protocol.FaceErrorUnauthorized, protocol.FaceErrorConversationNotFound,
			protocol.FaceErrorInvalidRequest, protocol.FaceErrorRequestConflict:
			delete(timeline.creates, pending.WorkTasks)
		}
	}
	switch code {
	case protocol.FaceErrorForbidden, protocol.FaceErrorUnauthorized, protocol.FaceErrorConversationNotFound:
		conversation.Works = workTimeline{creates: timeline.creates}
		if pending.ConversationID == m.activeID && m.activityTab == tabWorks {
			m.selectedActivity, m.activityDetail = 0, false
			m.activityViewport.SetContent("")
			m.selection = nil
		}
	case protocol.FaceErrorRequestConflict:
		switch pending.Operation {
		case protocol.FaceOperationWorkTakeover, protocol.FaceOperationWorkResume, protocol.FaceOperationWorkCancel:
			if timeline.staleControls == nil {
				timeline.staleControls = make(map[string]int64)
			}
			timeline.staleControls[pending.TargetID] = pending.WorkVersion
		}
		if pending.ConversationID == m.activeID && pending.TargetID != "" && pending.Mutation && m.worksAvailable() {
			cmd, _ := m.sendWorkDetail(pending.TargetID, true)
			return cmd
		}
	case protocol.FaceErrorInvalidRequest:
		if pending.Operation == protocol.FaceOperationWorkList && pending.TargetID != "" && pending.ConversationID == m.activeID {
			cmd, _ := m.requestWorkPage("")
			return cmd
		}
	}
	return nil
}

func workLabel(work protocol.FaceWork, id string) string {
	status := work.Status
	switch work.ControlState {
	case protocol.FaceWorkControlCancelling:
		status = "cancelling"
	case "stopping":
		status = "stopping for takeover"
	case "paused":
		status = "taken over"
	}
	if status == "" {
		status = "loading"
	}
	return status + " · " + sanitizeRemoteText(id)
}

func (m *Model) renderWorkDetail(conversation *conversationState, id string) string {
	work := conversation.Works.get(id)
	lines := []string{workLabel(work, id)}
	for _, step := range work.Steps {
		label := "Failed task diagnosis"
		if step.Ordinal == 2 {
			label = "Successful baseline"
		}
		lines = append(lines, "", label+" · "+step.Status, "Hand "+sanitizeRemoteText(step.HandID)+" · Task "+sanitizeRemoteText(step.TaskID))
		if step.AttemptID != "" {
			lines = append(lines, "Attempt "+sanitizeRemoteText(step.AttemptID))
		}
		if step.Conclusion != "" {
			lines = append(lines, sanitizeRemoteText(step.Conclusion))
		}
		for _, ref := range step.Evidence {
			lines = append(lines, strings.ReplaceAll(string(ref.Kind), "_", " ")+" · "+sanitizeRemoteText(ref.ID))
			if ref.Kind == protocol.FaceReportEvidenceTaskLog || ref.Kind == protocol.FaceReportEvidenceTaskResult {
				lines = append(lines, m.renderReportTaskEvidence(conversation, ref))
			}
		}
	}
	if work.ReportID != "" {
		lines = append(lines, "", "Report "+sanitizeRemoteText(work.ReportID))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) loadWorkEvidence() (tea.Cmd, error) {
	work, found := m.currentWork()
	if !found || !m.worksAvailable() {
		return nil, fmt.Errorf("work evidence is unavailable")
	}
	var refs []protocol.FaceReportEvidenceRef
	for _, step := range work.Steps {
		refs = append(refs, step.Evidence...)
	}
	return m.requestReportEvidence(m.activeConversation(), refs)
}

func (m *Model) workActions(conversation *conversationState) string {
	var actions []string
	if !m.activityDetail {
		if conversation.Works.next != "" {
			actions = append(actions, "PgUp older")
		}
		if conversation.Works.before != "" {
			actions = append(actions, "PgDn latest")
		}
	}
	if work, found := m.currentWork(); found {
		if m.workControlAllowed(work, protocol.FaceOperationWorkTakeover) {
			actions = append(actions, "t take over")
		}
		if m.workControlAllowed(work, protocol.FaceOperationWorkResume) {
			actions = append(actions, "r resume")
		}
		if m.workControlAllowed(work, protocol.FaceOperationWorkCancel) {
			actions = append(actions, "c cancel work")
		}
		if !m.activityDetail {
			actions = append(actions, "Enter details")
		} else if slices.ContainsFunc(work.Steps, func(step protocol.FaceWorkStep) bool { return len(step.Evidence) > 0 }) {
			actions = append(actions, "e read evidence")
		}
	}
	return strings.Join(actions, "  ")
}
