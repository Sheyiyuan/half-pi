package artifact

import (
	"net/http"
	"path"
	"strings"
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
		switch ext {
		case ".csv":
			return "text/csv"
		case ".txt", ".log", ".md":
			return "text/plain"
		}
	}
	return "application/octet-stream"
}
