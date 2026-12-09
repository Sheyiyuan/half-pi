package security

import (
	"reflect"
	"testing"
)

func TestAnalyzeShellCommand(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		want ShellAnalysis
	}{
		{"adjacent quotes and escapes", `g'i't status "two words" a\ b a\;b '' "\q" "\$x"`, ShellAnalysis{
			Segments: [][]string{{"git", "status", "two words", "a b", "a;b", "", `\q`, "$x"}},
		}},
		{"operators", "git status&&id||pwd;git diff|cat|&head&ls\nwhoami", ShellAnalysis{
			HasCompoundOperator: true,
			Segments:            [][]string{{"git", "status"}, {"id"}, {"pwd"}, {"git", "diff"}, {"cat"}, {"head"}, {"ls"}, {"whoami"}},
		}},
		{"empty segments", "\n; ; ls\n", ShellAnalysis{HasCompoundOperator: true, Segments: [][]string{{"ls"}}}},
		{"continued line", "g\\\nit status", ShellAnalysis{Segments: [][]string{{"git", "status"}}}},
		{"single quote literals", "echo '$(not_executed)' 'a && b' '{a,b}' '`id`' '<(id)' 'a\nb'", ShellAnalysis{
			Segments: [][]string{{"echo", "$(not_executed)", "a && b", "{a,b}", "`id`", "<(id)", "a\nb"}},
		}},
		{"double quote literals", "echo \"a && b\" \"{a,b}\" \"<(id)\" \"\\`id\\`\"", ShellAnalysis{
			Segments: [][]string{{"echo", "a && b", "{a,b}", "<(id)", "`id`"}},
		}},
		{"nested command substitution", `echo "$(printf '%s' "$(id)")" tail`, ShellAnalysis{
			HasCommandSubstitution: true, Segments: [][]string{{"echo", `$(printf '%s' "$(id)")`, "tail"}},
		}},
		{"backticks in double quotes", "echo \"`whoami`\"", ShellAnalysis{
			HasCommandSubstitution: true, Segments: [][]string{{"echo", "`whoami`"}},
		}},
		{"process substitutions", `cat <(printf '%s' ')') >(id)`, ShellAnalysis{
			HasProcessSubstitution: true, Segments: [][]string{{"cat", `<(printf '%s' ')')`, ">(id)"}},
		}},
		{"redirection targets excluded", `>out cat 2>err <in "2">other &>>all tail`, ShellAnalysis{
			HasRedirection: true, Segments: [][]string{{"cat", "2", "tail"}},
		}},
		{"brace expansion", `ls x{a,b} {1..5}`, ShellAnalysis{
			HasBraceExpansion: true, Segments: [][]string{{"ls", "x{a,b}", "{1..5}"}},
		}},
		{"literal braces", `ls {abc} \{a,b} {a","b} {a\,b}`, ShellAnalysis{
			Segments: [][]string{{"ls", "{abc}", "{a,b}", "{a,b}", "{a,b}"}},
		}},
		{"unclosed single quote", "echo 'unclosed", ShellAnalysis{
			HasUnclosedQuote: true, Segments: [][]string{{"echo", "unclosed"}},
		}},
		{"unclosed double quote", `echo "unclosed`, ShellAnalysis{
			HasUnclosedQuote: true, Segments: [][]string{{"echo", "unclosed"}},
		}},
		{"comment", `echo '#word' # $(id); > out`, ShellAnalysis{Segments: [][]string{{"echo", "#word"}}}},
		{"empty", " \t", ShellAnalysis{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AnalyzeShellCommand(tt.cmd); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("AnalyzeShellCommand(%q) = %+v, want %+v", tt.cmd, got, tt.want)
			}
		})
	}
}

func TestShellPrefixAllow(t *testing.T) {
	p := New().WithMode(ModeStrict)
	p.AddAllowPrefix([]string{"git", "status"}, "查看状态")
	p.whitelist = []rule{{pattern: "ls"}, {pattern: "echo"}}
	for _, cmd := range []string{"git status", "git status --short", `GiT "StAtUs"`, `g\it status`, "ls -la", "echo '$(not_executed)'", "echo 'a && b'", "echo '{a,b}'"} {
		if got, reason := p.Check(cmd); got != Allow {
			t.Errorf("Check(%q) = %v, %q, want Allow", cmd, got, reason)
		}
	}
	for _, cmd := range []string{"git push", "git statuses", "gitstatus", `"git status"`, "printf ls", "lsof"} {
		if got, reason := p.Check(cmd); got != NeedApproval {
			t.Errorf("Check(%q) = %v, %q, want NeedApproval", cmd, got, reason)
		}
	}
}

func TestShellUnsafeConstructDowngrade(t *testing.T) {
	p := New()
	p.AddAllowPrefix([]string{"git", "status"}, "查看状态")
	p.AddAllowPrefix([]string{"cat"}, "读取")
	p.whitelist = []rule{{pattern: "ls"}, {pattern: "echo"}}
	tests := []struct{ cmd, reason string }{
		{"git status && rm -rf build", "包含复合命令链或管道，需人工确认"},
		{"git status || id", "包含复合命令链或管道，需人工确认"},
		{"git status; id", "包含复合命令链或管道，需人工确认"},
		{"git status | cat", "包含复合命令链或管道，需人工确认"},
		{"ls -la && rm foo", "包含复合命令链或管道，需人工确认"},
		{"git status\n", "包含复合命令链或管道，需人工确认"},
		{"ls $(whoami)", "包含命令替换语法，需人工确认"},
		{`echo "$(whoami)"`, "包含命令替换语法，需人工确认"},
		{"echo `whoami`", "包含命令替换语法，需人工确认"},
		{"cat <(id)", "包含进程替换语法，需人工确认"},
		{"ls {a,b}", "包含花括号展开语法，需人工确认"},
		{"echo hello > out.txt", "包含重定向语法，需人工确认"},
		{`echo "unclosed`, "包含未闭合引号，需人工确认"},
	}
	for _, tt := range tests {
		t.Run(tt.cmd, func(t *testing.T) {
			if AnalyzeShellCommand(tt.cmd).AllowsPrefixAutoAllow() {
				t.Error("unsafe syntax permits prefix auto-allow")
			}
			for _, mode := range []Mode{ModeStrict, ModeNormal, ModeTrust, ModeYOLO} {
				policy := p.WithMode(mode)
				if risk, reason := policy.Classify(tt.cmd); risk != RiskSensitive || reason != tt.reason {
					t.Errorf("mode %v: Classify = %q, %q, want RiskSensitive, %q", mode, risk, reason, tt.reason)
				}
				want, wantReason := NeedApproval, tt.reason
				if mode == ModeTrust || mode == ModeYOLO {
					want, wantReason = Allow, ""
				}
				if got, reason := policy.Check(tt.cmd); got != want || reason != wantReason {
					t.Errorf("mode %v: Check = %v, %q, want %v, %q", mode, got, reason, want, wantReason)
				}
			}
		})
	}
}

func TestShellBlacklistAcrossSegments(t *testing.T) {
	p := New()
	for _, cmd := range []string{
		"git status && rm -rf /", "echo ok; mkfs.ext4 /dev/sda",
		"git status && 'rm'\t'-rf'\t'/'", `echo ok; m"k"fs.ext4 /dev/sda`,
		`echo ok; sh"ut"down`, "echo ok; c'u'rl\t|\n s'h'", `echo ok > '/dev/sda'`,
		`echo "$(r"m" '-rf' '/')"`,
	} {
		for _, mode := range []Mode{ModeStrict, ModeNormal, ModeTrust, ModeYOLO} {
			policy := p.WithMode(mode)
			if got, reason := policy.Check(cmd); got != Deny || reason == "" {
				t.Errorf("mode %v: Check(%q) = %v, %q, want Deny", mode, cmd, got, reason)
			}
		}
	}
}

func TestShellPrefixPrecedence(t *testing.T) {
	p := New().WithMode(ModeStrict)
	p.AddAllowPrefix([]string{"git"}, "Git")
	p.AddAskPrefix([]string{"git", "push"}, "推送")
	p.AddDenyPrefix([]string{"git", "push", "--force"}, "强制推送")
	p.AddAllowPrefix([]string{"git", "push", "--force"}, "强制推送放行")
	p.AddAllowPrefix([]string{"rm"}, "删除放行")
	p.whitelist = []rule{{pattern: "rm"}}
	for _, tt := range []struct {
		cmd      string
		decision Decision
		risk     RiskClass
		reason   string
	}{
		{"git status", Allow, RiskSafe, ""},
		{"git push origin", NeedApproval, RiskSensitive, "推送"},
		{"git push --force origin", Deny, RiskForbidden, "强制推送"},
		{`echo ok; Git "PUSH" '--Force' origin`, Deny, RiskForbidden, "强制推送"},
		{"rm", NeedApproval, RiskSensitive, "删除操作"},
		{`r"m" file`, NeedApproval, RiskSensitive, "删除操作"},
	} {
		if got, reason := p.Check(tt.cmd); got != tt.decision || reason != tt.reason {
			t.Errorf("Check(%q) = %v, %q, want %v, %q", tt.cmd, got, reason, tt.decision, tt.reason)
		}
		if risk, reason := p.Classify(tt.cmd); risk != tt.risk || reason != tt.reason {
			t.Errorf("Classify(%q) = %q, %q, want %q, %q", tt.cmd, risk, reason, tt.risk, tt.reason)
		}
	}
	for _, mode := range []Mode{ModeNormal, ModeTrust, ModeYOLO} {
		policy := p.WithMode(mode)
		if got, _ := policy.Check("echo ok; git push --force"); got != Deny {
			t.Errorf("mode %v: compound deny = %v, want Deny", mode, got)
		}
		want := Allow
		if mode == ModeNormal {
			want = NeedApproval
		}
		if got, _ := policy.Check("git push"); got != want {
			t.Errorf("mode %v: ask = %v, want %v", mode, got, want)
		}
	}
}

func TestShellPrefixClone(t *testing.T) {
	p := New().WithMode(ModeStrict)
	tokens := []string{"git", "status"}
	p.AddAllowPrefix(tokens, "查看状态")
	tokens[1] = "log"
	clone := p.Clone()
	clone.prefixRules[0].Tokens[1] = "diff"
	clone.AddDenyPrefix([]string{"git", "status"}, "限制查看状态")
	for _, tt := range []struct {
		policy *Policy
		cmd    string
		want   Decision
	}{
		{p, "git status", Allow},
		{p, "git log", NeedApproval},
		{p, "git diff", NeedApproval},
		{clone, "git diff", Allow},
		{clone, "git status", Deny},
	} {
		if got, reason := tt.policy.Check(tt.cmd); got != tt.want {
			t.Errorf("Check(%q) = %v, %q, want %v", tt.cmd, got, reason, tt.want)
		}
	}
}
