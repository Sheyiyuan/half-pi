// 按名称加载技能全文，注入对话上下文。
package local

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/skill"
)

func init() {
	executor.Register(executor.Tool{
		Annotations: executor.ToolAnnotations{Group: "skill", ReadOnly: true, Idempotent: true},
		Name:        "view_skill",
		Description: "View the full content of a named skill, or omit name to list summaries of skills available in this workspace.",
		Parameters: &executor.ObjectSchema{
			Properties: []executor.PropertySchema{
				{Name: "name", Type: "string", Description: "Optional skill name"},
			},
		},
		Execute: func(ctx context.Context, args json.RawMessage) *executor.ToolResult {
			var p struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return &executor.ToolResult{Error: fmt.Sprintf("failed to parse args: %v", err)}
			}
			store := skillStoreFromContext(ctx)
			if store == nil {
				return &executor.ToolResult{Error: "skill system is not initialized"}
			}
			meta, _ := executor.LifecycleMetaFromContext(ctx)
			if p.Name == "" {
				return listSkillSummaries(store.SummariesForGroup(meta.GroupID))
			}
			sk, ok := store.GetForGroup(p.Name, meta.GroupID)
			if !ok {
				return &executor.ToolResult{Error: fmt.Sprintf("skill not found: %s", p.Name)}
			}

			return &executor.ToolResult{
				Success: true,
				Output:  fmt.Sprintf("[Skill: %s]\n\n%s", sk.Name, sk.Content),
			}
		},
	})
}

const listSkillsMaxBytes = 4096

func listSkillSummaries(summaries []skill.SkillSummary) *executor.ToolResult {
	if len(summaries) == 0 {
		return &executor.ToolResult{Success: true, Output: "no skills available"}
	}
	var buf strings.Builder
	for i, summary := range summaries {
		line := formatSkillSummary(summary)
		if buf.Len()+len(line) > listSkillsMaxBytes {
			fmt.Fprintf(&buf, "... %d more skills omitted\n", len(summaries)-i)
			break
		}
		buf.WriteString(line)
	}
	return &executor.ToolResult{Success: true, Output: buf.String()}
}

func formatSkillSummary(summary skill.SkillSummary) string {
	var line strings.Builder
	line.WriteString(summary.Name)
	line.WriteString(" — ")
	line.WriteString(summary.Description)
	if len(summary.Tags) > 0 {
		line.WriteString(" [")
		line.WriteString(strings.Join(summary.Tags, ", "))
		line.WriteString("]")
	}
	if summary.Always {
		line.WriteString(" [始终激活]")
	}
	line.WriteString("\n")
	return line.String()
}
