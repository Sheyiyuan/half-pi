package tui

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

// NewModel 创建以本地新对话草稿启动的全屏 Face model。
func NewModel(connector client.Connector) *Model {
	composer := textarea.New()
	composer.Placeholder = "Message Half-Pi"
	composer.Prompt = ""
	composer.ShowLineNumbers = false
	composer.CharLimit = protocol.MaxFaceChatContentBytes
	composer.SetWidth(76)
	composer.SetHeight(3)
	_ = composer.Focus()
	view := viewport.New(76, 12)
	view.MouseWheelEnabled = false
	activityView := viewport.New(32, 12)
	activityView.MouseWheelEnabled = false
	local := newConversation("")
	local.Summary.Name = "New chat"
	draftID, err := randomID()
	if err != nil {
		draftID = fmt.Sprintf("draft-%d", time.Now().UnixNano())
	}
	return &Model{
		ctx: context.Background(), connector: connector, generation: 1, state: stateConnecting,
		focus: focusComposer, composer: composer, chatViewport: view, activityViewport: activityView,
		conversations: make(map[string]*conversationState), localDraft: local,
		hands: make(map[string]protocol.HandSummary), pending: make(map[string]pendingRequest),
		outgoingChats: make(map[string]*sendFlow), features: make(map[protocol.FaceFeature]struct{}),
		compactRequests: make(map[string]protocol.FaceConversationCompact),
		detailMode:      protocol.FaceDetailModeTransparent,
		scopes:          make(map[protocol.FaceScope]struct{}), limits: protocol.FaceProtocolLimits{
			MaxChatContentBytes: protocol.MaxFaceChatContentBytes, MaxMessageListLimit: protocol.MaxFaceMessageListLimit,
		},
		commands: NewCommandRegistry(), idSource: randomID,
		draftID: draftID, pathCache: make(map[string]cachedPathCompletion),
		skillCache: make(map[string]protocol.SkillSummary), clipboardWrite: clipboard.WriteAll,
	}
}

// Init 开始第一代连接的认证阶段。
func (m *Model) Init() tea.Cmd {
	return func() tea.Msg { return authenticateMsg{generation: m.generation} }
}

// Update 处理所有终端与网络消息，唯一地修改可见状态。
func (m *Model) Update(message tea.Msg) (tea.Model, tea.Cmd) { //nolint:gocyclo
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		return m, nil
	case authenticateMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.state = stateAuthenticating
		m.status = "Authenticating"
		return m, connectCmd(m.ctx, m.connector, m.generation)
	case connectedMsg:
		if msg.generation != m.generation {
			_ = msg.conn.Close()
			return m, nil
		}
		ready := msg.conn.RegisteredEnvelope()
		registered, err := protocol.DecodePayload[protocol.Registered](&ready)
		if err != nil || ready.Type != protocol.TypeRegistered || registered.ProtocolVersion != protocol.ProtocolVersion {
			_ = msg.conn.Close()
			return m, m.disconnect(fmt.Errorf("Mind returned an invalid registered message"))
		}
		if m.conn != nil {
			_ = m.conn.Close()
		}
		m.conn = msg.conn
		m.state = stateSynchronizing
		m.status = "Synchronizing"
		m.permanentError = false
		m.syncCapabilities, m.syncConversations = false, false
		m.capabilitiesKnown, m.legacyCapabilities, m.capabilityFallback = false, false, false
		m.features = make(map[protocol.FaceFeature]struct{})
		m.scopes = make(map[protocol.FaceScope]struct{})
		capabilities, capErr := m.requestCapabilities()
		conversations, listErr := m.requestConversationList()
		if capErr != nil || listErr != nil {
			return m, m.disconnect(fmt.Errorf("start Face synchronization"))
		}
		return m, tea.Batch(readCmd(m.conn, m.generation), capabilities, conversations)
	case connectionFailedMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		m.permanentError = msg.permanent
		m.state = stateOffline
		m.status = sanitizeRemoteText(msg.err.Error())
		if msg.permanent {
			return m, nil
		}
		cmd, retryAt := retryCmd(m.generation, m.retryAttempt)
		m.retryAttempt++
		m.retryAt = retryAt
		return m, cmd
	case envelopeMsg:
		if msg.generation != m.generation || m.conn == nil {
			return m, nil
		}
		cmd := m.applyEnvelope(msg.env)
		if m.conn == nil {
			return m, cmd
		}
		return m, tea.Batch(cmd, readCmd(m.conn, m.generation))
	case connectionLostMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		return m, m.disconnect(msg.err)
	case sendDoneMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		if pending, ok := m.pending[msg.requestID]; ok {
			pending.Sent = true
			m.pending[msg.requestID] = pending
		}
		if msg.err != nil {
			return m, m.disconnect(msg.err)
		}
		return m, nil
	case retryMsg:
		if msg.generation != m.generation || m.state != stateOffline || m.permanentError {
			return m, nil
		}
		return m, m.startConnection()
	case reportPollMsg:
		if msg.generation != m.generation || m.conn == nil || !m.reportsAvailable() {
			return m, nil
		}
		var cmd tea.Cmd
		conversation := m.activeConversation()
		if conversation != nil && conversation.Reports.synced && m.state == stateReady {
			cmd, _ = m.catchUpReports(conversation)
		}
		var works tea.Cmd
		if m.state == stateReady && m.overlay == overlayActivity && m.activityTab == tabWorks {
			works = m.refreshWorkView()
		}
		return m, tea.Batch(cmd, works, reportPoll(m.generation))
	case completionDebounceMsg:
		if msg.generation != m.generation || msg.serial != m.completionQuery.Serial || m.completionQuery.Kind != completionPath {
			return m, nil
		}
		cmd, err := m.requestPathCompletion(m.completionQuery)
		m.setCommandError(err)
		return m, cmd
	case exitArmExpiredMsg:
		if msg.serial == m.exitArmSerial {
			m.exitArmedUntil = time.Time{}
		}
		return m, nil
	case artifactDownloadResultMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		var notice string
		if msg.err != nil {
			notice = formatArtifactDownloadError(msg.err)
		} else {
			notice = formatArtifactDownloadSuccess(msg.result)
		}
		m.status = notice
		if conversation := m.conversations[msg.conversationID]; conversation != nil {
			conversation.Notice = notice
		} else if conversation := m.activeConversation(); conversation != nil {
			conversation.Notice = notice
		}
		m.refreshViewport(false)
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tea.MouseMsg:
		return m.handleMouse(msg)
	}
	return m, nil
}

func (m *Model) startConnection() tea.Cmd {
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
	m.generation++
	m.state = stateConnecting
	m.status = "Connecting"
	m.retryAt = time.Time{}
	return func() tea.Msg { return authenticateMsg{generation: m.generation} }
}

func (m *Model) disconnect(cause error) tea.Cmd {
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
	for requestID, pending := range m.pending {
		if pending.Operation == protocol.FaceOperationConversationCompact {
			pending.Sent = false
			m.pending[requestID] = pending
			continue
		}
		if pending.Mutation && pending.Sent {
			if conversation := m.conversations[pending.ConversationID]; conversation != nil {
				conversation.Notice = "An operation may have completed while disconnected; state will be reconciled."
			} else if m.localDraft != nil {
				m.localDraft.Notice = "Conversation creation outcome is uncertain; review the refreshed list before retrying."
			}
		}
		m.stopHistoryPaging(pending)
		if pending.Operation == protocol.FaceOperationChatStreamGet {
			m.stopRecovering(pending.ConversationID, pending.TargetID)
		}
		delete(m.pending, requestID)
	}
	if m.flow != nil && m.flow.ConversationID == "" && m.localDraft != nil {
		markChatUnconfirmed(m.localDraft, m.flow.chatKey(), "Conversation creation is unconfirmed. Review the refreshed list before sending again.")
		delete(m.outgoingChats, m.flow.ChatRequestID)
	}
	m.flow = nil
	m.state = stateOffline
	m.clearHistoryDetails()
	m.resetReports()
	m.resetDelegations()
	m.resetWorks()
	m.refreshViewport(false)
	m.status = "Disconnected"
	if cause != nil && !strings.Contains(strings.ToLower(cause.Error()), "closed") {
		m.status = sanitizeRemoteText(cause.Error())
	}
	cmd, retryAt := retryCmd(m.generation, m.retryAttempt)
	m.retryAttempt++
	m.retryAt = retryAt
	return cmd
}

func (m *Model) resize(width, height int) {
	m.width, m.height = width, height
	result := calculateLayout(width, height)
	if !result.TooSmall && !result.Short {
		lineCount := max(3, m.composer.LineCount())
		maxLines := min(10, max(3, height/3-2))
		lines := min(lineCount, maxLines)
		delta := lines - 3
		result.Composer.Y -= delta
		result.Composer.H += delta
		result.Chat.H -= delta
		result.Overlay.H -= delta
		result.Activity.H -= delta
		result.Send.Y = result.Composer.Y + 1
	}
	m.layout = result
	if result.TooSmall {
		return
	}
	m.composer.SetWidth(max(20, result.Composer.W-4))
	m.composer.SetHeight(max(1, result.Composer.H-3))
	m.chatViewport.Width = max(1, result.Chat.W-4)
	m.chatViewport.Height = max(1, result.Chat.H-3)
	m.activityViewport.Width = max(1, result.Activity.W-4)
	m.activityViewport.Height = max(1, result.Activity.H-7)
	if m.overlay == overlayActivity {
		m.activityViewport.Width = max(1, result.Overlay.W-4)
		m.activityViewport.Height = max(1, result.Overlay.H-7)
	}
	m.refreshViewport(false)
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) { //nolint:gocyclo
	key := msg.String()
	if key != "ctrl+c" {
		m.disarmExit()
	}
	if key == "ctrl+l" && m.state == stateOffline {
		m.permanentError = false
		return m, m.startConnection()
	}
	if msg.Paste {
		return m.updateComposer(msg)
	}
	if m.modal != nil {
		return m.handleModalKey(key)
	}
	if m.overlay != overlayNone {
		if model, cmd, consumed := m.handleOverlayKey(msg); consumed {
			return model, cmd
		}
	}
	if len(m.completion) > 0 {
		switch key {
		case "up":
			m.completionIndex = (m.completionIndex - 1 + len(m.completion)) % len(m.completion)
			return m, nil
		case "down":
			m.completionIndex = (m.completionIndex + 1) % len(m.completion)
			return m, nil
		case "tab":
			return m, m.acceptCompletion()
		case "enter":
			completion := m.completion[m.completionIndex]
			if completion.Kind != completionCommand {
				return m, m.acceptCompletion()
			}
			if _, err := m.commands.Parse(m.composer.Value()); err != nil {
				return m, m.acceptCompletion()
			}
		case "esc":
			m.completion = nil
			return m, nil
		}
	}
	switch key {
	case "ctrl+c":
		return m.handleCtrlC()
	case "ctrl+z":
		m.restoreClearedDraft()
		return m, nil
	case "ctrl+n":
		m.newDraftConversation()
		m.refreshViewport(false)
		return m, nil
	case "ctrl+p":
		m.overlay, m.focus, m.selectedOverlay = overlayConversations, focusOverlay, 0
		m.pickerQuery = ""
		return m, nil
	case "ctrl+k":
		m.openPalette()
		return m, nil
	case "ctrl+r":
		m.openHistorySearch()
		return m, nil
	case "ctrl+o":
		m.overlay, m.focus = overlayActivity, focusOverlay
		m.activityDetail = false
		m.normalizeActivityTab()
		return m, nil
	case "ctrl+t":
		m.setFocus(focusChat)
		m.completion = nil
		return m, nil
	case "tab", "f6":
		cmd, err := m.cycleHand(1)
		m.setCommandError(err)
		return m, cmd
	case "shift+tab", "shift+f6", "f18":
		cmd, err := m.cycleHand(-1)
		m.setCommandError(err)
		return m, cmd
	case "pgup":
		m.chatViewport.PageUp()
		m.markScrollState()
		return m, m.maybePageHistory()
	case "pgdown":
		m.chatViewport.PageDown()
		m.markScrollState()
		return m, nil
	case "esc":
		if m.focus == focusChat {
			m.setFocus(focusComposer)
			return m, nil
		}
		if m.hasActiveChat() {
			cmd, err := m.cancelChat("")
			m.setCommandError(err)
			if err == nil {
				m.status = "Cancelling..."
			}
			return m, cmd
		}
		return m, nil
	case "alt+enter", "shift+enter":
		m.composer.InsertString("\n")
		m.resize(m.width, m.height)
		return m, nil
	case "enter":
		if m.focus == focusComposer {
			cmd, err := m.submitComposer()
			m.setCommandError(err)
			m.resize(m.width, m.height)
			m.refreshViewport(true)
			return m, cmd
		}
		if m.focus == focusChat {
			keys := m.activeToolKeys()
			if len(keys) > 0 {
				m.selectedTimeline = min(m.selectedTimeline, len(keys)-1)
				m.toggleTool(keys[m.selectedTimeline])
			}
			return m, nil
		}
	case "up":
		if m.focus == focusComposer && m.composer.Line() == 0 {
			if value, ok := m.activeConversation().History.previous(m.composer.Value()); ok {
				m.composer.SetValue(value)
				return m, nil
			}
		}
	case "down":
		if m.focus == focusComposer && m.composer.Line() == m.composer.LineCount()-1 {
			if value, ok := m.activeConversation().History.next(m.composer.Value()); ok {
				m.composer.SetValue(value)
				return m, nil
			}
		}
	}
	if m.focus == focusComposer {
		return m.updateComposer(msg)
	}
	if m.focus == focusChat {
		if key == "y" {
			m.copySelection()
			return m, nil
		}
		if msg.Type == tea.KeyRunes {
			m.setFocus(focusComposer)
			return m.updateComposer(msg)
		}
		keys := m.activeToolKeys()
		if len(keys) > 0 && (key == "up" || key == "down") {
			if key == "up" {
				m.selectedTimeline = max(0, m.selectedTimeline-1)
			} else {
				m.selectedTimeline = min(len(keys)-1, m.selectedTimeline+1)
			}
			return m, nil
		}
		updated, cmd := m.chatViewport.Update(msg)
		m.chatViewport = updated
		m.markScrollState()
		return m, cmd
	}
	return m.handleFocusedListKey(key)
}

func (m *Model) updateComposer(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	before := m.composer.Value()
	updated, cmd := m.composer.Update(msg)
	m.composer = updated
	value := sanitizeInput(m.composer.Value())
	limit := m.limits.MaxChatContentBytes
	if limit <= 0 {
		limit = protocol.MaxFaceChatContentBytes
	}
	if len(value) > limit {
		value = truncateUTF8Bytes(value, limit)
		m.status = fmt.Sprintf("Input is limited to %d bytes", limit)
	}
	if value != m.composer.Value() {
		m.composer.SetValue(value)
	}
	if before != m.composer.Value() {
		m.selection = nil
		m.exitArmedUntil = time.Time{}
		m.clearUndo = false
		if conversation := m.activeConversation(); conversation != nil {
			conversation.History.edit()
			conversation.Draft = m.composer.Value()
		}
		completionCmd := m.refreshComposerCompletion()
		m.resize(m.width, m.height)
		return m, tea.Batch(cmd, completionCmd)
	}
	return m, cmd
}

func (m *Model) handleModalKey(key string) (tea.Model, tea.Cmd) {
	if m.modal.Resolving {
		if key == "esc" {
			m.status = "Waiting for the authoritative approval result"
		}
		return m, nil
	}
	decisions := approvalDecisions(m.modal.Approval)
	switch key {
	case "left", "up", "shift+tab":
		m.modal.Choice = (m.modal.Choice + len(decisions) - 1) % len(decisions)
	case "right", "down", "tab":
		m.modal.Choice = (m.modal.Choice + 1) % len(decisions)
	case "enter":
		cmd, err := m.resolveApproval(m.modal.Approval.ApprovalID, decisions[m.modal.Choice], "")
		m.setCommandError(err)
		return m, cmd
	case "esc":
		m.modal = nil
		m.focus = focusComposer
	}
	return m, nil
}

func (m *Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) { //nolint:gocyclo
	key := msg.String()
	if key == "esc" {
		if m.overlay == overlayActivity && m.activityDetail {
			m.activityDetail = false
			m.selection = nil
			return m, nil, true
		}
		m.closeOverlay(true)
		return m, nil, true
	}
	if m.overlay == overlayHands {
		ids := m.onlineHandIDs()
		switch key {
		case "up":
			if len(ids) > 0 {
				m.selectedHand = (m.selectedHand - 1 + len(ids)) % len(ids)
			}
		case "down":
			if len(ids) > 0 {
				m.selectedHand = (m.selectedHand + 1) % len(ids)
			}
		case "enter":
			if len(ids) > 0 {
				cmd, err := m.selectHand(ids[m.selectedHand])
				m.setCommandError(err)
				if err == nil {
					m.closeOverlay(false)
				}
				return m, cmd, true
			}
		}
		return m, nil, true
	}
	if m.overlay == overlayPalette {
		if key == "up" || key == "down" || key == "enter" || key == "tab" {
			return m, nil, false
		}
		model, cmd := m.updateComposer(msg)
		return model, cmd, true
	}
	if m.overlay == overlayHistory {
		switch key {
		case "backspace":
			runes := []rune(m.historyQuery)
			if len(runes) > 0 {
				m.historyQuery = string(runes[:len(runes)-1])
			}
			m.filterHistory()
			return m, nil, true
		default:
			if msg.Type == tea.KeyRunes {
				m.historyQuery += string(msg.Runes)
				m.filterHistory()
				return m, nil, true
			}
		}
	}
	if m.overlay == overlayConversations {
		switch key {
		case "backspace":
			runes := []rune(m.pickerQuery)
			if len(runes) > 0 {
				m.pickerQuery = string(runes[:len(runes)-1])
			}
			m.selectedOverlay = 0
			return m, nil, true
		default:
			if msg.Type == tea.KeyRunes {
				m.pickerQuery += string(msg.Runes)
				m.selectedOverlay = 0
				return m, nil, true
			}
		}
	}
	if m.overlay == overlayActivity && key == "c" {
		cmd, err := m.cancelActivitySelection()
		m.setCommandError(err)
		return m, cmd, true
	}
	if m.overlay == overlayActivity && m.activityTab == tabDelegations && key == "a" {
		m.openDelegationApproval()
		return m, nil, true
	}
	if m.overlay == overlayActivity && m.activityTab == tabWorks {
		if cmd, consumed := m.handleWorkActivityKey(key); consumed {
			return m, cmd, true
		}
	}
	if m.overlay == overlayActivity && m.activityDetail {
		switch key {
		case "enter":
			m.activityDetail = false
		case "up":
			m.activityViewport.LineUp(1)
		case "down":
			m.activityViewport.LineDown(1)
		case "pgup":
			m.activityViewport.PageUp()
		case "pgdown":
			m.activityViewport.PageDown()
		case "y":
			m.copySelection()
		case "r":
			if m.activityTab == tabReports {
				m.setCommandError(m.referenceSelectedRuleAnalysisReport())
			}
		default:
			return m, nil, true
		}
		return m, nil, true
	}
	items := m.overlayItemCount()
	switch key {
	case "pgup":
		if m.overlay == overlayActivity && m.activityTab == tabReports {
			cmd, err := m.requestReports(m.activeConversation(), reportPageOlder)
			m.setCommandError(err)
			return m, cmd, true
		}
		fallthrough
	case "pgdown":
		if m.overlay == overlayActivity && m.activityTab == tabDelegations {
			cmd, err := m.pageDelegations(key == "pgup")
			m.setCommandError(err)
			return m, cmd, true
		}
	case "c":
		if m.overlay == overlayActivity && m.activityTab == tabDelegations {
			cmd, err := m.cancelActivitySelection()
			m.setCommandError(err)
			return m, cmd, true
		}
	case "up":
		if items > 0 {
			if m.overlay == overlayActivity {
				m.selectedActivity = (m.selectedActivity - 1 + items) % items
				m.activityViewport.GotoTop()
			} else {
				m.selectedOverlay = (m.selectedOverlay - 1 + items) % items
			}
		}
		return m, nil, true
	case "down":
		if items > 0 {
			if m.overlay == overlayActivity {
				m.selectedActivity = (m.selectedActivity + 1) % items
				m.activityViewport.GotoTop()
			} else {
				m.selectedOverlay = (m.selectedOverlay + 1) % items
			}
		}
		return m, nil, true
	case "left", "right":
		if m.overlay == overlayActivity {
			m.moveActivityTab(key == "right")
			return m, nil, true
		}
	case "enter":
		switch m.overlay {
		case overlayConversations:
			cmd, err := m.selectConversationOverlay()
			m.setCommandError(err)
			return m, cmd, true
		case overlayHistory:
			if m.selectedOverlay < len(m.completion) {
				m.composer.SetValue(m.completion[m.selectedOverlay].Insert)
				m.overlay, m.completion, m.focus = overlayNone, nil, focusComposer
			}
			return m, nil, true
		case overlayActivity:
			if m.activityTab != tabWorks {
				m.activityDetail = true
			}
			m.activityViewport.GotoTop()
			cmd, err := m.activateActivitySelection()
			m.setCommandError(err)
			return m, cmd, true
		}
	}
	return m, nil, true
}

func (m *Model) handleFocusedListKey(key string) (tea.Model, tea.Cmd) {
	if m.focus == focusActivity {
		switch key {
		case "left", "right":
			m.moveActivityTab(key == "right")
		case "up":
			m.selectedActivity = max(0, m.selectedActivity-1)
		case "down":
			m.selectedActivity++
		case "pgup":
			if m.activityTab == tabReports {
				cmd, err := m.requestReports(m.activeConversation(), reportPageOlder)
				m.setCommandError(err)
				return m, cmd
			}
			fallthrough
		case "pgdown":
			if m.activityTab == tabDelegations {
				cmd, err := m.pageDelegations(key == "pgup")
				m.setCommandError(err)
				return m, cmd
			}
		case "enter":
			cmd, err := m.activateActivitySelection()
			m.setCommandError(err)
			return m, cmd
		case "c":
			cmd, err := m.cancelActivitySelection()
			m.setCommandError(err)
			return m, cmd
		case "r":
			if m.activityTab == tabReports {
				m.setCommandError(m.referenceSelectedRuleAnalysisReport())
			}
		}
	}
	return m, nil
}

func (m *Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	event := tea.MouseEvent(msg)
	activityArea := m.layout.Activity
	conversationArea := rect{}
	if m.overlay == overlayActivity {
		activityArea = m.layout.Overlay
	}
	if m.overlay == overlayConversations {
		conversationArea = m.layout.Overlay
	}
	if m.layout.TooSmall {
		return m, nil
	}
	if m.handleSelectionMouse(event) {
		return m, nil
	}
	if event.IsWheel() {
		if m.layout.Chat.contains(event.X, event.Y) {
			delta := 3
			if event.Button == tea.MouseButtonWheelUp {
				delta = -3
			}
			if m.scrollExpandedTool(event.Y-m.layout.Chat.Y-2, delta) {
				return m, nil
			}
		}
		if m.overlay == overlayConversations {
			if event.Button == tea.MouseButtonWheelUp {
				m.selectedOverlay = max(0, m.selectedOverlay-1)
			} else {
				m.selectedOverlay = min(len(m.filteredConversationIDs()), m.selectedOverlay+1)
			}
			return m, nil
		}
		if m.overlay == overlayActivity {
			if event.Button == tea.MouseButtonWheelUp {
				m.selectedActivity = max(0, m.selectedActivity-1)
			} else {
				m.selectedActivity = min(max(0, m.activityItemCount()-1), m.selectedActivity+1)
			}
			return m, nil
		}
		if m.layout.Chat.contains(event.X, event.Y) {
			if event.Button == tea.MouseButtonWheelUp {
				m.chatViewport.LineUp(3)
			} else if event.Button == tea.MouseButtonWheelDown {
				m.chatViewport.LineDown(3)
			}
			m.markScrollState()
			return m, m.maybePageHistory()
		}
		if m.overlay == overlayActivity && activityArea.contains(event.X, event.Y) {
			if event.Button == tea.MouseButtonWheelUp {
				m.selectedActivity = max(0, m.selectedActivity-1)
			} else {
				m.selectedActivity = min(max(0, m.activityItemCount()-1), m.selectedActivity+1)
			}
		}
		return m, nil
	}
	if event.Action != tea.MouseActionPress || event.Button != tea.MouseButtonLeft {
		return m, nil
	}
	if m.layout.Header.contains(event.X, event.Y) && event.X >= m.width/2 {
		m.openHandPicker()
		return m, nil
	}
	if m.modal != nil {
		if m.modal.Approval.Delegation != nil {
			return m, nil
		}
		if event.Y >= m.layout.Overlay.Y+6 {
			relative := max(0, event.X-m.layout.Overlay.X)
			decisions := approvalDecisions(m.modal.Approval)
			m.modal.Choice = min(len(decisions)-1, relative*len(decisions)/max(1, m.layout.Overlay.W))
			cmd, err := m.resolveApproval(m.modal.Approval.ApprovalID, decisions[m.modal.Choice], "")
			m.setCommandError(err)
			return m, cmd
		}
		return m, nil
	}
	if m.layout.Send.contains(event.X, event.Y) {
		if m.hasActiveChat() {
			cmd, err := m.cancelChat("")
			m.setCommandError(err)
			return m, cmd
		}
		cmd, err := m.submitComposer()
		m.setCommandError(err)
		return m, cmd
	}
	if m.layout.Composer.contains(event.X, event.Y) {
		m.setFocus(focusComposer)
		return m, nil
	}
	if m.overlay == overlayConversations && conversationArea.contains(event.X, event.Y) {
		row := event.Y - conversationArea.Y - 4
		if row >= 0 && row <= len(m.filteredConversationIDs()) {
			m.selectedOverlay = row
			cmd, err := m.selectConversationOverlay()
			m.setCommandError(err)
			return m, cmd
		}
	}
	if m.overlay == overlayActivity && activityArea.contains(event.X, event.Y) {
		m.setFocus(focusActivity)
		row := event.Y - activityArea.Y - 4
		start, end := m.activityListWindow(m.activityItemCount())
		if row >= 0 && row < end-start {
			m.selectedActivity = start + row
		}
		if event.Y == activityArea.Y+2 {
			m.selectActivityTabAt(event.X - activityArea.X - 2)
		}
		return m, nil
	}
	if m.layout.Chat.contains(event.X, event.Y) {
		m.setFocus(focusChat)
	}
	return m, nil
}

func (m *Model) setFocus(target focusTarget) {
	m.focus = target
	if target == focusComposer {
		_ = m.composer.Focus()
	} else {
		m.composer.Blur()
	}
}

func (m *Model) hasActiveChat() bool {
	conversation := m.activeConversation()
	if conversation == nil {
		return false
	}
	for _, chat := range conversation.Chats {
		if chat.active() {
			return true
		}
	}
	return false
}

func (m *Model) setCommandError(err error) {
	if err != nil {
		m.status = err.Error()
	}
}

func (m *Model) openPalette() {
	m.overlayDraft = m.composer.Value()
	m.overlay, m.focus = overlayPalette, focusOverlay
	m.composer.SetValue("/")
	m.completion = m.commands.palette(m, "")
	m.completionIndex = 0
	_ = m.composer.Focus()
}

func (m *Model) closeOverlay(restorePaletteDraft bool) {
	if m.overlay == overlayPalette {
		if restorePaletteDraft {
			m.composer.SetValue(m.overlayDraft)
			if conversation := m.activeConversation(); conversation != nil {
				conversation.Draft = m.overlayDraft
			}
		}
		m.overlayDraft = ""
	}
	m.overlay, m.completion = overlayNone, nil
	m.focus = focusComposer
	_ = m.composer.Focus()
}

func (m *Model) openHistorySearch() {
	conversation := m.activeConversation()
	if conversation == nil {
		return
	}
	m.overlay, m.focus = overlayHistory, focusOverlay
	m.historyQuery = ""
	m.filterHistory()
	m.selectedOverlay = 0
}

func (m *Model) filterHistory() {
	conversation := m.activeConversation()
	if conversation == nil {
		m.completion = nil
		return
	}
	m.completion = m.completion[:0]
	for index := len(conversation.History.entries) - 1; index >= 0; index-- {
		entry := conversation.History.entries[index]
		if fuzzyMatch(entry, m.historyQuery) {
			m.completion = append(m.completion, Completion{Label: entry, Insert: entry})
		}
	}
	if m.selectedOverlay >= len(m.completion) {
		m.selectedOverlay = max(0, len(m.completion)-1)
	}
}

func (m *Model) acceptCompletion() tea.Cmd {
	if m.completionIndex < 0 || m.completionIndex >= len(m.completion) {
		return nil
	}
	completion := m.completion[m.completionIndex]
	value := m.composer.Value()
	if m.overlay == overlayPalette {
		m.composer.SetValue(completion.Insert)
		m.overlayDraft = ""
		m.overlay, m.focus = overlayNone, focusComposer
		if conversation := m.activeConversation(); conversation != nil {
			conversation.Draft = m.composer.Value()
		}
		m.completion = nil
		return nil
	}
	start, end := completion.TokenStart, completion.TokenEnd
	if start < 0 || end < start || end > len(value) {
		return nil
	}
	insert := completion.Insert
	conversation := m.activeConversation()
	switch completion.Kind {
	case completionPath:
		if completion.Path == nil || conversation == nil || !safeRemoteReference(completion.Path.Path) {
			return nil
		}
		pathValue := completion.Path.Path
		if completion.Path.IsDir {
			pathValue = strings.TrimSuffix(pathValue, "/") + "/"
		}
		insert = "@" + quoteReference(pathValue)
		conversation.PathReferences[insert] = protocol.FacePathReference{
			Token: insert, HandID: m.completionQuery.HandID, Path: strings.TrimSuffix(completion.Path.Path, "/"),
		}
	case completionSkill:
		if completion.Skill == nil || conversation == nil {
			return nil
		}
		insert = "$" + quoteReference(completion.Skill.Name)
		conversation.SkillReferences[completion.Skill.Name] = protocol.FaceSkillReference{
			Name: completion.Skill.Name, Revision: completion.Skill.Revision, Digest: completion.Skill.Digest,
		}
	case completionCommand:
		insert = completion.Insert
	}
	m.composer.SetValue(value[:start] + insert + value[end:])
	m.setComposerCursorByteOffset(start + len(insert))
	if conversation != nil {
		conversation.Draft = m.composer.Value()
	}
	m.completion = nil
	if completion.Kind == completionPath && completion.Path != nil && completion.Path.IsDir {
		return m.refreshComposerCompletion()
	}
	return nil
}

func (m *Model) setComposerCursorByteOffset(offset int) {
	value := m.composer.Value()
	offset = min(max(0, offset), len(value))
	for offset > 0 && !utf8.ValidString(value[:offset]) {
		offset--
	}
	prefix := value[:offset]
	targetLine := strings.Count(prefix, "\n")
	currentLine := strings.Count(value, "\n")
	for line := currentLine; line > targetLine; line-- {
		m.composer.CursorUp()
	}
	columnStart := strings.LastIndex(prefix, "\n") + 1
	m.composer.SetCursor(utf8.RuneCountInString(prefix[columnStart:]))
}

func (m *Model) overlayItemCount() int {
	switch m.overlay {
	case overlayConversations:
		return len(m.filteredConversationIDs()) + 1
	case overlayHistory, overlayPalette:
		return len(m.completion)
	case overlayActivity:
		return m.activityItemCount()
	case overlayHands:
		return len(m.onlineHandIDs())
	default:
		return 0
	}
}

func (m *Model) selectConversationOverlay() (tea.Cmd, error) {
	if m.selectedOverlay == 0 {
		m.newDraftConversation()
		m.refreshViewport(false)
		return nil, nil
	}
	index := m.selectedOverlay - 1
	ids := m.filteredConversationIDs()
	if index < 0 || index >= len(ids) {
		return nil, nil
	}
	return m.openConversation(ids[index])
}

func (m *Model) filteredConversationIDs() []string {
	if m.pickerQuery == "" {
		return m.conversationOrder
	}
	result := make([]string, 0, len(m.conversationOrder))
	for _, id := range m.conversationOrder {
		conversation := m.conversations[id]
		if conversation != nil && fuzzyMatch(conversation.Summary.Name+" "+id, m.pickerQuery) {
			result = append(result, id)
		}
	}
	return result
}

func (m *Model) markScrollState() {
	if conversation := m.activeConversation(); conversation != nil {
		conversation.AtBottom = m.chatViewport.AtBottom()
		conversation.ScrollOffset = m.chatViewport.YOffset
		if conversation.AtBottom {
			conversation.NewContent = false
		}
	}
}

func (m *Model) maybePageHistory() tea.Cmd {
	conversation := m.activeConversation()
	if conversation == nil || m.activeID == "" || m.chatViewport.YOffset > 2 {
		return nil
	}
	var messages, tools tea.Cmd
	if conversation.HasMore && !conversation.Paging && m.hasFeature(protocol.FaceFeatureMessagePaging) {
		cmd, err := m.requestMessages(conversation.NextBeforeSeq, 0)
		m.setCommandError(err)
		messages = cmd
	}
	if conversation.ToolNextCursor != "" && !conversation.ToolPaging && m.hasFeature(protocol.FaceFeatureHistoryPaging) {
		cmd, err := m.requestToolHistory(conversation)
		m.setCommandError(err)
		tools = cmd
	}
	return tea.Batch(messages, tools)
}
