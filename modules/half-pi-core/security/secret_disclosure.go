package security

import "strings"

// ExecSecretDisclosure 判断带有瞬时密钥的命令是否执行已知的查看、编码或传输操作。
func ExecSecretDisclosure(command string, envNames []string) bool {
	scan := scanShell(command)
	lowerCommand := strings.ToLower(command)
	referencesSecret := false
	for _, name := range envNames {
		name = strings.ToLower(name)
		if strings.Contains(lowerCommand, "$"+name) || strings.Contains(lowerCommand, "${"+name) ||
			strings.Contains(lowerCommand, "%"+name+"%") || strings.Contains(lowerCommand, "$env:"+name) ||
			strings.Contains(lowerCommand, "!"+name+"!") {
			referencesSecret = true
			break
		}
	}
	if referencesSecret && scan.HasRedirection {
		return true
	}
	for _, cmd := range scan.commands {
		argv := cmd.argv
		for len(argv) > 1 {
			word := argv[0]
			if word != "command" && word != "builtin" && !strings.Contains(word, "=") {
				break
			}
			argv = argv[1:]
		}
		for _, words := range [][]string{argv, unwrapCommandWrapper(argv)} {
			name := strings.TrimSuffix(shellCommandName(strings.ToLower(strings.ReplaceAll(words[0], `\`, "/"))), ".exe")
			switch name {
			case "env", "printenv", "set", "echo", "printf", "base64", "xxd", "od", "rev", "write-output", "write-host", "out-string":
				return true
			case "get-childitem", "gci", "get-item", "get-content", "cat", "type", "curl", "wget", "nc", "scp", "invoke-webrequest", "invoke-restmethod":
				if referencesSecret || strings.Contains(lowerCommand, "env:") {
					return true
				}
			case "python", "python2", "python3", "py":
				if strings.Contains(lowerCommand, "environ") || strings.Contains(lowerCommand, "getenv") {
					return true
				}
			case "sh", "bash", "zsh", "fish", "cmd", "powershell", "pwsh":
				// 内嵌解释器自行解释引号和语法，直接交给人工审批。
				return true
			}
		}
	}
	return false
}
