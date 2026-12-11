package tools

import (
	"bytes"
	"context"
	"strings"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

const commandProgressChunkBytes = 4 << 10

type commandOutput struct {
	ctx      context.Context
	kind     string
	all      bytes.Buffer
	pending  []byte
	limit    int64
	redactor *security.StreamRedactor
}

func (w *commandOutput) Write(data []byte) (int, error) {
	n := len(data)
	if w.redactor != nil {
		redacted := w.redactor.Write(string(data))
		if redacted == "" {
			return n, nil
		}
		data = []byte(redacted)
	}
	w.appendRedacted(data, false)
	return n, nil
}

func (w *commandOutput) Flush() {
	if w.redactor != nil {
		if rem := w.redactor.Flush(); rem != "" {
			w.appendRedacted([]byte(rem), false)
		}
	}
	w.emit(true)
}

func (w *commandOutput) appendRedacted(data []byte, flush bool) {
	if w.limit == 0 {
		w.limit = executor.FinalOutputLimit(w.ctx)
	}
	if w.limit <= 0 || int64(w.all.Len()) < w.limit {
		retained := data
		if w.limit > 0 && int64(len(retained)) > w.limit-int64(w.all.Len()) {
			retained = retained[:w.limit-int64(w.all.Len())]
		}
		_, _ = w.all.Write(retained)
	}
	w.pending = append(w.pending, data...)
	w.emit(flush)
}

func (w *commandOutput) String() string {
	return w.all.String()
}

func (w *commandOutput) Len() int {
	return w.all.Len()
}

func (w *commandOutput) emit(flush bool) {
	w.pending = emitCommandProgress(w.ctx, w.kind, w.pending, flush)
}

func emitCommandProgress(ctx context.Context, kind string, pending []byte, flush bool) []byte {
	for len(pending) > 0 {
		var chunk strings.Builder
		consumed := 0
		for consumed < len(pending) {
			remaining := pending[consumed:]
			if !flush && !utf8.FullRune(remaining) {
				break
			}
			r, size := utf8.DecodeRune(remaining)
			if r == utf8.RuneError && size == 1 {
				r = utf8.RuneError
			}
			if chunk.Len()+utf8.RuneLen(r) > commandProgressChunkBytes {
				break
			}
			chunk.WriteRune(r)
			consumed += size
		}
		if consumed == 0 {
			break
		}
		executor.ReportProgress(ctx, executor.Progress{Kind: kind, Data: chunk.String()})
		pending = pending[consumed:]
	}
	return pending
}
