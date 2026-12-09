package tools

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type ignoreRule struct {
	pattern *regexp.Regexp
	negate  bool
	dirOnly bool
}

type ignoreDirectory struct {
	path  string
	rules []ignoreRule
}

func readIgnoreDirectory(path string) ignoreDirectory {
	dir := ignoreDirectory{path: path}
	ignorePath := filepath.Join(path, ".gitignore")
	info, err := os.Lstat(ignorePath)
	if err != nil || !info.Mode().IsRegular() {
		return dir
	}
	file, err := os.Open(ignorePath)
	if err != nil {
		return dir
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		if rule, ok := parseIgnoreRule(lines.Text()); ok {
			dir.rules = append(dir.rules, rule)
		}
	}
	return dir
}

func parseIgnoreRule(line string) (ignoreRule, bool) {
	line = trimIgnoreSpaces(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ignoreRule{}, false
	}
	pattern, negate := strings.CutPrefix(line, "!")
	pattern, dirOnly := strings.CutSuffix(pattern, "/")
	pattern, anchored := strings.CutPrefix(pattern, "/")
	if pattern == "" {
		return ignoreRule{}, false
	}
	prefix := "^"
	if !anchored && !strings.Contains(pattern, "/") {
		prefix += "(?:.*/)?"
	}
	regex, err := regexp.Compile(prefix + ignoreGlob(pattern) + "$")
	return ignoreRule{pattern: regex, negate: negate, dirOnly: dirOnly}, err == nil
}

func trimIgnoreSpaces(line string) string {
	for strings.HasSuffix(line, " ") {
		i := len(line) - 2
		for i >= 0 && line[i] == '\\' {
			i--
		}
		if (len(line)-2-i)%2 != 0 {
			break
		}
		line = line[:len(line)-1]
	}
	return line
}

func ignoreGlob(pattern string) string {
	var out strings.Builder
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '*':
			end := i + 1
			for end < len(pattern) && pattern[end] == '*' {
				end++
			}
			wholeSegment := (i == 0 || pattern[i-1] == '/') && (end == len(pattern) || pattern[end] == '/')
			if end-i == 2 && wholeSegment {
				if end < len(pattern) {
					out.WriteString("(?:.*/)?")
					end++
				} else {
					out.WriteString(".*")
				}
			} else {
				out.WriteString("[^/]*")
			}
			i = end
		case '?':
			out.WriteString("[^/]")
			i++
		case '\\':
			if i+1 < len(pattern) {
				i++
			}
			fallthrough
		default:
			out.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
			i++
		}
	}
	return out.String()
}

func ignoredPath(dirs []ignoreDirectory, path string, isDir bool) bool {
	ignored := false
	for _, dir := range dirs {
		relative, err := filepath.Rel(dir.path, path)
		if err != nil {
			continue
		}
		relative = filepath.ToSlash(relative)
		for _, rule := range dir.rules {
			if (!rule.dirOnly || isDir) && rule.pattern.MatchString(relative) {
				ignored = !rule.negate
			}
		}
	}
	return ignored
}

func withinIgnoreDirectory(dir, path string) bool {
	relative, err := filepath.Rel(dir, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}

func grepIgnoreRoot(base string) string {
	for dir := base; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return base
		}
	}
}
