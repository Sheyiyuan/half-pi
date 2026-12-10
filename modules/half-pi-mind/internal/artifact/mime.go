package artifact

import (
	"net/http"
	"path"
	"strings"
	"unicode/utf8"
)

func detectMediaType(filename string, sample []byte) string {
	ext := strings.ToLower(path.Ext(filename))
	// 扩展名只会收紧检测结果。明确识别的主动内容仍以通用附件类型提供。
	switch http.DetectContentType(sample) {
	case "image/png":
		if ext == ".png" {
			return "image/png"
		}
	case "image/jpeg":
		if ext == ".jpg" || ext == ".jpeg" {
			return "image/jpeg"
		}
	case "image/webp":
		if ext == ".webp" {
			return "image/webp"
		}
	case "image/gif":
		if ext == ".gif" {
			return "image/gif"
		}
	case "application/pdf":
		if ext == ".pdf" {
			return "application/pdf"
		}
	case "application/zip":
		if ext == ".zip" {
			return "application/zip"
		}
	case "text/plain; charset=utf-8":
		if isActiveMarkupOrScriptExt(ext) || !isCleanUTF8TextSample(sample) {
			return "application/octet-stream"
		}
		switch ext {
		case ".csv":
			return "text/csv"
		case ".tsv":
			return "text/tab-separated-values"
		default:
			return "text/plain"
		}
	}
	return "application/octet-stream"
}

func isActiveMarkupOrScriptExt(ext string) bool {
	switch ext {
	case ".html", ".htm", ".xhtml", ".svg", ".xml", ".js", ".mjs", ".cjs":
		return true
	default:
		return false
	}
}

func isCleanUTF8TextSample(sample []byte) bool {
	check := trimTrailingIncompleteUTF8(sample)
	if !utf8.Valid(check) {
		return false
	}
	for _, b := range check {
		if b == 0x7f || (b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f' && b != '\v') {
			return false
		}
	}
	return true
}

func trimTrailingIncompleteUTF8(sample []byte) []byte {
	// 仅在样本达到 512 字节嗅探窗口上限时，允许尾部截断单个多字节 UTF-8 字符。
	if len(sample) < 512 {
		return sample
	}
	for cut := 1; cut <= 3 && cut <= len(sample); cut++ {
		tail := sample[len(sample)-cut:]
		if utf8.RuneStart(tail[0]) && !utf8.FullRune(tail) {
			return sample[:len(sample)-cut]
		}
	}
	return sample
}
