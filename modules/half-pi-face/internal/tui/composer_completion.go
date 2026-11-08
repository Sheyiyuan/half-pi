package tui

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const (
	pathCompletionDebounce = 150 * time.Millisecond
	pathCompletionTTL      = 5 * time.Second
	maxVisibleCompletions  = 8
)

func (m *Model) refreshComposerCompletion() tea.Cmd {
	value := m.composer.Value()
	cursor := composerCursorByteOffset(m.composer.Value(), m.composer.Line(), m.composer.LineInfo().CharOffset)
	if strings.HasPrefix(value, "/") {
		m.completion = m.commands.Complete(m, value[:cursor])
		for index := range m.completion {
			m.completion[index].Kind = completionCommand
			m.completion[index].TokenStart = 0
			m.completion[index].TokenEnd = len(value)
		}
		m.completionIndex = 0
		m.completionQuery = completionQuery{}
		return nil
	}
	trigger, start, end, token, ok := referenceTokenAt(value, cursor)
	if !ok {
		m.completion = nil
		m.completionQuery = completionQuery{}
		return nil
	}
	m.completionSerial++
	query := completionQuery{
		Serial: m.completionSerial, TokenStart: start, TokenEnd: end, Token: value[start:end],
		ConversationID: m.activeID,
	}
	if m.activeID == "" {
		query.DraftID = m.draftID
	}
	if trigger == '@' {
		query.Kind = completionPath
		handID := m.activeConversation().Summary.ActiveHand
		if handID == "" {
			m.completion = nil
			m.status = "Select an online Hand for path completion"
			return nil
		}
		query.HandID = handID
		clean, valid := decodeReferencePrefix(token)
		if !valid || strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
			m.completion = nil
			return nil
		}
		query.Directory, query.Prefix = splitPathQuery(clean)
		m.completionQuery = query
		cacheKey := pathCacheKey(query)
		if cached, exists := m.pathCache[cacheKey]; exists && time.Now().Before(cached.ExpiresAt) {
			m.installPathCompletionResult(query, cached.Result)
			return nil
		}
		m.completion = nil
		return tea.Tick(pathCompletionDebounce, func(time.Time) tea.Msg {
			return completionDebounceMsg{generation: m.generation, serial: query.Serial}
		})
	}
	query.Kind = completionSkill
	query.Prefix, ok = decodeReferencePrefix(token)
	if !ok {
		m.completion = nil
		return nil
	}
	m.completionQuery = query
	m.completion = nil
	command, err := m.requestSkillList(query)
	if err != nil {
		m.status = err.Error()
		return nil
	}
	return command
}

func composerCursorByteOffset(value string, line, runeColumn int) int {
	if line < 0 {
		return 0
	}
	lines := strings.Split(value, "\n")
	if line >= len(lines) {
		return len(value)
	}
	offset := 0
	for index := 0; index < line; index++ {
		offset += len(lines[index]) + 1
	}
	column := 0
	for index := range lines[line] {
		if column == runeColumn {
			return offset + index
		}
		column++
	}
	return offset + len(lines[line])
}

func referenceTokenAt(value string, cursor int) (byte, int, int, string, bool) {
	if cursor < 0 || cursor > len(value) || !utf8.ValidString(value) {
		return 0, 0, 0, "", false
	}
	for offset := 0; offset < len(value); {
		r, size := utf8.DecodeRuneInString(value[offset:])
		if (r != '@' && r != '$') || offset > 0 && !unicode.IsSpace(previousRune(value[:offset])) {
			offset += size
			continue
		}
		start := offset
		end := offset + size
		if end < len(value) && value[end] == '"' {
			end++
			escaped := false
			for end < len(value) {
				ch := value[end]
				end++
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					break
				}
			}
		} else {
			for end < len(value) {
				next, nextSize := utf8.DecodeRuneInString(value[end:])
				if unicode.IsSpace(next) {
					break
				}
				end += nextSize
			}
		}
		if cursor >= start+size && cursor <= end {
			return byte(r), start, end, value[start+size : cursor], true
		}
		offset = max(end, offset+size)
	}
	return 0, 0, 0, "", false
}

func decodeReferenceToken(value string) (string, bool) {
	return decodeReference(value, false)
}

func decodeReferencePrefix(value string) (string, bool) {
	return decodeReference(value, true)
}

func decodeReference(value string, allowIncomplete bool) (string, bool) {
	if !strings.HasPrefix(value, "\"") {
		return value, !strings.ContainsRune(value, '\x00')
	}
	var result strings.Builder
	for offset := 1; offset < len(value); {
		r, size := utf8.DecodeRuneInString(value[offset:])
		if r == utf8.RuneError && size == 1 || r == '\x00' {
			return "", false
		}
		if r == '\\' {
			offset += size
			if offset >= len(value) {
				return "", false
			}
			next, nextSize := utf8.DecodeRuneInString(value[offset:])
			if next != '\\' && next != '"' {
				return "", false
			}
			result.WriteRune(next)
			offset += nextSize
			continue
		}
		if r == '"' {
			if offset+size != len(value) {
				return "", false
			}
			return result.String(), true
		}
		result.WriteRune(r)
		offset += size
	}
	return result.String(), allowIncomplete
}

func splitPathQuery(value string) (string, string) {
	if slash := strings.LastIndex(value, "/"); slash >= 0 {
		directory := strings.TrimSuffix(value[:slash], "/")
		return directory, value[slash+1:]
	}
	return "", value
}

func pathCacheKey(query completionQuery) string {
	return query.HandID + "\x00" + query.Directory + "\x00" + query.Prefix
}

func (m *Model) installPathCompletions(pending pendingRequest, result protocol.PathCompleteResult) {
	query := m.completionQuery
	if query.Kind != completionPath || query.Serial != pending.Serial || query.HandID != result.HandID ||
		query.ConversationID != pending.ConversationID {
		return
	}
	m.pathCache[pathCacheKey(query)] = cachedPathCompletion{Result: result, ExpiresAt: time.Now().Add(pathCompletionTTL)}
	m.installPathCompletionResult(query, result)
}

func (m *Model) installPathCompletionResult(query completionQuery, result protocol.PathCompleteResult) {
	if query.Serial != m.completionQuery.Serial {
		return
	}
	candidates := append([]protocol.PathCandidate(nil), result.Candidates...)
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].IsDir != candidates[j].IsDir {
			return candidates[i].IsDir
		}
		return candidates[i].Name < candidates[j].Name
	})
	m.completion = make([]Completion, 0, len(candidates))
	for index := range candidates {
		candidate := candidates[index]
		// 远端文件名可能带控制字符；渲染与插入都必须是无害文本。
		if !protocol.ValidFacePathName(candidate.Name) || !protocol.ValidFaceRelativePath(candidate.Path) ||
			!safeRemoteReference(candidate.Name) || !safeRemoteReference(candidate.Path) {
			continue
		}
		label := candidate.Name
		description := formatCandidateSize(candidate)
		if candidate.IsDir {
			label += "/"
			description = "directory"
		}
		candidateCopy := candidate
		m.completion = append(m.completion, Completion{
			Label: label, Description: description, Kind: completionPath,
			TokenStart: query.TokenStart, TokenEnd: query.TokenEnd, Path: &candidateCopy,
		})
	}
	m.completionIndex = 0
}

// safeRemoteReference 报告远端文本是否无需净化即可安全显示和插入。
func safeRemoteReference(value string) bool {
	return value != "" && sanitizeRemoteText(value) == value
}

func (m *Model) installSkillCompletions(pending pendingRequest, result protocol.SkillListResult) {
	query := m.completionQuery
	if query.Kind != completionSkill || query.Serial != pending.Serial || query.ConversationID != pending.ConversationID {
		return
	}
	m.completion = make([]Completion, 0, len(result.Skills))
	for index := range result.Skills {
		skill := result.Skills[index]
		skill.Name = sanitizeRemoteText(skill.Name)
		skill.Description = sanitizeRemoteText(skill.Description)
		m.skillCache[skill.Name] = skill
		skillCopy := skill
		m.completion = append(m.completion, Completion{
			Label: "$" + skill.Name, Description: skill.Description, Kind: completionSkill,
			TokenStart: query.TokenStart, TokenEnd: query.TokenEnd, Skill: &skillCopy,
		})
	}
	m.completionIndex = 0
}

func formatCandidateSize(candidate protocol.PathCandidate) string {
	size := candidate.Size
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func quoteReference(value string) string {
	if value != "" && strings.IndexFunc(value, unicode.IsSpace) < 0 && !strings.ContainsAny(value, "\\\"") {
		return value
	}
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	return "\"" + value + "\""
}

func (m *Model) collectChatReferences(content string) ([]protocol.FacePathReference, []protocol.FaceSkillReference, error) {
	conversation := m.activeConversation()
	if conversation == nil {
		return nil, nil, fmt.Errorf("conversation state is unavailable")
	}
	tokens := scanReferenceTokens(content)
	pathSeen := make(map[string]struct{})
	skillSeen := make(map[string]struct{})
	var paths []protocol.FacePathReference
	var skills []protocol.FaceSkillReference
	activeHand := conversation.Summary.ActiveHand
	for _, token := range tokens {
		name, ok := decodeReferenceToken(token.Raw[1:])
		if !ok {
			continue
		}
		if token.Trigger == '@' && m.hasFeature(protocol.FaceFeaturePathCompletion) {
			reference, bound := conversation.PathReferences[token.Raw]
			if !bound {
				clean := path.Clean(name)
				if activeHand == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
					continue
				}
				reference = protocol.FacePathReference{Token: token.Raw, HandID: activeHand, Path: clean}
			}
			key := reference.HandID + "\x00" + reference.Path
			if _, exists := pathSeen[key]; !exists {
				pathSeen[key] = struct{}{}
				paths = append(paths, reference)
			}
		}
		if token.Trigger == '$' && m.hasFeature(protocol.FaceFeatureSkillReferences) {
			reference, bound := conversation.SkillReferences[name]
			if !bound {
				if skill, exists := m.skillCache[name]; exists {
					reference = protocol.FaceSkillReference{Name: skill.Name, Revision: skill.Revision, Digest: skill.Digest}
				} else {
					// 手工输入的精确名称没有本地快照：交给 Mind 在 admission 时按名称解析。
					reference = protocol.FaceSkillReference{Name: name}
				}
			}
			if _, exists := skillSeen[reference.Name]; !exists {
				skillSeen[reference.Name] = struct{}{}
				skills = append(skills, reference)
			}
		}
	}
	if len(paths) > protocol.MaxFacePathReferences || len(skills) > protocol.MaxFaceSkillReferences {
		return nil, nil, fmt.Errorf("Chat references exceed protocol limits")
	}
	return paths, skills, nil
}

type scannedReference struct {
	Trigger byte
	Raw     string
}

func scanReferenceTokens(value string) []scannedReference {
	var result []scannedReference
	for offset := 0; offset < len(value); {
		r, size := utf8.DecodeRuneInString(value[offset:])
		if r != '@' && r != '$' || offset > 0 && !unicode.IsSpace(previousRune(value[:offset])) {
			offset += size
			continue
		}
		start := offset
		offset += size
		if offset < len(value) && value[offset] == '"' {
			offset++
			escaped := false
			for offset < len(value) {
				ch := value[offset]
				offset++
				if escaped {
					escaped = false
				} else if ch == '\\' {
					escaped = true
				} else if ch == '"' {
					break
				}
			}
		} else {
			for offset < len(value) {
				next, nextSize := utf8.DecodeRuneInString(value[offset:])
				if unicode.IsSpace(next) {
					break
				}
				offset += nextSize
			}
		}
		result = append(result, scannedReference{Trigger: byte(r), Raw: value[start:offset]})
	}
	return result
}

func previousRune(value string) rune {
	r, _ := utf8.DecodeLastRuneInString(value)
	return r
}
