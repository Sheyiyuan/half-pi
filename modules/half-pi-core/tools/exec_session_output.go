package tools

import (
	"context"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

const sessionTruncation = "\n…(truncated)…\n"

type sessionOutput struct {
	limit  int
	stdout headTailBuffer
	stderr headTailBuffer
}

// 两个流共同使用总配额。一个流较小时，另一个流可使用它剩余的配额。
func (o *sessionOutput) write(data []byte, isStderr bool) {
	var stdout, stderr []byte
	if isStderr {
		stderr = data
	} else {
		stdout = data
	}
	stdoutLimit, stderrLimit := outputQuotas(o.stdout.seen+len(stdout), o.stderr.seen+len(stderr), o.limit)
	o.stdout.add(stdout, stdoutLimit)
	o.stderr.add(stderr, stderrLimit)
}

func (o *sessionOutput) available() bool {
	return o.stdout.seen > 0 || o.stderr.seen > 0
}

func (o *sessionOutput) drain(limit int, compatibilityLimit int64, trim bool) (string, bool) {
	stdout, stderr := o.stdout, o.stderr
	o.stdout, o.stderr = headTailBuffer{}, headTailBuffer{}
	if compatibilityLimit > 0 && compatibilityLimit < int64(o.limit) {
		// 调用方设置的旧最终输出预算保留前缀，流式进度仍完整送出。
		limit = int(compatibilityLimit)
		out := joinSessionStreams(stdout.prefix(limit), stderr.prefix(limit), trim)
		return out[:min(len(out), limit)], len(out) > limit || stdout.seen > limit || stderr.seen > limit ||
			stdout.truncated() || stderr.truncated()
	}
	if limit <= 0 {
		limit = o.limit
	}
	stdoutLimit, stderrLimit := outputQuotas(stdout.seen, stderr.seen, limit)
	out := joinSessionStreams(stdout.format(stdoutLimit), stderr.format(stderrLimit), trim)
	truncated := stdout.truncated() || stderr.truncated() || stdout.seen > stdoutLimit || stderr.seen > stderrLimit
	if len(out) > limit {
		var combined headTailBuffer
		combined.add([]byte(out), limit)
		return combined.format(limit), true
	}
	return out, truncated
}

func outputQuotas(stdout, stderr, limit int) (int, int) {
	if stdout > 0 && stderr > 0 {
		limit-- // stdout 与 stderr 之间的换行。
	}
	return limit - min(limit/2, stderr), limit - min(limit-limit/2, stdout)
}

func joinSessionStreams(stdout, stderr string, trim bool) string {
	if trim {
		return strings.TrimSpace(strings.TrimSpace(stdout) + "\n" + stderr)
	}
	if stdout != "" && stderr != "" && !strings.HasSuffix(stdout, "\n") {
		return stdout + "\n" + stderr
	}
	return stdout + stderr
}

type headTailBuffer struct {
	head []byte
	tail []byte
	seen int
}

func (b *headTailBuffer) add(data []byte, limit int) {
	b.seen += len(data)
	headLimit := (limit + 1) / 2
	if len(b.head) > headLimit {
		tail := append(b.head[headLimit:len(b.head):len(b.head)], b.tail...)
		b.head = b.head[:headLimit]
		b.tail = tail
	}
	if len(b.head) < headLimit {
		n := min(len(data), headLimit-len(b.head))
		b.head = append(b.head, data[:n]...)
		data = data[n:]
	}
	tailLimit := limit - headLimit
	if len(data) >= tailLimit {
		b.tail = append(b.tail[:0], data[len(data)-tailLimit:]...)
		return
	}
	if drop := len(b.tail) + len(data) - tailLimit; drop > 0 {
		b.tail = b.tail[:copy(b.tail, b.tail[drop:])]
	}
	b.tail = append(b.tail, data...)
}

func (b headTailBuffer) truncated() bool {
	return b.seen > len(b.head)+len(b.tail)
}

func (b headTailBuffer) prefix(limit int) string {
	if b.truncated() || limit <= len(b.head) {
		return string(b.head[:min(limit, len(b.head))])
	}
	return string(b.head) + string(b.tail[:min(limit-len(b.head), len(b.tail))])
}

func (b headTailBuffer) format(limit int) string {
	if !b.truncated() && b.seen <= limit {
		return string(b.head) + string(b.tail)
	}
	if limit <= len(sessionTruncation) {
		return b.prefix(limit)
	}
	budget := limit - len(sessionTruncation)
	headLimit, tailLimit := (budget+1)/2, budget/2
	head, tail := b.head, b.tail
	if !b.truncated() {
		full := string(head) + string(tail)
		head, tail = []byte(full), []byte(full)
	}
	head = head[:min(len(head), headLimit)]
	tail = tail[len(tail)-min(len(tail), tailLimit):]
	// 截断位置可能位于一个 UTF-8 字符的中间。
	if end := len(head); end > 0 {
		start := end - 1
		for start > 0 && !utf8.RuneStart(head[start]) {
			start--
		}
		if !utf8.FullRune(head[start:]) {
			head = head[:start]
		}
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return string(head) + sessionTruncation + string(tail)
}

type sessionProgress struct {
	ctx     context.Context
	pending [2][]byte
}

func (s *execSession) readOutput(reader io.Reader, stderr bool) {
	var stream *security.StreamRedactor
	if s.redactor != nil {
		stream = s.redactor.NewStream()
	}
	writeChunk := func(chunk []byte) {
		if len(chunk) == 0 {
			return
		}
		s.mu.Lock()
		s.output.write(chunk, stderr)
		if s.progress != nil {
			index, kind := 0, "stdout"
			if stderr {
				index, kind = 1, "stderr"
			}
			p := s.progress
			p.pending[index] = emitCommandProgress(p.ctx, kind, append(p.pending[index], chunk...), false)
		}
		close(s.changed)
		s.changed = make(chan struct{})
		s.mu.Unlock()
	}

	var data [32 << 10]byte
	for {
		n, err := reader.Read(data[:])
		if n > 0 {
			chunk := data[:n]
			if stream != nil {
				if redacted := stream.Write(string(chunk)); redacted != "" {
					writeChunk([]byte(redacted))
				}
			} else {
				writeChunk(chunk)
			}
		}
		if err != nil {
			if stream != nil {
				if rem := stream.Flush(); rem != "" {
					writeChunk([]byte(rem))
				}
			}
			return
		}
	}
}

func (s *execSession) clearProgress() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.progress; p != nil {
		emitCommandProgress(p.ctx, "stdout", p.pending[0], true)
		emitCommandProgress(p.ctx, "stderr", p.pending[1], true)
		s.progress = nil
	}
}
