// Package security 实现风险模式和命令策略检查。
package security

import (
	"slices"
	"strings"
	"sync"
)

// Mode 表示当前的风险模式。
type Mode int

const (
	ModeStrict Mode = iota // 只允许白名单命令
	ModeNormal             // 灰名单命令需要审批（默认）
	ModeTrust              // AI 自行判断风险
	ModeYOLO               // 无条件执行（物理黑名单除外）
)

// Policy 持有安全规则。
type Policy struct {
	Mode        Mode
	blacklist   []hardRule
	whitelist   []rule
	prefixRules []PrefixRule
}

// RiskClass 是与安全模式无关的确定性风险分类。
type RiskClass string

const (
	RiskSafe      RiskClass = "safe"
	RiskSensitive RiskClass = "sensitive"
	RiskForbidden RiskClass = "forbidden"
)

// rule 是一条传统名单规则。
type rule struct {
	pattern string // 匹配模式
	desc    string // 规则说明，用于日志和提示
}

type hardRule struct {
	pattern           string
	desc              string
	command           string
	argPrefix         string
	pipeTo            string
	writeTargetPrefix string
}

// PrefixRule 按命令开头的连续词匹配策略，忽略大小写。
type PrefixRule struct {
	Tokens   []string
	Decision Decision
	Desc     string
}

// AddDenyPrefix 添加在所有模式中生效的拒绝前缀。
func (p *Policy) AddDenyPrefix(tokens []string, desc string) {
	p.addPrefix(tokens, Deny, desc)
}

// AddAskPrefix 添加需要审批的命令前缀。
func (p *Policy) AddAskPrefix(tokens []string, desc string) {
	p.addPrefix(tokens, NeedApproval, desc)
}

// AddAllowPrefix 添加可在严格模式下放行的简单命令前缀。
func (p *Policy) AddAllowPrefix(tokens []string, desc string) {
	p.addPrefix(tokens, Allow, desc)
}

func (p *Policy) addPrefix(tokens []string, decision Decision, desc string) {
	if len(tokens) != 0 {
		p.prefixRules = append(p.prefixRules, PrefixRule{Tokens: slices.Clone(tokens), Decision: decision, Desc: desc})
	}
}

// New 创建一个默认策略（Normal 模式）。
func New() *Policy {
	return &Policy{
		Mode: ModeNormal,
		blacklist: []hardRule{
			{pattern: "rm -rf /", desc: "删除根目录", command: "rm -rf", argPrefix: "/"},
			{pattern: "mkfs", desc: "格式化磁盘", command: "mkfs"},
			{pattern: "dd if=/dev/zero of=/dev/sd", desc: "覆写磁盘", command: "dd if=/dev/zero", argPrefix: "of=/dev/sd"},
			{pattern: ":(){ :|:& };:", desc: "fork 炸弹"},
			{pattern: "> /dev/sd", desc: "覆写磁盘", writeTargetPrefix: "/dev/sd"},
			{pattern: "chmod -r 000 /", desc: "锁定系统", command: "chmod -r 000", argPrefix: "/"},
			{pattern: "wget -o - | sh", desc: "远程执行未验证脚本", command: "wget -o -", pipeTo: "sh"},
			{pattern: "curl | sh", desc: "远程执行未验证脚本", command: "curl", pipeTo: "sh"},
			{pattern: "mv /* /dev/null", desc: "移动系统文件到空设备", command: "mv /* /dev/null"},
			{pattern: "shutdown", desc: "关机", command: "shutdown"},
			{pattern: "reboot", desc: "重启", command: "reboot"},
			{pattern: "init 0", desc: "关机", command: "init 0"},
			{pattern: "poweroff", desc: "关机", command: "poweroff"},
			{desc: "禁止挂载或容器逃逸操作", command: "mount"},
			{desc: "禁止卸载文件系统", command: "umount"},
			{desc: "禁止操作回环块设备", command: "losetup"},
			{desc: "禁止切换命名空间或容器逃逸", command: "nsenter"},
			{pattern: "/dev/nvme", desc: "禁止访问宿主机块设备"},
			{pattern: "/dev/sd", desc: "禁止访问宿主机块设备"},
			{pattern: "/dev/vd", desc: "禁止访问宿主机块设备"},
			{pattern: "/dev/hd", desc: "禁止访问宿主机块设备"},
			{pattern: "/dev/loop", desc: "禁止访问宿主机块设备"},
		},
	}
}

// Clone 返回可独立修改模式和规则的策略副本。
func (p *Policy) Clone() *Policy {
	if p == nil {
		return New()
	}
	clone := *p
	clone.blacklist = slices.Clone(p.blacklist)
	clone.whitelist = slices.Clone(p.whitelist)
	clone.prefixRules = slices.Clone(p.prefixRules)
	for i := range clone.prefixRules {
		clone.prefixRules[i].Tokens = slices.Clone(clone.prefixRules[i].Tokens)
	}
	return &clone
}

// WithMode 返回使用指定模式的策略副本。
func (p *Policy) WithMode(mode Mode) *Policy {
	clone := p.Clone()
	clone.Mode = mode
	return clone
}

// Classify 仅做确定性风险分类，不执行 mode routing。
func (p *Policy) Classify(cmd string) (RiskClass, string) {
	if p == nil {
		p = New()
	}
	return p.classify(cmd, scanShell(cmd))
}

func (p *Policy) classify(cmd string, scan shellScan) (RiskClass, string) {
	cmdLower := strings.ToLower(strings.TrimSpace(cmd))
	for _, r := range p.blacklist {
		if (r.pattern != "" && strings.Contains(cmdLower, r.pattern)) || r.matchesTokens(scan) {
			return RiskForbidden, r.desc
		}
	}
	for _, segment := range scan.commands {
		if r, ok := p.matchPrefix(Deny, segment.argv); ok {
			return RiskForbidden, r.Desc
		}
	}
	switch {
	case scan.HasUnclosedQuote:
		return RiskSensitive, "包含未闭合引号，需人工确认"
	case scan.HasCommandSubstitution:
		return RiskSensitive, "包含命令替换语法，需人工确认"
	case scan.HasProcessSubstitution:
		return RiskSensitive, "包含进程替换语法，需人工确认"
	case scan.HasBraceExpansion:
		return RiskSensitive, "包含花括号展开语法，需人工确认"
	case scan.HasCompoundOperator:
		return RiskSensitive, "包含复合命令链或管道，需人工确认"
	case scan.HasRedirection:
		return RiskSensitive, "包含重定向语法，需人工确认"
	}
	for _, segment := range scan.commands {
		if r, ok := p.matchPrefix(NeedApproval, segment.argv); ok {
			return RiskSensitive, r.Desc
		}
	}
	for _, r := range sensitiveRules {
		if strings.Contains(cmdLower, r.pattern) {
			return RiskSensitive, r.desc
		}
		for _, segment := range scan.commands {
			if strings.EqualFold(shellCommandName(segment.argv[0]), strings.TrimSpace(r.pattern)) {
				return RiskSensitive, r.desc
			}
		}
	}
	return RiskSafe, ""
}

func (p *Policy) matchPrefix(decision Decision, argv []string) (PrefixRule, bool) {
	for _, r := range p.prefixRules {
		if r.Decision == decision && hasTokenPrefix(argv, r.Tokens) {
			return r, true
		}
	}
	return PrefixRule{}, false
}

func hasTokenPrefix(argv, prefix []string) bool {
	if len(prefix) == 0 || len(argv) < len(prefix) {
		return false
	}
	for i, token := range prefix {
		if !strings.EqualFold(argv[i], token) {
			return false
		}
	}
	return true
}

func shellCommandName(token string) string {
	return token[strings.LastIndexByte(token, '/')+1:]
}

func (r hardRule) matchesTokens(scan shellScan) bool {
	if r.writeTargetPrefix != "" {
		for _, target := range scan.writeTargets {
			if strings.HasPrefix(strings.ToLower(target), r.writeTargetPrefix) {
				return true
			}
		}
		return false
	}
	prefix := strings.Fields(r.command)
	if len(prefix) == 0 {
		return false
	}
	for _, cmd := range scan.commands {
		argv := cmd.argv
		if r.pipeTo != "" {
			if !strings.EqualFold(shellCommandName(argv[0]), r.pipeTo) {
				continue
			}
			argv = cmd.pipedFrom
		}
		argv = unwrapCommandWrapper(argv)
		if len(argv) < len(prefix) {
			continue
		}
		name := strings.ToLower(shellCommandName(argv[0]))
		if name != prefix[0] && !(prefix[0] == "mkfs" && strings.HasPrefix(name, "mkfs.")) {
			continue
		}
		if len(prefix) > 1 && !hasTokenPrefix(argv[1:], prefix[1:]) {
			continue
		}
		if r.argPrefix == "" || (len(argv) > len(prefix) && strings.HasPrefix(strings.ToLower(argv[len(prefix)]), r.argPrefix)) {
			return true
		}
	}
	return false
}

// unwrapCommandWrapper 剥离常见的提权/多调用入口前缀（如 sudo、doas、busybox、env），避免绕过命令黑名单。
func unwrapCommandWrapper(argv []string) []string {
	for len(argv) > 1 {
		name := strings.ToLower(shellCommandName(argv[0]))
		switch name {
		case "sudo", "doas", "env":
			i := 1
			for i < len(argv) && (strings.HasPrefix(argv[i], "-") || (name == "env" && strings.Contains(argv[i], "="))) {
				i++
			}
			if i >= len(argv) {
				return argv
			}
			argv = argv[i:]
		case "busybox":
			argv = argv[1:]
		default:
			return argv
		}
	}
	return argv
}

// Decision 是安全检查的结果。
type Decision int

const (
	Allow        Decision = iota // 允许执行
	Deny                         // 拒绝执行（命中黑名单）
	NeedApproval                 // 灰名单，需要用户确认
)

// Check 对命令进行安全检查，返回决策结果和原因。
func (p *Policy) Check(cmd string) (Decision, string) {
	if p == nil {
		p = New()
	}
	scan := scanShell(cmd)
	risk, riskReason := p.classify(cmd, scan)
	if risk == RiskForbidden {
		return Deny, riskReason
	}

	switch p.Mode {
	case ModeStrict:
		if risk == RiskSensitive {
			return NeedApproval, riskReason
		}
		if scan.AllowsPrefixAutoAllow() {
			argv := scan.Segments[0]
			if _, ok := p.matchPrefix(Allow, argv); ok {
				return Allow, ""
			}
			for _, r := range p.whitelist {
				if hasTokenPrefix(argv, strings.Fields(r.pattern)) {
					return Allow, ""
				}
			}
		}
		return NeedApproval, "严格模式，不在白名单中"

	case ModeYOLO:
		return Allow, ""

	case ModeTrust:
		// Reviewer routing 由 Mind Authorizer 处理；Policy 只保留硬拒绝。
		return Allow, ""

	default: // ModeNormal
		if risk == RiskSensitive {
			return NeedApproval, riskReason
		}
		return Allow, ""
	}
}

var sensitiveRules = []rule{
	{pattern: "rm ", desc: "删除操作"},
	{pattern: "mv ", desc: "移动/重命名"},
	{pattern: "> ", desc: "输出重定向到文件"},
	{pattern: ">>", desc: "追加到文件"},
	{pattern: "dd ", desc: "磁盘操作"},
	{pattern: "sudo ", desc: "提权操作"},
	{pattern: "apt ", desc: "包管理操作"},
	{pattern: "apt-get", desc: "包管理操作"},
	{pattern: "pip ", desc: "安装依赖"},
	{pattern: "npm ", desc: "安装依赖"},
	{pattern: "chmod", desc: "修改权限"},
	{pattern: "chown", desc: "修改所有者"},
	{pattern: "kill ", desc: "终止进程"},
	{pattern: "systemctl", desc: "系统服务管理"},
	{pattern: "docker ", desc: "容器操作"},
}

// ── 全局默认策略 ──

var (
	defaultMu     sync.RWMutex
	defaultPolicy = New()
)

// SetPolicy 替换全局默认策略。
func SetPolicy(p *Policy) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if p == nil {
		p = New()
	}
	defaultPolicy = p
}

// SetMode 更新全局默认策略的安全模式。
func SetMode(mode Mode) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	defaultPolicy.Mode = mode
}

// Check 使用全局默认策略检查命令。
func Check(cmd string) (Decision, string) {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultPolicy.Check(cmd)
}

// Classify 使用全局默认策略执行与安全模式无关的风险分类。
func Classify(cmd string) (RiskClass, string) {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultPolicy.Classify(cmd)
}
