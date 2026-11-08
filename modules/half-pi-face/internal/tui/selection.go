package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const maxClipboardBytes = 1 << 20

func (m *Model) handleSelectionMouse(event tea.MouseEvent) bool {
	if event.Action == tea.MouseActionPress && event.Button == tea.MouseButtonRight {
		m.copySelection()
		return true
	}
	panel, point, lines, ok := m.selectionTarget(event.X, event.Y)
	if !ok {
		if event.Action == tea.MouseActionPress && event.Button == tea.MouseButtonLeft {
			m.selection = nil
		}
		return false
	}
	if event.Action == tea.MouseActionPress && event.Button == tea.MouseButtonLeft {
		m.selection = &textSelection{Panel: panel, Anchor: point, Cursor: point, Lines: lines, Dragging: true}
		return true
	}
	if m.selection == nil || !m.selection.Dragging || m.selection.Panel != panel {
		return false
	}
	if event.Action == tea.MouseActionMotion {
		m.selection.Cursor = point
		m.selection.Lines = lines
		m.autoScrollSelection(panel, point)
		return true
	}
	if event.Action == tea.MouseActionRelease && event.Button == tea.MouseButtonLeft {
		m.selection.Cursor = point
		m.selection.Lines = lines
		m.selection.Dragging = false
		if m.selection.Anchor == m.selection.Cursor {
			m.selection = nil
			if panel == selectionTimeline {
				m.toggleToolAtVisibleLine(point.Y)
			}
		}
		return true
	}
	return false
}

func (m *Model) selectionTarget(x, y int) (selectionPanel, selectionPoint, []string, bool) {
	if m.layout.Chat.contains(x, y) && y >= m.layout.Chat.Y+2 && y < m.layout.Chat.Y+m.layout.Chat.H-1 {
		point := selectionPoint{X: max(0, x-m.layout.Chat.X-1), Y: max(0, y-m.layout.Chat.Y-2)}
		return selectionTimeline, point, plainLines(m.chatViewport.View()), true
	}
	activityArea := m.layout.Activity
	if m.overlay == overlayActivity {
		activityArea = m.layout.Overlay
	}
	if m.activityDetail && activityArea.contains(x, y) && y >= activityArea.Y+4 && y < activityArea.Y+activityArea.H-1 {
		point := selectionPoint{X: max(0, x-activityArea.X-1), Y: max(0, y-activityArea.Y-4)}
		return selectionActivity, point, plainLines(m.activityViewport.View()), true
	}
	return selectionNone, selectionPoint{}, nil, false
}

func plainLines(value string) []string {
	lines := strings.Split(ansi.Strip(value), "\n")
	for index := range lines {
		lines[index] = strings.TrimRight(lines[index], " ")
	}
	return lines
}

func (m *Model) autoScrollSelection(panel selectionPanel, point selectionPoint) {
	switch panel {
	case selectionTimeline:
		if point.Y <= 0 {
			m.chatViewport.LineUp(1)
		} else if point.Y >= m.chatViewport.Height-1 {
			m.chatViewport.LineDown(1)
		}
		m.markScrollState()
		m.selection.Lines = plainLines(m.chatViewport.View())
	case selectionActivity:
		if point.Y <= 0 {
			m.activityViewport.LineUp(1)
		} else if point.Y >= m.activityViewport.Height-1 {
			m.activityViewport.LineDown(1)
		}
		m.selection.Lines = plainLines(m.activityViewport.View())
	}
}

func (m *Model) copySelection() {
	text := selectedText(m.selection)
	if text == "" {
		m.status = "No text selected"
		return
	}
	if len(text) > maxClipboardBytes {
		m.status = "Selection exceeds the 1 MiB clipboard limit"
		return
	}
	if m.clipboardWrite == nil {
		m.status = "System clipboard is unavailable"
		return
	}
	if err := m.clipboardWrite(text); err != nil {
		m.status = "Clipboard copy failed: " + sanitizeRemoteText(err.Error())
		return
	}
	m.status = fmt.Sprintf("Copied %d bytes", len(text))
}

func selectedText(selection *textSelection) string {
	if selection == nil || len(selection.Lines) == 0 || selection.Anchor == selection.Cursor {
		return ""
	}
	start, end := normalizedSelection(selection.Anchor, selection.Cursor)
	start.Y = min(max(0, start.Y), len(selection.Lines)-1)
	end.Y = min(max(0, end.Y), len(selection.Lines)-1)
	result := make([]string, 0, end.Y-start.Y+1)
	for row := start.Y; row <= end.Y; row++ {
		line := selection.Lines[row]
		left, right := 0, ansi.StringWidth(line)
		if row == start.Y {
			left = start.X
		}
		if row == end.Y {
			right = end.X + 1
		}
		left = min(max(0, left), ansi.StringWidth(line))
		right = min(max(left, right), ansi.StringWidth(line))
		result = append(result, ansi.Cut(line, left, right))
	}
	return strings.Join(result, "\n")
}

func normalizedSelection(left, right selectionPoint) (selectionPoint, selectionPoint) {
	if left.Y > right.Y || left.Y == right.Y && left.X > right.X {
		return right, left
	}
	return left, right
}

func (m *Model) renderSelected(panel selectionPanel, value string) string {
	if m.selection == nil || m.selection.Panel != panel || m.selection.Anchor == m.selection.Cursor {
		return value
	}
	lines := strings.Split(value, "\n")
	start, end := normalizedSelection(m.selection.Anchor, m.selection.Cursor)
	style := lipgloss.NewStyle().Reverse(true)
	for row := max(0, start.Y); row <= min(end.Y, len(lines)-1); row++ {
		width := ansi.StringWidth(lines[row])
		left, right := 0, width
		if row == start.Y {
			left = min(max(0, start.X), width)
		}
		if row == end.Y {
			right = min(max(left, end.X+1), width)
		}
		lines[row] = ansi.Cut(lines[row], 0, left) + style.Render(ansi.Cut(lines[row], left, right)) + ansi.Cut(lines[row], right, width)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) toggleToolAtVisibleLine(line int) {
	absolute := m.chatViewport.YOffset + line
	for _, row := range m.toolRows {
		if row.Line == absolute {
			m.toggleTool(row.Key)
			return
		}
	}
}
