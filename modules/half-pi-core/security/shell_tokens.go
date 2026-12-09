package security

import "strings"

// ShellAnalysis 记录 Shell 的命令词和影响前缀放行的语法。
type ShellAnalysis struct {
	HasCommandSubstitution bool
	HasProcessSubstitution bool
	HasBraceExpansion      bool
	HasCompoundOperator    bool
	HasRedirection         bool
	HasUnclosedQuote       bool
	Segments               [][]string
}

// AllowsPrefixAutoAllow 判断命令是否为可按前缀放行的单一简单命令。
func (a ShellAnalysis) AllowsPrefixAutoAllow() bool {
	return len(a.Segments) == 1 && !a.HasCommandSubstitution && !a.HasProcessSubstitution &&
		!a.HasBraceExpansion && !a.HasCompoundOperator && !a.HasRedirection && !a.HasUnclosedQuote
}

// AnalyzeShellCommand 按 Shell 引号、转义和控制符解析命令词，不执行展开。
func AnalyzeShellCommand(cmd string) ShellAnalysis {
	return scanShell(cmd).ShellAnalysis
}

type shellScan struct {
	ShellAnalysis
	commands     []shellCommand
	writeTargets []string
}

type shellCommand struct {
	argv      []string
	pipedFrom []string
}

type shellFrame struct {
	closing   byte
	start     int
	parens    int
	quote     byte
	wordStart int
	word      strings.Builder
	argv      []string
	pipedFrom []string
	redirect  string
	braces    []bool
	lastDot   bool
}

func scanShell(cmd string) shellScan {
	var scan shellScan
	frames := []*shellFrame{{wordStart: -1}}
	for i := 0; i < len(cmd); {
		frame := frames[len(frames)-1]
		c := cmd[i]
		if frame.quote == '\'' {
			if c == '\'' {
				frame.quote = 0
			} else {
				frame.word.WriteByte(c)
			}
			i++
			continue
		}
		if c == '\\' && i+1 < len(cmd) && (frame.quote == 0 || strings.ContainsRune("$`\"\\\n", rune(cmd[i+1]))) {
			if cmd[i+1] != '\n' {
				frame.beginWord(i)
				frame.word.WriteByte(cmd[i+1])
				frame.lastDot = false
			}
			i += 2
			continue
		}
		if frame.closing != 0 && frame.quote == 0 && c == frame.closing && frame.parens == 0 {
			scan.finishSegment(frame, false, "")
			frames = frames[:len(frames)-1]
			parent := frames[len(frames)-1]
			if len(frames) == 1 {
				parent.word.WriteString(cmd[frame.start : i+1])
			} else {
				// 内层命令仅用于策略匹配，保留展开标记即可，避免逐层复制原文。
				parent.word.WriteString(cmd[frame.start : frame.start+1])
			}
			i++
			continue
		}
		if end, closing := scan.substitution(cmd, i, frame.quote); closing != 0 {
			frame.beginWord(i)
			frame.lastDot = false
			frames = append(frames, &shellFrame{closing: closing, start: i, wordStart: -1})
			i = end
			continue
		}
		if frame.quote == '"' {
			if c == '"' {
				frame.quote = 0
			} else {
				frame.word.WriteByte(c)
			}
			i++
			continue
		}
		if op := shellRedirection(cmd[i:]); op != "" {
			scan.HasRedirection = true
			if frame.redirect == "" && frame.wordStart >= 0 && isShellFD(cmd[frame.wordStart:i]) {
				frame.resetWord()
			}
			scan.finishWord(frame)
			frame.redirect = op
			i += len(op)
			continue
		}
		switch c {
		case '\'', '"':
			frame.beginWord(i)
			frame.quote = c
			frame.lastDot = false
		case ' ', '\t':
			scan.finishWord(frame)
		case '#':
			if frame.wordStart < 0 {
				if end := strings.IndexByte(cmd[i:], '\n'); end >= 0 {
					i += end
					continue
				}
				i = len(cmd)
				continue
			}
			frame.writeByte(c, i, &scan)
		case '&', '|', ';', '\n', '(', ')':
			end := i + 1
			if end < len(cmd) && ((c == '&' && cmd[end] == '&') || (c == '|' && (cmd[end] == '|' || cmd[end] == '&'))) {
				end++
			}
			if c == '(' {
				frame.parens++
			} else if c == ')' && frame.parens > 0 {
				frame.parens--
			}
			scan.HasCompoundOperator = true
			scan.finishSegment(frame, len(frames) == 1, cmd[i:end])
			i = end
			continue
		default:
			frame.writeByte(c, i, &scan)
		}
		i++
	}
	for i := len(frames) - 1; i >= 0; i-- {
		frame := frames[i]
		scan.HasUnclosedQuote = scan.HasUnclosedQuote || frame.quote != 0
		scan.finishSegment(frame, i == 0, "")
		if i == 1 {
			frames[0].word.WriteString(cmd[frame.start:])
		}
	}
	return scan
}

func (s *shellScan) substitution(cmd string, i int, quote byte) (int, byte) {
	if cmd[i] == '`' {
		s.HasCommandSubstitution = true
		return i + 1, '`'
	}
	if i+1 < len(cmd) && cmd[i+1] == '(' {
		switch cmd[i] {
		case '$':
			s.HasCommandSubstitution = true
			return i + 2, ')'
		case '<', '>':
			if quote == 0 {
				s.HasProcessSubstitution = true
				return i + 2, ')'
			}
		}
	}
	return i, 0
}

func (f *shellFrame) beginWord(i int) {
	if f.wordStart < 0 {
		f.wordStart = i
	}
}

func (f *shellFrame) writeByte(c byte, i int, scan *shellScan) {
	f.beginWord(i)
	f.word.WriteByte(c)
	switch c {
	case '{':
		f.braces = append(f.braces, false)
	case '}':
		if n := len(f.braces); n > 0 {
			scan.HasBraceExpansion = scan.HasBraceExpansion || f.braces[n-1]
			f.braces = f.braces[:n-1]
		}
	case ',', '.':
		if n := len(f.braces); n > 0 && (c == ',' || f.lastDot) {
			f.braces[n-1] = true
		}
	}
	f.lastDot = c == '.'
}

func (f *shellFrame) resetWord() {
	f.word.Reset()
	f.wordStart = -1
	f.braces = f.braces[:0]
	f.lastDot = false
}

func (s *shellScan) finishWord(f *shellFrame) {
	if f.wordStart < 0 {
		return
	}
	word := f.word.String()
	if f.redirect == "" {
		f.argv = append(f.argv, word)
	} else if f.redirect[0] != '<' || f.redirect == "<>" {
		s.writeTargets = append(s.writeTargets, word)
	}
	f.redirect = ""
	f.resetWord()
}

func (s *shellScan) finishSegment(f *shellFrame, topLevel bool, op string) {
	s.finishWord(f)
	if len(f.argv) == 0 && op == "\n" {
		return // 管道右侧可以从下一行开始。
	}
	if len(f.argv) > 0 {
		s.commands = append(s.commands, shellCommand{argv: f.argv, pipedFrom: f.pipedFrom})
		if topLevel {
			s.Segments = append(s.Segments, f.argv)
		}
	}
	f.pipedFrom = nil
	if op == "|" || op == "|&" {
		f.pipedFrom = f.argv
	}
	f.argv = nil
	f.redirect = ""
}

func shellRedirection(rest string) string {
	if rest[0] != '<' && rest[0] != '>' && !strings.HasPrefix(rest, "&>") {
		return ""
	}
	for _, op := range []string{"&>>", "<<<", "&>", ">>", "<<", "<>", "<&", ">&", ">|"} {
		if strings.HasPrefix(rest, op) {
			return op
		}
	}
	return rest[:1]
}

func isShellFD(word string) bool {
	for i := 0; i < len(word); i++ {
		if word[i] < '0' || word[i] > '9' {
			return false
		}
	}
	return word != ""
}
