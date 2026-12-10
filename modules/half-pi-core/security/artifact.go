package security

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// ClassifyArtifactPath 检查发布路径的黑名单与需审阅的文件名。执行节点应对实际源路径复用此规则。
func ClassifyArtifactPath(path string) (RiskClass, string) {
	return classifyArtifactPath(path, "发布路径", "禁止发布凭据目录中的文件", "发布的文件可能包含凭据")
}

// ClassifyArtifactDestination 检查附件落盘路径的黑名单与需审阅的文件名。
func ClassifyArtifactDestination(path string) (RiskClass, string) {
	return classifyArtifactPath(path, "附件目标路径", "禁止向凭据目录保存附件", "附件目标可能是凭据文件")
}

func classifyArtifactPath(path, label, forbidden, sensitive string) (RiskClass, string) {
	if strings.TrimSpace(path) == "" || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return RiskForbidden, "path 必须是非空且不含控制字符的文件路径"
	}
	parts := strings.FieldsFunc(strings.ToLower(path), func(r rune) bool {
		return r == '/' || r == '\\'
	})
	if len(parts) == 0 || strings.HasSuffix(path, "/") || strings.HasSuffix(path, `\`) || parts[len(parts)-1] == "." {
		return RiskForbidden, label + "必须指向文件"
	}
	for _, part := range parts {
		switch part {
		case "..":
			return RiskForbidden, label + "不得包含上级目录组件"
		case ".ssh", ".aws":
			return RiskForbidden, forbidden
		}
	}
	name := parts[len(parts)-1]
	if name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") ||
		name == "id_rsa" || name == "credentials" || name == "shadow" && len(parts) > 1 && parts[len(parts)-2] == "etc" {
		return RiskSensitive, sensitive
	}
	return RiskSafe, ""
}

// ValidArtifactFilename 检查可用作下载展示名的单个文件名。
func ValidArtifactFilename(name string) bool {
	return len(name) <= 1024 && utf8.ValidString(name) && strings.TrimSpace(name) != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, `/\:`) && strings.IndexFunc(name, unicode.IsControl) < 0
}
