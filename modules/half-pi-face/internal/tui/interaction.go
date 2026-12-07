package tui

import (
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const exitArmWindow = 1500 * time.Millisecond

func (m *Model) handleCtrlC() (tea.Model, tea.Cmd) {
	if m.composer.Value() != "" {
		m.clearedDraft = m.composer.Value()
		m.clearUndo = true
		m.clearComposer()
		m.completion = nil
		m.exitArmedUntil = time.Time{}
		if m.hasActiveChat() && m.state != stateOffline {
			m.status = "Input cleared; press Esc to interrupt"
		} else {
			m.status = "Input cleared"
		}
		return m, nil
	}
	if m.hasActiveChat() && m.state != stateOffline {
		m.exitArmedUntil = time.Time{}
		m.status = "Press Esc to interrupt"
		return m, nil
	}
	now := time.Now()
	if !m.exitArmedUntil.IsZero() && now.Before(m.exitArmedUntil) {
		return m, tea.Quit
	}
	m.exitArmSerial++
	serial := m.exitArmSerial
	m.exitArmedUntil = now.Add(exitArmWindow)
	if m.state == stateOffline && m.hasActiveChat() {
		m.status = "Press Ctrl+C again to exit; Chat may still be running in Mind"
	} else {
		m.status = "Press Ctrl+C again to exit"
	}
	return m, tea.Tick(exitArmWindow, func(time.Time) tea.Msg { return exitArmExpiredMsg{serial: serial} })
}

func (m *Model) restoreClearedDraft() {
	if !m.clearUndo || m.composer.Value() != "" {
		return
	}
	m.composer.SetValue(m.clearedDraft)
	if conversation := m.activeConversation(); conversation != nil {
		conversation.Draft = m.clearedDraft
	}
	m.clearedDraft = ""
	m.clearUndo = false
	m.status = "Input restored"
	_ = m.refreshComposerCompletion()
}

func (m *Model) disarmExit() {
	m.exitArmedUntil = time.Time{}
}

func (m *Model) onlineHandIDs() []string {
	ids := make([]string, 0, len(m.hands))
	for id, hand := range m.hands {
		if hand.Connected {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		left, right := m.hands[ids[i]], m.hands[ids[j]]
		leftHost, rightHost := strings.ToLower(left.Hostname), strings.ToLower(right.Hostname)
		if leftHost != rightHost {
			return leftHost < rightHost
		}
		return ids[i] < ids[j]
	})
	return ids
}

func (m *Model) cycleHand(delta int) (tea.Cmd, error) {
	ids := m.onlineHandIDs()
	if len(ids) == 0 {
		m.status = "No online Hands"
		return nil, nil
	}
	active := ""
	if conversation := m.activeConversation(); conversation != nil {
		active = conversation.Summary.ActiveHand
	}
	index := -1
	for current, id := range ids {
		if id == active {
			index = current
			break
		}
	}
	if index < 0 {
		if delta < 0 {
			index = 0
		} else {
			index = -1
		}
	}
	index = (index + delta%len(ids) + len(ids)) % len(ids)
	target := ids[index]
	if target == active && !m.hasActiveChat() {
		m.status = "Already using Hand: " + m.hands[target].Hostname
		return nil, nil
	}
	m.selection = nil
	m.completion = nil
	m.completionQuery = completionQuery{}
	m.clearUndo = false
	m.disarmExit()
	cmd, err := m.selectHand(target)
	if err == nil && m.activeID != "" {
		m.status = "Selecting Hand: " + m.hands[target].Hostname
	}
	return cmd, err
}

func (m *Model) openHandPicker() {
	m.overlay = overlayHands
	m.focus = focusOverlay
	ids := m.onlineHandIDs()
	m.selectedHand = 0
	active := ""
	if conversation := m.activeConversation(); conversation != nil {
		active = conversation.Summary.ActiveHand
	}
	for index, id := range ids {
		if id == active {
			m.selectedHand = index
			break
		}
	}
}

func (m *Model) activeToolKeys() []string {
	conversation := m.activeConversation()
	if conversation == nil {
		return nil
	}
	var keys []string
	for _, tool := range conversation.sortedToolHistory() {
		keys = append(keys, tool.activity.Key)
	}
	for _, requestID := range conversation.ChatOrder {
		chat := conversation.Chats[requestID]
		if chat == nil {
			continue
		}
		for index := range chat.Tools {
			keys = append(keys, toolKey(requestID, &chat.Tools[index], index))
		}
	}
	return keys
}

func toolKey(requestID string, tool *toolActivity, index int) string {
	if tool.Key == "" {
		ordinal := tool.Ordinal
		if ordinal <= 0 {
			ordinal = int64(index + 1)
		}
		tool.Key = requestID + ":" + protocolInt64(ordinal)
	}
	return tool.Key
}

func protocolInt64(value int64) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[index:])
}

func (m *Model) toggleTool(key string) {
	conversation := m.activeConversation()
	if conversation == nil || key == "" {
		return
	}
	if conversation.ExpandedTool == key {
		conversation.ExpandedTool = ""
	} else {
		conversation.ExpandedTool = key
	}
	m.refreshViewport(false)
}

func (m *Model) scrollExpandedTool(visibleLine, delta int) bool {
	conversation := m.activeConversation()
	if conversation == nil || conversation.ExpandedTool == "" {
		return false
	}
	absolute := m.chatViewport.YOffset + visibleLine
	for _, row := range m.toolRows {
		if row.Key != conversation.ExpandedTool {
			continue
		}
		state := conversation.ToolViewports[row.Key]
		switch {
		case row.ArgsStart >= 0 && absolute >= row.ArgsStart && absolute <= row.ArgsEnd:
			state.ArgsOffset = max(0, state.ArgsOffset+delta)
		case row.ResultStart >= 0 && absolute >= row.ResultStart && absolute <= row.ResultEnd:
			state.ResultOffset = max(0, state.ResultOffset+delta)
		default:
			return false
		}
		conversation.ToolViewports[row.Key] = state
		m.refreshViewport(false)
		return true
	}
	return false
}
