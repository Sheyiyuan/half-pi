package agentcore

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/xml"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

//go:embed default_soul.md
var defaultSoul string

const trustAndSecurity = `信任顺序：System > User > Workspace AGENTS.md > Tool Output / Session Reports。
运行上下文中的 security_mode 表示当前安全模式。
- strict：仅允许白名单操作，拒绝敏感操作。
- normal：敏感操作由系统请求用户确认。
- review：隔离的安全审核模型决定自动放行或交由用户审批。
- yolo：跳过常规安全审批，硬拒绝和强制确认仍然生效。
支持 confirm 参数的工具可用 confirm: true 请求执行前确认，由系统负责与用户交互。`

const toolPrinciples = `工作环境工具以当前激活或用户选定的 Hand 为目标。核对设备、工作区和可用工具；路径绑定仅表示定位信息。
编辑或覆盖已有文件前先读取当前内容。处理外部系统间的衔接时，优先使用可验证的代码、CLI 或已有 Skill。
explicit_references 中激活的 Skill 正文只适用于附带它的用户轮次。
attached_artifacts 提供附件元数据。需要读写上传附件的内容时，先用 fetch_artifact 将 face_to_hand 附件保存到所选工作区。`

// PromptSection 描述系统提示词中的一个有序段落。
type PromptSection struct {
	Order   int
	Name    string
	Content string
}

// PromptAssembler 按顺序和名称装配系统提示词。
type PromptAssembler []PromptSection

// Assemble 去除空段落，并用空行连接排序后的段落。
func (sections PromptAssembler) Assemble() string {
	ordered := slices.Clone(sections)
	slices.SortStableFunc(ordered, func(a, b PromptSection) int {
		if order := cmp.Compare(a.Order, b.Order); order != 0 {
			return order
		}
		return cmp.Compare(a.Name, b.Name)
	})
	var parts []string
	for _, section := range ordered {
		if content := strings.TrimSpace(section.Content); content != "" {
			parts = append(parts, content)
		}
	}
	return strings.Join(parts, "\n\n")
}

// SetDefaultSoulPath 设置会话首次装配提示词时使用的用户 Soul 路径。
func (c *Core) SetDefaultSoulPath(path string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.defaultSoulPath = path
}

// SetSoulOverride 设置会话首次装配提示词时使用的 Soul 覆盖路径。
func (c *Core) SetSoulOverride(path string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.systemPrompt == "" {
		c.sessionSoulPath = path
	}
}

// SetRoleMemory 设置会话首次装配提示词时冻结的 Role 长期记忆。
func (c *Core) SetRoleMemory(memory string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.systemPrompt == "" {
		c.roleMemory = memory
	}
}

func (c *Core) promptSnapshot() (string, string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.systemPrompt == "" {
		sections := PromptAssembler{
			{Order: 0, Name: "identity", Content: resolveSoul(c.sessionSoulPath, c.groupSoulPath, c.defaultSoulPath)},
			{Order: 100, Name: "trust_and_security", Content: trustAndSecurity},
			{Order: 200, Name: "tool_principles", Content: toolPrinciples},
			{Order: 300, Name: "role_memory", Content: c.roleMemory},
		}
		if c.skills != nil {
			sections = append(sections, PromptSection{Order: 400, Name: "skill_index", Content: c.skills.IndexForGroup(c.groupID)})
		}
		c.systemPrompt = sections.Assemble()
		c.systemPromptDigest = corelifecycle.HashString(c.systemPrompt)
	}
	return c.systemPrompt, c.systemPromptDigest
}

func resolveSoul(paths ...string) string {
	const maxSoulBytes = 64 << 10
	for _, path := range paths {
		if path == "" {
			continue
		}
		if soul := readSoul(path, maxSoulBytes); soul != "" {
			return soul
		}
	}
	return defaultSoul
}

func readSoul(path string, limit int64) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return ""
	}
	file, err := openSoulFile(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// RuntimeProjectWorkspace 是模型运行上下文中的项目工作目录。
type RuntimeProjectWorkspace struct {
	HandID  string
	Status  string
	WorkDir string
	Label   string
}

// RuntimeSecret 是模型运行上下文中当前 Hand 可用的保险箱密钥元数据（不含明文）。
type RuntimeSecret struct {
	Name        string
	Kind        string
	Description string
}

// RuntimeContextSnapshot 描述用户轮次开始时的安全模式和默认工作环境。
type RuntimeContextSnapshot struct {
	ProjectID                   string
	ProjectName                 string
	ProjectDefaultHandID        string
	ProjectWorkspaces           []RuntimeProjectWorkspace
	SecurityMode                string
	ActiveHandID                string
	HandStatus                  string
	OS                          string
	Arch                        string
	WorkDir                     string
	ActiveWorkspaceDir          string
	Sandbox                     string
	CustomTools                 []string
	AvailableSecrets            []RuntimeSecret
	WorkspaceInstructions       string
	WorkspaceInstructionsDigest string
}

// SetRuntimeContextProvider 设置读取每轮工作环境的回调。
func (c *Core) SetRuntimeContextProvider(provider func(context.Context) RuntimeContextSnapshot) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.runtimeContextProvider = provider
}

func (c *Core) runtimeContextSnapshot(ctx context.Context) RuntimeContextSnapshot {
	c.stateMu.RLock()
	mode, activeHand, provider := c.Mode, c.activeHand, c.runtimeContextProvider
	c.stateMu.RUnlock()
	snapshot := RuntimeContextSnapshot{ActiveHandID: activeHand}
	if provider != nil {
		snapshot = provider(ctx)
	}
	snapshot.SecurityMode = mode
	if snapshot.HandStatus == "" {
		snapshot.HandStatus = "none"
		if snapshot.ActiveHandID != "" {
			snapshot.HandStatus = "offline"
		}
	}
	snapshot.WorkspaceInstructions = tools.BoundWorkspaceInstructions(snapshot.WorkspaceInstructions)
	snapshot.WorkspaceInstructionsDigest = corelifecycle.HashString(snapshot.WorkspaceInstructions)
	return snapshot
}

func environmentContextBlocks(snapshot RuntimeContextSnapshot, history []llm.Message) string {
	blocks := runtimeContextBlock(snapshot, history)
	appendModelContextBlock(&blocks, workspaceInstructionsBlock(snapshot, history))
	return blocks
}

const runtimeContextPrefix = "<runtime_context>\n<security_mode>"
const workspaceInstructionsPrefix = `<workspace_instructions source="AGENTS.md"`
const availableSecretsUsageRule = "Do not print, slice, encode, or probe injected secret values (e.g. echo/printf/head/cut/base64); pass handles strictly to target commands."

func runtimeContextBlock(snapshot RuntimeContextSnapshot, history []llm.Message) string {
	var block strings.Builder
	block.WriteString(runtimeContextPrefix)
	writeXMLValue(&block, snapshot.SecurityMode)
	block.WriteString("</security_mode>\n<active_hand")
	writeXMLAttr(&block, "id", snapshot.ActiveHandID)
	writeXMLAttr(&block, "status", snapshot.HandStatus)
	for _, attr := range []struct{ name, value string }{
		{"os", snapshot.OS}, {"arch", snapshot.Arch}, {"workdir", snapshot.WorkDir},
		{"active_workspace_dir", snapshot.ActiveWorkspaceDir},
		{"sandbox", snapshot.Sandbox},
	} {
		if attr.value != "" {
			writeXMLAttr(&block, attr.name, attr.value)
		}
	}
	block.WriteString(">\n")
	if len(snapshot.CustomTools) != 0 {
		names := slices.Clone(snapshot.CustomTools)
		slices.Sort(names)
		block.WriteString("<custom_tools>")
		writeXMLValue(&block, strings.Join(slices.Compact(names), ", "))
		block.WriteString("</custom_tools>\n")
	}
	block.WriteString("</active_hand>\n")
	if snapshot.ProjectID != "" || snapshot.ProjectName != "" {
		block.WriteString("<active_project")
		if snapshot.ProjectID != "" {
			writeXMLAttr(&block, "id", snapshot.ProjectID)
		}
		if snapshot.ProjectName != "" {
			writeXMLAttr(&block, "name", snapshot.ProjectName)
		}
		if snapshot.ProjectDefaultHandID != "" {
			writeXMLAttr(&block, "default_hand", snapshot.ProjectDefaultHandID)
		}
		block.WriteString(">\n")
		for _, grouped := range groupProjectWorkspaces(snapshot.ProjectWorkspaces) {
			block.WriteString("<workspace")
			writeXMLAttr(&block, "hand_id", grouped.handID)
			writeXMLAttr(&block, "status", grouped.status)
			writeXMLAttr(&block, "paths", strings.Join(grouped.paths, ", "))
			if len(grouped.labels) > 0 {
				writeXMLAttr(&block, "label", strings.Join(grouped.labels, ", "))
			}
			block.WriteString(" />\n")
		}
		block.WriteString("</active_project>\n")
	}
	if len(snapshot.AvailableSecrets) > 0 {
		block.WriteString("<available_secrets")
		writeXMLAttr(&block, "rule", availableSecretsUsageRule)
		block.WriteString(">\n")
		for _, sec := range snapshot.AvailableSecrets {
			block.WriteString("<secret")
			writeXMLAttr(&block, "name", sec.Name)
			writeXMLAttr(&block, "kind", sec.Kind)
			if sec.Description != "" {
				writeXMLAttr(&block, "description", sec.Description)
			}
			block.WriteString(" />\n")
		}
		block.WriteString("</available_secrets>\n")
	}
	block.WriteString("</runtime_context>")
	if block.String() == lastContextBlock(history, runtimeContextPrefix, "</runtime_context>") {
		return ""
	}
	return block.String()
}

type groupedProjectWorkspace struct {
	handID string
	status string
	paths  []string
	labels []string
}

func groupProjectWorkspaces(workspaces []RuntimeProjectWorkspace) []groupedProjectWorkspace {
	if len(workspaces) == 0 {
		return nil
	}
	groups := make([]groupedProjectWorkspace, 0, len(workspaces))
	indexByHand := make(map[string]int, len(workspaces))
	for _, ws := range workspaces {
		status := ws.Status
		if status != "online" {
			status = "offline"
		}
		idx, exists := indexByHand[ws.HandID]
		if !exists {
			idx = len(groups)
			indexByHand[ws.HandID] = idx
			groups = append(groups, groupedProjectWorkspace{handID: ws.HandID, status: status})
		} else if status == "online" {
			groups[idx].status = "online"
		}
		if ws.WorkDir != "" && !slices.Contains(groups[idx].paths, ws.WorkDir) {
			groups[idx].paths = append(groups[idx].paths, ws.WorkDir)
		}
		if ws.Label != "" && !slices.Contains(groups[idx].labels, ws.Label) {
			groups[idx].labels = append(groups[idx].labels, ws.Label)
		}
	}
	return groups
}

func workspaceInstructionsBlock(snapshot RuntimeContextSnapshot, history []llm.Message) string {
	last := lastContextBlock(history, workspaceInstructionsPrefix, "</workspace_instructions>")
	if snapshot.WorkspaceInstructions == "" && last == "" {
		return ""
	}
	var block strings.Builder
	block.WriteString(workspaceInstructionsPrefix)
	writeXMLAttr(&block, "hand_id", snapshot.ActiveHandID)
	writeXMLAttr(&block, "digest", snapshot.WorkspaceInstructionsDigest)
	block.WriteByte('>')
	lastHeader, _, _ := strings.Cut(last, "\n")
	if block.String() == lastHeader {
		return ""
	}
	block.WriteByte('\n')
	writeXMLValue(&block, snapshot.WorkspaceInstructions)
	block.WriteString("\n</workspace_instructions>")
	return block.String()
}

func lastContextBlock(history []llm.Message, prefix, suffix string) string {
	for i := len(history) - 1; i >= 0; i-- {
		message := history[i]
		if message.Role != llm.RoleUser {
			continue
		}
		block := message.ContextBlocks
		if !strings.HasPrefix(block, prefix) {
			_, tail, found := strings.Cut(block, "\n\n"+prefix)
			if !found {
				continue
			}
			block = prefix + tail
		}
		if body, _, ok := strings.Cut(block, suffix); ok {
			return body + suffix
		}
	}
	return ""
}

func writeXMLAttr(block *strings.Builder, name, value string) {
	block.WriteByte(' ')
	block.WriteString(name)
	block.WriteString(`="`)
	writeXMLValue(block, value)
	block.WriteByte('"')
}

func writeXMLValue(block *strings.Builder, value string) {
	_ = xml.EscapeText(block, []byte(value))
}
