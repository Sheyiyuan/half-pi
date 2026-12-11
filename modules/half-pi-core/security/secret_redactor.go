package security

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// MinRedactionSecretBytes 是可由密钥脱敏器保护的最小明文字节数。
const MinRedactionSecretBytes = 6

var (
	secretNamePattern    = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	secretEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	forbiddenSecretEnvNames = map[string]struct{}{
		"PATH":            {},
		"LD_PRELOAD":      {},
		"LD_LIBRARY_PATH": {},
		"LD_AUDIT":        {},
		"LD_DEBUG":        {},
		"NODE_OPTIONS":    {},
		"PYTHONPATH":      {},
		"PYTHONSTARTUP":   {},
		"PERL5OPT":        {},
		"RUBYOPT":         {},
		"BASH_ENV":        {},
		"ENV":             {},
		"IFS":             {},
		"GCONV_PATH":      {},
		"HOSTALIASES":     {},
		"LOCALDOMAIN":     {},
		"HAND_TOKEN":      {},
	}

	forbiddenSecretEnvPrefixes = []string{
		"DYLD_",
		"HALF_PI_",
	}
)

// ValidateSecretName 校验保险箱密钥逻辑名称是否符合 ^[a-z][a-z0-9_-]{1,63}$。
func ValidateSecretName(name string) error {
	if !secretNamePattern.MatchString(name) {
		return fmt.Errorf("invalid secret name %q: must match ^[a-z][a-z0-9_-]{1,63}$", name)
	}
	return nil
}

// ValidateSecretHandle 解析 vault:<name> 句柄并校验其中的密钥名称。
func ValidateSecretHandle(handle string) (string, error) {
	name, ok := strings.CutPrefix(handle, "vault:")
	if !ok {
		return "", fmt.Errorf("invalid secret handle %q: must start with vault:", handle)
	}
	if err := ValidateSecretName(name); err != nil {
		return "", err
	}
	return name, nil
}

// ValidateSecretEnvName 校验用于密钥注入的目标环境变量名，并硬拒绝可劫持进程执行的危险变量。
func ValidateSecretEnvName(envName string) error {
	if !secretEnvNamePattern.MatchString(envName) {
		return fmt.Errorf("invalid secret env name %q: must match ^[A-Za-z_][A-Za-z0-9_]*$", envName)
	}
	upper := strings.ToUpper(envName)
	if _, forbidden := forbiddenSecretEnvNames[upper]; forbidden {
		return fmt.Errorf("forbidden secret env name %q", envName)
	}
	for _, prefix := range forbiddenSecretEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return fmt.Errorf("forbidden secret env name %q", envName)
		}
	}
	return nil
}

// RedactionSecret 描述一条参与输出脱敏的运行时密钥。
type RedactionSecret struct {
	Name  string
	Value []byte
}

type redactionPattern struct {
	pattern     string
	replacement string
}

// SecretRedactor 基于本次注入的密钥明文及其常见编码变体执行确定性输出脱敏。
type SecretRedactor struct {
	replacer      *strings.Replacer
	byFirstByte   [256][]redactionPattern
	maxPatternLen int
}

// NewSecretRedactor 为长度不小于 6 字节的密钥构造脱敏器（覆盖原文、去空白、Base64 与 URL 编码变体）。
func NewSecretRedactor(secrets []RedactionSecret) *SecretRedactor {
	if len(secrets) == 0 {
		return &SecretRedactor{}
	}
	seen := make(map[string]struct{})
	var patterns []redactionPattern
	add := func(pattern, replacement string) {
		if len(pattern) < MinRedactionSecretBytes {
			return
		}
		if _, dup := seen[pattern]; dup {
			return
		}
		seen[pattern] = struct{}{}
		patterns = append(patterns, redactionPattern{pattern: pattern, replacement: replacement})
	}
	addVariants := func(val, replacement string) {
		if len(val) < MinRedactionSecretBytes {
			return
		}
		rawBytes := []byte(val)
		add(val, replacement)
		add(base64.StdEncoding.EncodeToString(rawBytes), replacement)
		add(base64.RawStdEncoding.EncodeToString(rawBytes), replacement)
		add(base64.URLEncoding.EncodeToString(rawBytes), replacement)
		add(base64.RawURLEncoding.EncodeToString(rawBytes), replacement)
		add(url.QueryEscape(val), replacement)
	}

	for _, s := range secrets {
		if len(s.Value) < MinRedactionSecretBytes {
			continue
		}
		label := s.Name
		if label == "" {
			label = "secret"
		}
		replacement := "***REDACTED:" + label + "***"
		raw := string(s.Value)
		addVariants(raw, replacement)
		if trimmed := strings.TrimSpace(raw); trimmed != raw && len(trimmed) >= MinRedactionSecretBytes {
			addVariants(trimmed, replacement)
		}
	}
	if len(patterns) == 0 {
		return &SecretRedactor{}
	}

	// 按长度降序排列，避免较短子串优先命中导致部分残余泄露。
	sort.Slice(patterns, func(i, j int) bool {
		if len(patterns[i].pattern) != len(patterns[j].pattern) {
			return len(patterns[i].pattern) > len(patterns[j].pattern)
		}
		return patterns[i].pattern < patterns[j].pattern
	})

	oldnew := make([]string, 0, len(patterns)*2)
	r := &SecretRedactor{
		maxPatternLen: len(patterns[0].pattern),
	}
	for _, p := range patterns {
		oldnew = append(oldnew, p.pattern, p.replacement)
		b := p.pattern[0]
		r.byFirstByte[b] = append(r.byFirstByte[b], p)
	}
	r.replacer = strings.NewReplacer(oldnew...)
	return r
}

func (r *SecretRedactor) matchStreamPrefix(s string) (replacement string, size int, pending bool) {
	for _, p := range r.byFirstByte[s[0]] {
		if strings.HasPrefix(s, p.pattern) {
			return p.replacement, len(p.pattern), false
		}
		// 候选按长度降序；较长候选未确定前不能消耗较短匹配。
		if len(s) < len(p.pattern) && strings.HasPrefix(p.pattern, s) {
			return "", 0, true
		}
	}
	return "", 0, false
}

// RedactString 将字符串中所有命中的密钥及其编码变体替换为 ***REDACTED:<name>***。
func (r *SecretRedactor) RedactString(s string) string {
	if r == nil || r.replacer == nil || s == "" {
		return s
	}
	return r.replacer.Replace(s)
}

// MaxPatternLen 返回当前脱敏集合中最长匹配模式的长度。
func (r *SecretRedactor) MaxPatternLen() int {
	if r == nil {
		return 0
	}
	return r.maxPatternLen
}

// NewStream 创建带滑动尾缓冲的流式脱敏器，防止跨分块边界的密钥泄露。
func (r *SecretRedactor) NewStream() *StreamRedactor {
	return &StreamRedactor{redactor: r}
}

// StreamRedactor 保留仍可能匹配的尾部或未完整的 UTF-8 字符，对流式输出执行脱敏。
type StreamRedactor struct {
	redactor *SecretRedactor
	buf      string
}

// Write 写入一段流式文本并返回已安全脱敏、可立即发出的前缀。
func (s *StreamRedactor) Write(chunk string) string {
	if s == nil || s.redactor == nil || s.redactor.maxPatternLen == 0 {
		return chunk
	}
	if chunk == "" {
		return ""
	}
	s.buf += chunk
	var out strings.Builder
	i := 0
	lastMatchEnd := 0
	for i < len(s.buf) {
		rep, matchLen, pending := s.redactor.matchStreamPrefix(s.buf[i:])
		if pending {
			break
		}
		if matchLen > 0 {
			out.WriteString(rep)
			lastMatchEnd = out.Len()
			i += matchLen
			continue
		}
		out.WriteByte(s.buf[i])
		i++
	}
	emitted := out.String()
	if len(emitted) > lastMatchEnd {
		if trim := incompleteUTF8Tail(emitted[lastMatchEnd:]); trim > 0 {
			emitted = emitted[:len(emitted)-trim]
			i -= trim
		}
	}
	s.buf = s.buf[i:]
	return emitted
}

func incompleteUTF8Tail(s string) int {
	n := len(s)
	for back := 1; back <= 3 && back <= n; back++ {
		if utf8.RuneStart(s[n-back]) {
			if !utf8.FullRuneInString(s[n-back:]) {
				return back
			}
			return 0
		}
	}
	return 0
}

// Flush 刷新并返回尾缓冲中剩余的已脱敏文本。
func (s *StreamRedactor) Flush() string {
	if s == nil || s.buf == "" {
		return ""
	}
	out := s.buf
	s.buf = ""
	if s.redactor != nil {
		out = s.redactor.RedactString(out)
	}
	return out
}

// ZeroBytes 将敏感字节切片就地清零。
func ZeroBytes(b []byte) {
	clear(b)
}
