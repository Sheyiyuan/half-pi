package agentcore

import (
	"context"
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
	if len(value.Paths) > 0 {
		prompt.WriteString("当前用户消息中的路径引用已绑定到以下 Hand 工作区；路径仅是元数据，需要时仍须用 use_hand/read_file 正式读取：\n")
		for _, path := range value.Paths {
			prompt.WriteString("- ")
			prompt.WriteString(escapePromptValue(path.Token))
			prompt.WriteString(" => Hand ")
			prompt.WriteString(escapePromptValue(path.HandID))
			prompt.WriteString(" relative path ")
			prompt.WriteString(escapePromptValue(path.Path))
			prompt.WriteByte('\n')
		}
	}
	if len(value.Skills) > 0 {
		prompt.WriteString("\n当前 Chat 显式激活的 Skill（仅本轮有效）：\n")
		for _, skill := range value.Skills {
			prompt.WriteString("\n<skill name=\"")
			prompt.WriteString(escapePromptValue(skill.Name))
			prompt.WriteString("\">\n")
			prompt.WriteString(skill.Content)
			prompt.WriteString("\n</skill>\n")
		}
	}
	return prompt.String()
}

func escapePromptValue(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' {
			return ' '
		}
		return r
	}, value)
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(value)
}
