package executor

import (
	"strings"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// ProjectPurpose 生成脱敏且按 UTF-8 边界限长的用途投影，并标记信息损失。
func ProjectPurpose(purpose string, limit int) (string, bool) {
	valid := strings.ToValidUTF8(purpose, "\uFFFD")
	scan := security.RedactSensitiveText(valid)
	if limit >= len(scan.Text) {
		return scan.Text, scan.Found || valid != purpose
	}
	end := max(limit, 0)
	for end > 0 && !utf8.RuneStart(scan.Text[end]) {
		end--
	}
	return scan.Text[:end], true
}
