package agentcore

import (
	"context"
	"encoding/xml"
	"strings"
)

// ActivatedSkill 是当前 Chat 显式激活的已验证 Skill 正文快照。
type ActivatedSkill struct {
	Name     string
	Content  string
	Revision uint64
	Digest   string
}

// BoundPath 是当前 Chat 中绑定到 Hand 的工作区相对路径元数据。
type BoundPath struct {
	Token  string
	HandID string
	Path   string
}

type explicitReferences struct {
	Skills []ActivatedSkill
	Paths  []BoundPath
}

type explicitReferencesKey struct{}

// WithExplicitReferences 把已验证引用限制在当前 Chat/tool loop 的 context 中。
func WithExplicitReferences(ctx context.Context, skills []ActivatedSkill, paths []BoundPath) context.Context {
	value := explicitReferences{
		Skills: append([]ActivatedSkill(nil), skills...),
		Paths:  append([]BoundPath(nil), paths...),
	}
	return context.WithValue(ctx, explicitReferencesKey{}, value)
}

func explicitReferencePrompt(ctx context.Context) string {
	value, _ := ctx.Value(explicitReferencesKey{}).(explicitReferences)
	if len(value.Skills) == 0 && len(value.Paths) == 0 {
		return ""
	}
	var prompt strings.Builder
	prompt.WriteString("<explicit_references>\n")
	if len(value.Paths) > 0 {
		prompt.WriteString("<bound_paths>\n")
		for _, path := range value.Paths {
			prompt.WriteString(`<path token="`)
			_ = xml.EscapeText(&prompt, []byte(path.Token))
			prompt.WriteString(`" hand_id="`)
			_ = xml.EscapeText(&prompt, []byte(path.HandID))
			prompt.WriteString(`">`)
			_ = xml.EscapeText(&prompt, []byte(path.Path))
			prompt.WriteString("</path>\n")
		}
		prompt.WriteString("</bound_paths>\n")
	}
	if len(value.Skills) > 0 {
		prompt.WriteString("<activated_skills>\n")
		for _, skill := range value.Skills {
			prompt.WriteString(`<skill name="`)
			_ = xml.EscapeText(&prompt, []byte(skill.Name))
			prompt.WriteString("\">\n")
			_ = xml.EscapeText(&prompt, []byte(skill.Content))
			prompt.WriteString("\n</skill>\n")
		}
		prompt.WriteString("</activated_skills>\n")
	}
	prompt.WriteString("</explicit_references>")
	return prompt.String()
}
