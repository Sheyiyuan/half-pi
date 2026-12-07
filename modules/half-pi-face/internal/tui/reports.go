package tui

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const (
	reportCatchUpInterval = 15 * time.Second
	reportPageLatest      = "latest"
	reportPageOlder       = "older"
	reportPageNewer       = "newer"
)

type reportTimeline struct {
	byID         map[string]protocol.FaceReport
	order        []string
	older        string
	newer        string
	pending      bool
	hints        map[string]struct{}
	hintOverflow bool
	synced       bool
}

type reportPollMsg struct{ generation uint64 }

func (m *Model) reportsAvailable() bool {
	return m.hasFeature(protocol.FaceFeatureReports) && m.hasScope(protocol.FaceScopeSessionsRead) &&
		(m.hasScope(protocol.FaceScopeTasksRead) || m.hasScope(protocol.FaceScopeApprove))
}

func (m *Model) mayReadReport(kind protocol.FaceReportSubjectKind) bool {
	if !m.reportsAvailable() {
		return false
	}
	switch kind {
	case protocol.FaceReportSubjectTask:
		return m.hasScope(protocol.FaceScopeTasksRead)
	case protocol.FaceReportSubjectApproval:
		return m.hasScope(protocol.FaceScopeApprove)
	case protocol.FaceReportSubjectDelegation:
		return m.delegationsAvailable()
	case protocol.FaceReportSubjectRuleTrigger:
		return m.hasFeature(protocol.FaceFeatureRuleReports) && m.hasScope(protocol.FaceScopeTasksRead)
	case protocol.FaceReportSubjectWork:
		return m.hasFeature(protocol.FaceFeatureWork) && m.hasScope(protocol.FaceScopeTasksRead)
	default:
		return false
	}
}

func (m *Model) resetReports() {
	for _, conversation := range m.conversations {
		clearReportAccess(conversation)
	}
	if m.activityTab == tabReports {
		m.selectedActivity = 0
		m.activityViewport.SetContent("")
		m.selection = nil
	}
}

func clearReportAccess(conversation *conversationState) {
	conversation.Reports = reportTimeline{}
	// 报告证据使用与 Tasks 相同的缓存，避免跨授权复用旧详情。
	clear(conversation.TaskLogs)
	clear(conversation.TaskResults)
}

func (m *Model) syncReports(conversationID string) tea.Cmd {
	if conversationID != m.activeID || !m.reportsAvailable() {
		return nil
	}
	conversation := m.conversations[conversationID]
	if conversation == nil {
		return nil
	}
	conversation.Reports.synced = true
	request, err := m.catchUpReports(conversation)
	m.setCommandError(err)
	if m.reportPollGeneration == m.generation {
		return request
	}
	m.reportPollGeneration = m.generation
	return tea.Batch(request, reportPoll(m.generation))
}

func reportPoll(generation uint64) tea.Cmd {
	return tea.Tick(reportCatchUpInterval, func(time.Time) tea.Msg { return reportPollMsg{generation: generation} })
}

func (m *Model) catchUpReports(conversation *conversationState) (tea.Cmd, error) {
	if conversation == nil {
		return nil, nil
	}
	if conversation.Reports.newer == "" {
		return m.requestReports(conversation, reportPageLatest)
	}
	return m.requestReports(conversation, reportPageNewer)
}

func (m *Model) requestReports(conversation *conversationState, direction string) (tea.Cmd, error) {
	if conversation == nil || m.activeID == "" || conversation.Summary.ConversationID != m.activeID || !m.reportsAvailable() {
		return nil, nil
	}
	timeline := &conversation.Reports
	if timeline.pending {
		return nil, nil
	}
	query := protocol.FaceReportList{ConversationID: m.activeID}
	switch direction {
	case reportPageOlder:
		query.Before = timeline.older
		if query.Before == "" {
			return nil, nil
		}
	case reportPageNewer:
		query.After = timeline.newer
	}
	requestID, err := m.nextRequestID()
	if err != nil {
		return nil, err
	}
	query.RequestID = requestID
	cmd, err := m.sendRequest(requestID, protocol.TypeFaceReportList, query,
		pendingRequest{Operation: protocol.FaceOperationReportList, ConversationID: query.ConversationID, TargetID: direction})
	if err != nil {
		return nil, err
	}
	timeline.pending = true
	return cmd, nil
}

func (m *Model) applyReportChanged(conversationID string, data protocol.FaceReportChangedEventData) tea.Cmd {
	if conversationID != m.activeID || !m.mayReadReport(data.SubjectKind) {
		return nil
	}
	conversation := m.conversations[conversationID]
	if conversation == nil || !conversation.Reports.synced {
		return nil
	}
	if _, seen := conversation.Reports.byID[data.ReportID]; seen {
		return nil
	}
	if conversation.Reports.pending {
		timeline := &conversation.Reports
		if timeline.hints == nil {
			timeline.hints = make(map[string]struct{})
		}
		if _, repeated := timeline.hints[data.ReportID]; !repeated {
			if len(timeline.hints) < protocol.DefaultFaceReportListLimit {
				timeline.hints[data.ReportID] = struct{}{}
			} else {
				timeline.hintOverflow = true
			}
		}
		return nil
	}
	cmd, err := m.catchUpReports(conversation)
	m.setCommandError(err)
	return cmd
}

func (m *Model) installReportPage(pending pendingRequest, page protocol.FaceReportListResult) tea.Cmd {
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil {
		return nil
	}
	timeline := &conversation.Reports
	timeline.pending = false
	if !m.reportsAvailable() {
		return nil
	}
	var selectedID string
	if pending.ConversationID == m.activeID && m.activityTab == tabReports {
		ids := m.reportIDs(conversation)
		if m.selectedActivity >= 0 && m.selectedActivity < len(ids) {
			selectedID = ids[m.selectedActivity]
		}
	}
	if timeline.byID == nil {
		timeline.byID = make(map[string]protocol.FaceReport)
	}
	inserted := make([]string, 0, len(page.Reports))
	for _, report := range page.Reports {
		if !m.mayReadReport(report.SubjectKind) {
			return m.disconnect(fmt.Errorf("Mind sent a report outside Face scope"))
		}
		if report.SubjectKind == protocol.FaceReportSubjectWork && report.Outcome == protocol.FaceReportOutcomeCancelled &&
			!m.hasFeature(protocol.FaceFeatureWorkCancel) {
			return m.disconnect(fmt.Errorf("Mind sent an unnegotiated work cancellation report"))
		}
		if _, found := timeline.byID[report.ReportID]; !found {
			inserted = append(inserted, report.ReportID)
		}
		timeline.byID[report.ReportID] = report
		delete(timeline.hints, report.ReportID)
	}
	if pending.TargetID == reportPageOlder {
		timeline.older = page.OlderCursor
		timeline.order = slices.Concat(inserted, timeline.order)
	} else {
		if len(timeline.order) == 0 || pending.TargetID == reportPageLatest {
			timeline.older = page.OlderCursor
		}
		if page.NewerCursor != "" {
			timeline.newer = page.NewerCursor
		}
		timeline.order = append(timeline.order, inserted...)
	}
	if pending.ConversationID != m.activeID {
		return nil
	}
	m.refreshViewport(pending.TargetID != reportPageOlder && len(inserted) > 0)
	if m.activityTab == tabReports {
		if selectedIndex := slices.Index(m.reportIDs(conversation), selectedID); selectedIndex >= 0 {
			m.selectedActivity = selectedIndex
		}
		m.refreshActivityViewport()
	}
	catchUp := len(timeline.hints) > 0 || timeline.hintOverflow || pending.TargetID == reportPageNewer && page.HasMore
	clear(timeline.hints)
	timeline.hintOverflow = false
	if catchUp {
		cmd, err := m.catchUpReports(conversation)
		m.setCommandError(err)
		return cmd
	}
	return nil
}

func (m *Model) failReportPage(pending pendingRequest, code protocol.FaceErrorCode) tea.Cmd {
	conversation := m.conversations[pending.ConversationID]
	if conversation == nil {
		return nil
	}
	conversation.Reports.pending = false
	if code == protocol.FaceErrorForbidden || code == protocol.FaceErrorUnauthorized || code == protocol.FaceErrorConversationNotFound {
		clearReportAccess(conversation)
		if pending.ConversationID == m.activeID {
			m.selection = nil
			m.refreshViewport(false)
			m.refreshActivityViewport()
		}
		return nil
	}
	if code == protocol.FaceErrorInvalidRequest && pending.TargetID != reportPageLatest && pending.ConversationID == m.activeID {
		clearReportAccess(conversation)
		conversation.Reports.synced = true
		m.selection = nil
		m.refreshViewport(false)
		m.refreshActivityViewport()
		cmd, err := m.requestReports(conversation, reportPageLatest)
		m.setCommandError(err)
		return cmd
	}
	return nil
}

func (m *Model) openReports(_ ParsedCommand) (tea.Cmd, error) {
	m.overlay, m.focus, m.activityTab = overlayActivity, focusOverlay, tabReports
	m.selectedActivity, m.activityDetail = 0, false
	return m.catchUpReports(m.activeConversation())
}

func reportLabel(report protocol.FaceReport) string {
	var title string
	switch report.SubjectKind {
	case protocol.FaceReportSubjectDelegation:
		title = "Delegation " + strings.ReplaceAll(string(report.Outcome), "_", " ")
	case protocol.FaceReportSubjectRuleTrigger:
		title = "Rule matched task failure"
	case protocol.FaceReportSubjectWork:
		title = "Work " + strings.ReplaceAll(string(report.Outcome), "_", " ")
	default:
		switch report.Outcome {
		case protocol.FaceReportOutcomeStartNotAdmitted:
			title = "Task was not admitted"
		case protocol.FaceReportOutcomeExpired:
			title = "Approval expired"
		case protocol.FaceReportOutcomeInterrupted:
			title = "Approval interrupted"
		default:
			title = "Task " + strings.ReplaceAll(string(report.Outcome), "_", " ")
		}
	}
	if report.NeedsAction {
		title += " · action required"
	}
	return title
}

func (m *Model) reportIDs(conversation *conversationState) []string {
	if conversation == nil {
		return nil
	}
	ids := make([]string, 0, len(conversation.Reports.order))
	for i := len(conversation.Reports.order) - 1; i >= 0; i-- {
		id := conversation.Reports.order[i]
		if m.mayReadReport(conversation.Reports.byID[id].SubjectKind) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (m *Model) activateReport(conversation *conversationState, report protocol.FaceReport) (tea.Cmd, error) {
	if !m.mayReadReport(report.SubjectKind) {
		return nil, fmt.Errorf("report is unavailable")
	}
	var commands []tea.Cmd
	if m.canReferenceRuleAnalysisReport(report) && conversation.Delegations.byID[report.SubjectID].ReportID != report.ReportID {
		cmd, err := m.requestDelegation(report.SubjectID, false)
		if err != nil {
			return nil, err
		}
		commands = append(commands, cmd)
	}
	evidence, err := m.requestReportEvidence(conversation, report.Evidence)
	return tea.Batch(append(commands, evidence)...), err
}

func (m *Model) requestReportEvidence(conversation *conversationState, refs []protocol.FaceReportEvidenceRef) (tea.Cmd, error) {
	var commands []tea.Cmd
	for _, ref := range refs {
		if task, ok := conversation.Tasks[ref.ID]; ok && task.DetailMode == protocol.FaceDetailModeSummary &&
			(ref.Kind == protocol.FaceReportEvidenceTaskLog || ref.Kind == protocol.FaceReportEvidenceTaskResult) {
			continue
		}
		var cmd tea.Cmd
		var err error
		switch ref.Kind {
		case protocol.FaceReportEvidenceTaskStatus:
			cmd, err = m.requestTask(ref.ID)
		case protocol.FaceReportEvidenceTaskLog:
			if m.detailMode == protocol.FaceDetailModeTransparent {
				log := conversation.TaskLogs[ref.ID]
				if log == nil {
					cmd, err = m.requestTaskLog(ref.ID, 0, 64<<10)
				} else if !log.Loading && !log.EOF && !log.Hidden {
					cmd, err = m.requestTaskLog(ref.ID, log.Offset, 64<<10)
				}
			}
		case protocol.FaceReportEvidenceTaskResult:
			if m.detailMode == protocol.FaceDetailModeTransparent && m.hasFeature(protocol.FaceFeatureTaskResults) {
				cmd, err = m.requestTaskResult(ref.ID)
			}
		case protocol.FaceReportEvidenceRun:
			if m.hasScope(protocol.FaceScopeRunsRead) {
				cmd, err = m.requestRun(ref.ID)
			}
		}
		if err != nil {
			return tea.Batch(commands...), err
		}
		if cmd != nil {
			commands = append(commands, cmd)
		}
	}
	return tea.Batch(commands...), nil
}

func (m *Model) canReferenceRuleAnalysisReport(report protocol.FaceReport) bool {
	if m.state != stateReady || m.activeID == "" || !m.hasFeature(protocol.FaceFeatureRuleAnalysis) ||
		!m.hasScope(protocol.FaceScopeChat) || !m.mayReadReport(report.SubjectKind) ||
		report.SubjectKind != protocol.FaceReportSubjectDelegation || report.ReportKind != protocol.FaceReportKindDelegationTerminal {
		return false
	}
	// Mind 以单独出现的 16 位十六进制报告 ID 识别 Chat 中的显式引用。
	if len(report.ReportID) != 16 {
		return false
	}
	_, err := hex.DecodeString(report.ReportID)
	return err == nil
}

func (m *Model) isRuleAnalysisReport(conversation *conversationState, report protocol.FaceReport) bool {
	delegation := conversation.Delegations.byID[report.SubjectID]
	return m.canReferenceRuleAnalysisReport(report) && delegation.Origin == protocol.FaceDelegationOriginRuleTrigger &&
		delegation.Status.Terminal() && delegation.ReportID == report.ReportID
}

func (m *Model) referenceSelectedRuleAnalysisReport() error {
	conversation := m.activeConversation()
	ids := m.reportIDs(conversation)
	if m.selectedActivity < 0 || m.selectedActivity >= len(ids) {
		return fmt.Errorf("no analysis report is selected")
	}
	report := conversation.Reports.byID[ids[m.selectedActivity]]
	if !m.isRuleAnalysisReport(conversation, report) {
		return fmt.Errorf("selected report cannot be referenced in Chat")
	}
	draft := m.composer.Value()
	if strings.HasPrefix(draft, "/") {
		return fmt.Errorf("finish or clear the command before adding a report reference")
	}
	reference := "Rule analysis report: " + report.ReportID
	if !slices.Contains(strings.Split(draft, "\n"), reference) {
		if draft != "" && !strings.HasSuffix(draft, "\n") {
			draft += "\n"
		}
		draft += reference + "\n"
	}
	limit := m.limits.MaxChatContentBytes
	if limit <= 0 {
		limit = protocol.MaxFaceChatContentBytes
	}
	if len(draft) > limit {
		return fmt.Errorf("report reference would exceed the %d byte message limit", limit)
	}
	m.composer.SetValue(draft)
	m.setComposerCursorByteOffset(len(draft))
	conversation.Draft = m.composer.Value()
	conversation.History.edit()
	m.closeOverlay(false)
	m.activityDetail, m.clearUndo = false, false
	m.selection = nil
	m.completionQuery = completionQuery{}
	m.resize(m.width, m.height)
	m.status = "Rule analysis report added to draft"
	return nil
}

func (m *Model) renderReportDetail(conversation *conversationState, report protocol.FaceReport) string {
	if !m.mayReadReport(report.SubjectKind) {
		return "Report unavailable"
	}
	lines := []string{reportLabel(report), report.FinishedAt.Local().Format(time.DateTime)}
	if m.isRuleAnalysisReport(conversation, report) {
		lines = append(lines, "Rule analysis report: "+report.ReportID)
		if m.overlay == overlayActivity && m.activityDetail || m.focus == focusActivity {
			lines = append(lines, "r add to composer")
		}
	}
	if report.SubjectKind == protocol.FaceReportSubjectDelegation {
		lines = append(lines, "/delegation "+sanitizeRemoteText(report.SubjectID))
	}
	if report.SubjectKind == protocol.FaceReportSubjectWork && m.worksAvailable() {
		lines = append(lines, "/work "+sanitizeRemoteText(report.SubjectID))
	}
	for _, ref := range report.Evidence {
		switch ref.Kind {
		case protocol.FaceReportEvidenceTaskStatus:
			line := "Task " + sanitizeRemoteText(ref.ID)
			if task, found := conversation.Tasks[ref.ID]; found {
				line += " · " + string(task.Status)
			}
			lines = append(lines, line)
		case protocol.FaceReportEvidenceTaskLog, protocol.FaceReportEvidenceTaskResult:
			lines = append(lines, m.renderReportTaskEvidence(conversation, ref))
		case protocol.FaceReportEvidenceChat:
			lines = append(lines, "Chat "+sanitizeRemoteText(ref.ID))
		case protocol.FaceReportEvidenceRun:
			if !m.hasScope(protocol.FaceScopeRunsRead) {
				lines = append(lines, "Run · access denied")
				continue
			}
			line := "Run " + sanitizeRemoteText(ref.ID)
			if run, found := conversation.Runs[ref.ID]; found {
				line += " · " + string(run.Status)
			}
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderReportTaskEvidence(conversation *conversationState, ref protocol.FaceReportEvidenceRef) string {
	task, found := conversation.Tasks[ref.ID]
	if m.detailMode != protocol.FaceDetailModeTransparent || found && task.DetailMode == protocol.FaceDetailModeSummary {
		return "Task evidence requires transparent access"
	}
	if ref.Kind == protocol.FaceReportEvidenceTaskLog {
		log := conversation.TaskLogs[ref.ID]
		switch {
		case log == nil:
			return "Task log not loaded"
		case log.Error != "":
			return "Log · " + log.Error
		case log.Hidden:
			return "Log · restricted by task detail mode"
		case log.Loading:
			return "Loading log…"
		case log.Data == "" && log.Truncated && log.EOF:
			return "Log · no longer retained"
		case log.Data == "":
			return "Log · empty"
		default:
			return "Log\n" + log.Data
		}
	}
	if !m.hasFeature(protocol.FaceFeatureTaskResults) {
		return "Structured results are unavailable on this connection"
	}
	result := conversation.TaskResults[ref.ID]
	switch {
	case result == nil:
		return "Task result not loaded"
	case result.Error != "":
		return "Result · " + result.Error
	case result.Loading:
		return "Loading result…"
	case len(result.Blocks) == 0:
		return "Result · no structured blocks"
	default:
		lines := []string{"Result"}
		for _, block := range result.Blocks {
			lines = append(lines, renderResultBlock(block)...)
		}
		return strings.Join(lines, "\n")
	}
}

func taskEvidenceError(code protocol.FaceErrorCode, message string) string {
	switch code {
	case protocol.FaceErrorHandOffline:
		return "Hand offline"
	case protocol.FaceErrorForbidden, protocol.FaceErrorUnauthorized:
		return "Access denied"
	case protocol.FaceErrorLogUnavailable:
		return "Evidence unavailable or expired"
	default:
		return message
	}
}
