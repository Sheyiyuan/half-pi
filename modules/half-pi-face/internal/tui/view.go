package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

var (
	colorPrimary = lipgloss.AdaptiveColor{Light: "24", Dark: "81"}
	colorMuted   = lipgloss.AdaptiveColor{Light: "242", Dark: "245"}
	colorSuccess = lipgloss.AdaptiveColor{Light: "28", Dark: "42"}
	colorWarning = lipgloss.AdaptiveColor{Light: "130", Dark: "214"}
	colorDanger  = lipgloss.AdaptiveColor{Light: "160", Dark: "203"}
	colorAccent  = lipgloss.AdaptiveColor{Light: "90", Dark: "177"}
	colorBorder  = lipgloss.AdaptiveColor{Light: "250", Dark: "238"}
)

// View 渲染当前全屏工作台。
func (m *Model) View() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.layout.TooSmall {
		message := lipgloss.NewStyle().Bold(true).Foreground(colorWarning).Render("Terminal size is too small")
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, message)
	}
	header := m.renderHeader()
	content := m.renderContent()
	composer := m.renderComposer()
	footer := m.renderFooter()
	return lipgloss.JoinVertical(lipgloss.Left, header, content, composer, footer)
}

func (m *Model) renderHeader() string {
	title := "New chat"
	if conversation := m.activeConversation(); conversation != nil {
		title = conversationTitle(conversation.Summary)
	}
	left := lipgloss.NewStyle().Bold(true).Foreground(colorPrimary).Render("Half-Pi") + "  " + title
	right := string(m.state)
	if m.state == stateReady {
		right = lipgloss.NewStyle().Foreground(colorSuccess).Render("ready")
	}
	if conversation := m.activeConversation(); conversation != nil {
		mode := conversation.Summary.Mode
		if mode == "" {
			mode = "normal"
		}
		hand := conversation.Summary.ActiveHand
		if hand == "" {
			hand = "none"
		} else if summary, ok := m.hands[hand]; ok && summary.Hostname != "" {
			hand = summary.Hostname
		}
		activity := len(conversation.Approvals) + len(conversation.Runs) + len(conversation.Tasks)
		right = mode + "  Hand:" + hand + fmt.Sprintf("  Activity:%d  ", activity) + right
	}
	space := max(1, m.width-ansi.StringWidth(left)-ansi.StringWidth(right)-2)
	return fitLine(left+strings.Repeat(" ", space)+right, m.width)
}

func (m *Model) renderContent() string {
	if m.modal != nil {
		return renderPanel("Approval", m.renderApprovalModal(), m.layout.Overlay, true)
	}
	if m.overlay != overlayNone {
		switch m.overlay {
		case overlayConversations:
			return renderPanel("Conversations", m.renderConversations(), m.layout.Overlay, true)
		case overlayActivity:
			return renderPanel("Activity", m.renderActivity(), m.layout.Overlay, true)
		case overlayPalette:
			return renderPanel("Command palette", m.renderCompletions(), m.layout.Overlay, true)
		case overlayHistory:
			return renderPanel("Input history", m.renderHistorySearch(), m.layout.Overlay, true)
		case overlayHands:
			return renderPanel("Select Hand", m.renderHands(), m.layout.Overlay, true)
		}
	}
	chat := renderPanel("Chat", m.renderSelected(selectionTimeline, m.chatViewport.View()), m.layout.Chat, m.focus == focusChat || m.focus == focusComposer)
	chat = m.overlayComposerCompletions(chat)
	return chat
}

func (m *Model) overlayComposerCompletions(chat string) string {
	if len(m.completion) == 0 || m.overlay != overlayNone {
		return chat
	}
	height := min(len(m.completion)+3, max(4, m.layout.Chat.H-2))
	panel := renderPanel("Completions", m.renderCompletions(), rect{W: m.layout.Chat.W, H: height}, true)
	chatLines := strings.Split(chat, "\n")
	panelLines := strings.Split(panel, "\n")
	start := max(0, len(chatLines)-len(panelLines))
	copy(chatLines[start:], panelLines[max(0, len(panelLines)-len(chatLines)):])
	return strings.Join(chatLines, "\n")
}

func (m *Model) renderComposer() string {
	action := "Send"
	actionStyle := lipgloss.NewStyle().Bold(true).Foreground(colorSuccess)
	if m.hasActiveChat() {
		action = "Cancel"
		actionStyle = actionStyle.Foreground(colorDanger)
	} else if m.state != stateReady {
		action = "Waiting"
		actionStyle = actionStyle.Foreground(colorMuted)
	} else if strings.HasPrefix(m.composer.Value(), "/") {
		action = "Run"
	} else if !m.hasScope(protocol.FaceScopeChat) ||
		m.activeID == "" && (!m.hasScope(protocol.FaceScopeSessionsRead) || !m.hasScope(protocol.FaceScopeSessionsWrite)) {
		action = "No access"
		actionStyle = actionStyle.Foreground(colorMuted)
	}
	innerWidth := max(1, m.layout.Composer.W-2)
	label := lipgloss.NewStyle().Foreground(colorMuted).Render("Compose")
	button := actionStyle.Render(action)
	line := label + strings.Repeat(" ", max(1, innerWidth-ansi.StringWidth(label)-ansi.StringWidth(button))) + button
	body := line + "\n" + m.composer.View()
	return renderPanel("", body, m.layout.Composer, m.focus == focusComposer)
}

func (m *Model) renderFooter() string {
	status := sanitizeRemoteText(m.status)
	if status == "" {
		status = string(m.state)
	}
	conversation := m.activeConversation()
	if conversation != nil && conversation.Notice != "" {
		status = conversation.Notice
	}
	left := status
	right := "Ctrl+P conversations  Ctrl+O activity  Ctrl+T timeline"
	if conversation != nil && conversation.NewContent {
		right = "New content  " + right
	}
	space := max(1, m.width-ansi.StringWidth(left)-ansi.StringWidth(right)-2)
	return lipgloss.NewStyle().Foreground(colorMuted).Render(fitLine(left+strings.Repeat(" ", space)+right, m.width))
}

func (m *Model) renderConversations() string {
	if m.capabilitiesKnown && !m.hasScope("face:sessions:read") {
		return "Conversation access is unavailable."
	}
	selected := m.selectedOverlay
	lines := []string{"Search: " + m.pickerQuery, ""}
	ids := m.filteredConversationIDs()
	lines = append(lines, selectableLine("+ New chat", selected == 0))
	for index, id := range ids {
		conversation := m.conversations[id]
		if conversation == nil {
			continue
		}
		label := conversationTitle(conversation.Summary)
		if id == m.activeID {
			label = "* " + label
		}
		for _, chat := range conversation.Chats {
			if !chat.Terminal {
				label += " [active]"
				break
			}
		}
		if len(conversation.Approvals) > 0 {
			label += " [approval]"
		}
		lines = append(lines, selectableLine(label, selected == index+1))
	}
	if len(ids) == 0 && m.state == stateSynchronizing {
		lines = append(lines, "Loading...")
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderActivity() string {
	tabs := m.availableActivityTabs()
	if len(tabs) == 0 {
		return "No activity permissions."
	}
	m.normalizeActivityTab()
	var tabLabels []string
	for _, tab := range tabs {
		label := activityTabName(tab)
		if tab == m.activityTab {
			label = lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render("[" + label + "]")
		}
		tabLabels = append(tabLabels, label)
	}
	lines := []string{strings.Join(tabLabels, " "), ""}
	ids := m.activityIDs()
	conversation := m.activeConversation()
	if m.activityTab == tabWorks && conversation != nil {
		lines[1] = m.workActions(conversation)
	}
	start, end := m.activityListWindow(len(ids))
	for index := start; index < end; index++ {
		id := ids[index]
		line := id
		switch m.activityTab {
		case tabApprovals:
			approval := conversation.Approvals[id]
			line = "pending  " + approval.Tool
			if approval.Delegation != nil {
				line += " · " + sanitizeRemoteText(approval.Delegation.HandID)
			}
		case tabRuns:
			run := conversation.Runs[id]
			line = string(run.Status) + "  " + run.Tool
			if output := conversation.RunOutput[id]; output != nil && output.Gap {
				line += "  [gap]"
			}
		case tabTasks:
			task := conversation.Tasks[id]
			line = string(task.Status) + "  " + task.Tool
			if task.Stale {
				line += "  [stale]"
			}
			if task.Truncated {
				line += "  [truncated]"
			}
		case tabReports:
			line = reportLabel(conversation.Reports.byID[id])
		case tabDelegations:
			line = delegationLabel(conversation.Delegations.byID[id])
		case tabWorks:
			line = workLabel(conversation.Works.get(id), id)
		}
		lines = append(lines, selectableLine(line, index == m.selectedActivity))
	}
	if len(ids) == 0 {
		lines = append(lines, "No items")
	}
	if len(ids) > 0 && m.selectedActivity < len(ids) {
		m.refreshActivityViewport()
		focus := "list"
		if m.activityDetail {
			focus = "detail"
		}
		lines = append(lines, "", "["+focus+"]", m.renderSelected(selectionActivity, m.activityViewport.View()))
	}
	if m.activityTab == tabDelegations && conversation != nil {
		var actions []string
		if conversation.Delegations.next != "" {
			actions = append(actions, "PgUp older")
		}
		if conversation.Delegations.cursor != "" {
			actions = append(actions, "PgDn latest")
		}
		if len(ids) > 0 && m.selectedActivity < len(ids) && !m.activityDetail &&
			m.hasScope(protocol.FaceScopeTasksCancel) && !conversation.Delegations.byID[ids[m.selectedActivity]].Status.Terminal() {
			actions = append(actions, "c cancel")
		}
		if len(actions) > 0 {
			lines = append(lines, strings.Join(actions, "  "))
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderActivityDetail(id string) string {
	conversation := m.activeConversation()
	switch m.activityTab {
	case tabReports:
		return m.renderReportDetail(conversation, conversation.Reports.byID[id])
	case tabDelegations:
		return m.renderDelegationDetail(conversation, conversation.Delegations.byID[id])
	case tabWorks:
		return m.renderWorkDetail(conversation, id)
	case tabApprovals:
		approval := conversation.Approvals[id]
		return fmt.Sprintf("%sTool: %s\nReason: %s\nExpires: %s", renderApprovalBinding(approval),
			approval.Tool, approval.Reason, approval.ExpiresAt.Local().Format(time.DateTime))
	case tabRuns:
		output := conversation.RunOutput[id]
		if output == nil || !m.hasScope("face:runs:output") {
			return "No foreground output"
		}
		var lines []string
		if output.Gap {
			lines = append(lines, "Output may be incomplete")
		}
		for _, chunk := range output.Chunks {
			lines = append(lines, string(chunk.Kind)+": "+chunk.Data)
		}
		return strings.Join(lines, "\n")
	case tabTasks:
		log := conversation.TaskLogs[id]
		var lines []string
		if log == nil {
			lines = append(lines, "Log not loaded")
		} else {
			if log.Truncated {
				lines = append(lines, "[log truncated]")
			}
			if log.EOF {
				lines = append(lines, "[log terminal]")
			}
			lines = append(lines, "log:")
			lines = append(lines, strings.Split(log.Data, "\n")...)
		}
		result := conversation.TaskResults[id]
		if result == nil || result.Loading {
			lines = append(lines, "result: loading...")
		} else if result.Loaded {
			lines = append(lines, "result:")
			for _, block := range result.Blocks {
				lines = append(lines, renderResultBlock(block)...)
			}
		}
		return strings.Join(lines, "\n")
	default:
		return ""
	}
}

func (m *Model) refreshActivityViewport() {
	ids := m.activityIDs()
	if len(ids) == 0 {
		m.activityViewport.SetContent("")
		return
	}
	m.selectedActivity = min(max(0, m.selectedActivity), len(ids)-1)
	offset := m.activityViewport.YOffset
	m.activityViewport.SetContent(m.renderActivityDetail(ids[m.selectedActivity]))
	m.activityViewport.SetYOffset(offset)
}

func (m *Model) renderHands() string {
	ids := m.onlineHandIDs()
	if len(ids) == 0 {
		return "No online Hands"
	}
	lines := make([]string, 0, len(ids))
	for index, id := range ids {
		hand := m.hands[id]
		label := fmt.Sprintf("%s  %s/%s  %s", hand.Hostname, hand.OS, hand.Arch, id)
		lines = append(lines, selectableLine(label, index == m.selectedHand))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderApprovalModal() string {
	approval := m.modal.Approval
	choices := []string{"Deny once", "Allow once"}
	if approval.Delegation == nil {
		choices = append(choices, "Deny session", "Allow session")
	}
	for index := range choices {
		choices[index] = selectableLine(choices[index], index == m.modal.Choice)
	}
	state := ""
	if m.modal.Resolving {
		state = "\n\nResolving..."
	}
	arguments := approval.ArgsDigest
	if approval.Args != nil {
		arguments = strings.Join(renderToolArgs(approval.Args), "\n")
	}
	return fmt.Sprintf("%sTool: %s\nReason: %s\nArguments: %s\nDigest: %s\nExpires: %s\n\n%s%s",
		renderApprovalBinding(approval), approval.Tool, approval.Reason, arguments, sanitizeRemoteText(approval.ArgsDigest),
		approval.ExpiresAt.Local().Format(time.DateTime), strings.Join(choices, "   "), state)
}

func renderApprovalBinding(approval protocol.ApprovalRequest) string {
	binding := approval.Delegation
	if binding == nil {
		if approval.TargetNode == "" {
			return ""
		}
		return fmt.Sprintf("Hand: %s\n", sanitizeRemoteText(approval.TargetNode))
	}
	return fmt.Sprintf("Delegation: %s\nHand: %s · Step %d · Policy %s\n", sanitizeRemoteText(binding.DelegationID),
		sanitizeRemoteText(binding.HandID), binding.Step, sanitizeRemoteText(binding.PolicyVersion))
}

func (m *Model) renderCompletions() string {
	if len(m.completion) == 0 {
		return "No matching commands"
	}
	start := max(0, m.completionIndex-maxVisibleCompletions+1)
	end := min(len(m.completion), start+maxVisibleCompletions)
	lines := make([]string, 0, end-start)
	for index := start; index < end; index++ {
		completion := m.completion[index]
		line := completion.Label
		if completion.Description != "" {
			line += "  " + lipgloss.NewStyle().Foreground(colorMuted).Render(completion.Description)
		}
		lines = append(lines, selectableLine(line, index == m.completionIndex))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderHistorySearch() string {
	if len(m.completion) == 0 {
		return "Search: " + m.historyQuery + "\n\nNo input history"
	}
	lines := []string{"Search: " + m.historyQuery, ""}
	for index, item := range m.completion {
		lines = append(lines, selectableLine(strings.ReplaceAll(item.Label, "\n", " "), index == m.selectedOverlay))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) refreshViewport(newContent bool) {
	conversation := m.activeConversation()
	if conversation == nil || m.layout.TooSmall || m.chatViewport.Width <= 0 {
		return
	}
	wasBottom := conversation.AtBottom || m.chatViewport.AtBottom()
	yOffset := m.chatViewport.YOffset
	m.chatViewport.SetContent(m.renderChatContent(conversation, m.chatViewport.Width))
	if wasBottom {
		m.chatViewport.GotoBottom()
		conversation.AtBottom = true
		conversation.NewContent = false
	} else {
		m.chatViewport.SetYOffset(yOffset)
		if newContent {
			conversation.NewContent = true
		}
	}
}

func (m *Model) renderChatContent(conversation *conversationState, width int) string {
	var sections []string
	m.toolRows = nil
	line := 0
	appendSection := func(content, toolKey string) {
		if len(sections) > 0 {
			// sections 之间用一个空行连接：跳过该空行即下一段的起始行。
			line++
		}
		if toolKey != "" {
			row := toolRow{Key: toolKey, Line: line, ArgsStart: -1, ResultStart: -1}
			for index, current := range strings.Split(ansi.Strip(content), "\n") {
				switch {
				case strings.HasPrefix(strings.TrimSpace(current), "[arguments "):
					row.ArgsStart, row.ArgsEnd = line+index, line+index
				case row.ArgsStart >= 0 && row.ResultStart < 0 && !strings.HasPrefix(strings.TrimSpace(current), "[result "):
					row.ArgsEnd = line + index
				case strings.HasPrefix(strings.TrimSpace(current), "[result "):
					row.ResultStart, row.ResultEnd = line+index, line+index
				case row.ResultStart >= 0:
					row.ResultEnd = line + index
				}
			}
			m.toolRows = append(m.toolRows, row)
		}
		sections = append(sections, content)
		line += strings.Count(content, "\n") + 1
	}
	tools := conversation.sortedToolHistory()
	nextTool := 0
	for _, message := range conversation.sortedMessages() {
		for nextTool < len(tools) && !tools[nextTool].createdAt.After(message.CreatedAt) {
			tool := &tools[nextTool].activity
			appendSection(m.renderTool(conversation, tool, tool.Key), tool.Key)
			nextTool++
		}
		label := strings.ToUpper(message.Role)
		content := message.Content
		if message.Role == "assistant" {
			content = m.renderPersistedMarkdown(conversation, message.Seq, content, width)
			if message.Aborted {
				label += " (INTERRUPTED)"
			}
		} else {
			content = ansi.Wrap(content, width, " \t-")
		}
		appendSection(roleLabel(label)+"\n"+content, "")
	}
	for _, record := range tools[nextTool:] {
		tool := record.activity
		appendSection(m.renderTool(conversation, &tool, tool.Key), tool.Key)
	}
	seen := make(map[string]struct{}, len(conversation.ChatOrder))
	for _, requestID := range conversation.ChatOrder {
		if _, ok := seen[requestID]; ok {
			continue
		}
		seen[requestID] = struct{}{}
		chat := conversation.Chats[requestID]
		if chat == nil {
			continue
		}
		if chat.UserText != "" {
			state := ""
			if chat.Sending {
				state = "  sending"
			}
			appendSection(roleLabel("YOU")+state+"\n"+ansi.Wrap(chat.UserText, width, " \t-"), "")
		}
		indexes := make([]int, 0, len(chat.Responses))
		for index := range chat.Responses {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		for _, index := range indexes {
			response := chat.Responses[index]
			content := response.Content
			if response.Complete || chat.Terminal {
				content = renderResponseMarkdown(response, width)
			} else {
				content = ansi.Wrap(content, width, " \t-")
			}
			appendSection(roleLabel("HALF-PI")+"\n"+content, "")
			for toolIndex, tool := range chat.Tools {
				if tool.AfterResponse == index {
					key := toolKey(requestID, &chat.Tools[toolIndex], toolIndex)
					appendSection(m.renderTool(conversation, &chat.Tools[toolIndex], key), key)
				}
			}
		}
		for toolIndex, tool := range chat.Tools {
			if tool.AfterResponse == 0 {
				key := toolKey(requestID, &chat.Tools[toolIndex], toolIndex)
				appendSection(m.renderTool(conversation, &chat.Tools[toolIndex], key), key)
			}
		}
		if chat.Recovering {
			appendSection(lipgloss.NewStyle().Foreground(colorWarning).Render("Recovering response..."), "")
		}
		if chat.Error != "" {
			appendSection(lipgloss.NewStyle().Foreground(colorDanger).Render(chat.Error), "")
		}
	}
	if conversation.Notice != "" {
		appendSection(lipgloss.NewStyle().Foreground(colorWarning).Render(conversation.Notice), "")
	}
	if ids := m.reportIDs(conversation); len(ids) > 0 {
		lines := []string{roleLabel("REPORTS") + "  /reports"}
		for _, id := range ids[:min(3, len(ids))] {
			report := conversation.Reports.byID[id]
			lines = append(lines, ansi.Wrap(reportLabel(report)+"  "+report.FinishedAt.Local().Format(time.DateTime), width, " \t-"))
		}
		appendSection(strings.Join(lines, "\n"), "")
	}
	if len(sections) == 0 {
		return lipgloss.NewStyle().Foreground(colorMuted).Render("New conversation")
	}
	return strings.Join(sections, "\n\n")
}

func (m *Model) renderPersistedMarkdown(conversation *conversationState, seq int, content string, width int) string {
	cache := conversation.RenderedMessages[seq]
	if cache.Content == content && cache.Width == width {
		return cache.Value
	}
	value := renderMarkdown(content, width)
	conversation.RenderedMessages[seq] = renderedMessage{Content: content, Width: width, Value: value}
	return value
}

func renderResponseMarkdown(response *responseState, width int) string {
	if response.Rendered != "" && response.RenderWidth == width {
		return response.Rendered
	}
	response.Rendered = renderMarkdown(response.Content, width)
	response.RenderWidth = width
	return response.Rendered
}

func renderMarkdown(content string, width int) string {
	renderer, err := glamour.NewTermRenderer(glamour.WithStandardStyle("dark"), glamour.WithWordWrap(max(20, width)))
	if err != nil {
		return ansi.Wrap(content, width, " \t-")
	}
	result, err := renderer.Render(content)
	if err != nil {
		return ansi.Wrap(content, width, " \t-")
	}
	return strings.TrimRight(result, "\n")
}

func (m *Model) renderTool(conversation *conversationState, tool *toolActivity, key string) string {
	state := "running"
	style := lipgloss.NewStyle().Foreground(colorWarning)
	if tool.Complete && tool.Success {
		state = "succeeded"
		style = style.Foreground(colorSuccess)
	} else if tool.Complete {
		state = "failed"
		style = style.Foreground(colorDanger)
	}
	expanded := conversation != nil && conversation.ExpandedTool == key
	marker := ">"
	if expanded {
		marker = "v"
	}
	lines := []string{marker + " " + tool.Tool + "  " + style.Render(state)}
	args := renderToolArgs(tool.Args)
	if !expanded {
		if len(args) > 3 {
			remaining := len(args) - 2
			args = append(args[:2], fmt.Sprintf("  +%d fields", remaining))
		}
		lines = append(lines, args...)
		return strings.Join(lines, "\n")
	}
	viewportState := conversation.ToolViewports[key]
	if len(args) > 0 {
		viewportState.ArgsOffset = clampOffset(viewportState.ArgsOffset, len(args), 6)
		lines = append(lines, renderViewportLines("arguments", args, viewportState.ArgsOffset, 6)...)
	}
	result := renderToolResult(tool)
	if len(result) > 0 {
		viewportState.ResultOffset = clampOffset(viewportState.ResultOffset, len(result), 12)
		lines = append(lines, renderViewportLines("result", result, viewportState.ResultOffset, 12)...)
	}
	conversation.ToolViewports[key] = viewportState
	return strings.Join(lines, "\n")
}

func renderToolArgs(args *protocol.ToolArgsView) []string {
	if args == nil {
		return nil
	}
	names := make([]string, 0, len(args.Fields))
	for name := range args.Fields {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names)+len(args.Warnings)+1)
	for _, name := range names {
		field := args.Fields[name]
		value := ""
		switch field.State {
		case protocol.ToolDisplayShow:
			value = formatToolFieldValue(field.Value)
		case protocol.ToolDisplayMask:
			value = "masked"
		case protocol.ToolDisplayHide:
			value = "hidden"
		case protocol.ToolDisplayPreview:
			value = "preview: " + field.Preview
		default:
			value = string(field.State)
		}
		if field.Truncated {
			value += " [truncated]"
		}
		lines = append(lines, "  "+sanitizeRemoteText(name)+": "+singleLine(sanitizeRemoteText(value)))
	}
	if args.Truncated {
		lines = append(lines, "  [arguments truncated]")
	}
	for _, warning := range args.Warnings {
		lines = append(lines, "  [warning] "+sanitizeRemoteText(warning))
	}
	return lines
}

func formatToolFieldValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		return fmt.Sprintf("%t", typed)
	case float64:
		return fmt.Sprintf("%v", typed)
	case []any:
		values := make([]string, 0, len(typed))
		for _, item := range typed {
			values = append(values, formatToolFieldValue(item))
		}
		return "[" + strings.Join(values, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		values := make([]string, 0, len(keys))
		for _, key := range keys {
			values = append(values, key+"="+formatToolFieldValue(typed[key]))
		}
		return "{" + strings.Join(values, ", ") + "}"
	default:
		return fmt.Sprint(typed)
	}
}

func renderToolResult(tool *toolActivity) []string {
	var lines []string
	if tool.Progress != "" && !tool.Complete {
		lines = append(lines, strings.Split(sanitizeRemoteText(tool.Progress), "\n")...)
	}
	if tool.Result == nil {
		return lines
	}
	if tool.Result.Stdout != "" {
		lines = append(lines, "stdout:")
		lines = append(lines, strings.Split(sanitizeRemoteText(tool.Result.Stdout), "\n")...)
	}
	if tool.Result.Stderr != "" {
		lines = append(lines, "stderr:")
		for _, line := range strings.Split(sanitizeRemoteText(tool.Result.Stderr), "\n") {
			lines = append(lines, "[stderr] "+line)
		}
	}
	for _, block := range tool.Result.Blocks {
		lines = append(lines, renderResultBlock(block)...)
	}
	if tool.Result.Truncated {
		lines = append(lines, "[result truncated]")
	}
	for _, warning := range tool.Result.Warnings {
		lines = append(lines, "[warning] "+sanitizeRemoteText(warning))
	}
	return lines
}

func renderResultBlock(block protocol.ToolResultBlock) []string {
	var lines []string
	if block.Title != "" {
		lines = append(lines, sanitizeRemoteText(block.Title))
	}
	switch block.Kind {
	case protocol.ToolResultBlockDiff:
		for _, line := range strings.Split(sanitizeRemoteText(block.Content), "\n") {
			style := lipgloss.NewStyle()
			switch {
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				style = style.Foreground(colorSuccess)
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				style = style.Foreground(colorDanger)
			case strings.HasPrefix(line, "@@"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "+++"):
				style = style.Foreground(colorMuted)
			}
			lines = append(lines, style.Render(line))
		}
	case protocol.ToolResultBlockFileList:
		var candidates []protocol.PathCandidate
		if err := json.Unmarshal([]byte(block.Content), &candidates); err != nil {
			lines = append(lines, "[file list unavailable]")
			break
		}
		for _, candidate := range candidates {
			name := sanitizeRemoteText(candidate.Path)
			if candidate.IsDir {
				name += "/  directory"
			} else {
				name += "  " + formatCandidateSize(candidate)
			}
			lines = append(lines, name)
		}
	}
	if block.Truncated {
		lines = append(lines, "[block truncated]")
	}
	for _, warning := range block.Warnings {
		lines = append(lines, "[warning] "+sanitizeRemoteText(warning))
	}
	return lines
}

func renderViewportLines(label string, lines []string, offset, height int) []string {
	end := min(len(lines), offset+height)
	header := fmt.Sprintf("  [%s %d-%d/%d]", label, offset+1, end, len(lines))
	return append([]string{header}, lines[offset:end]...)
}

func clampOffset(offset, length, height int) int {
	return min(max(0, offset), max(0, length-height))
}

func singleLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func roleLabel(value string) string {
	return lipgloss.NewStyle().Bold(true).Foreground(colorPrimary).Render(value)
}

func selectableLine(value string, selected bool) string {
	if selected {
		return lipgloss.NewStyle().Bold(true).Foreground(colorPrimary).Render("> " + value)
	}
	return "  " + value
}

func renderPanel(title, content string, area rect, focused bool) string {
	innerWidth, innerHeight := max(1, area.W-2), max(1, area.H-2)
	if title != "" {
		titleStyle := lipgloss.NewStyle().Bold(true).Foreground(colorMuted)
		if focused {
			titleStyle = titleStyle.Foreground(colorPrimary)
		}
		content = titleStyle.Render(title) + "\n" + content
	}
	content = clipContent(content, innerWidth, innerHeight)
	borderColor := colorBorder
	if focused {
		borderColor = colorPrimary
	}
	rendered := lipgloss.NewStyle().Border(lipgloss.NormalBorder()).BorderForeground(borderColor).
		Width(innerWidth).Height(innerHeight).Render(content)
	return fitBlock(rendered, area.W, area.H)
}

func fitBlock(value string, width, height int) string {
	lines := strings.Split(value, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for index := range lines {
		lines[index] = fitLine(lines[index], width)
	}
	return strings.Join(lines, "\n")
}

func clipContent(content string, width, height int) string {
	lines := strings.Split(content, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for index := range lines {
		lines[index] = fitLine(lines[index], width)
	}
	return strings.Join(lines, "\n")
}

func fitLine(value string, width int) string {
	value = ansi.Truncate(value, width, "")
	padding := width - ansi.StringWidth(value)
	if padding > 0 {
		value += strings.Repeat(" ", padding)
	}
	return value
}
