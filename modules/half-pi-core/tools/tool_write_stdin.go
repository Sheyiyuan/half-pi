package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

type writeStdinArgs struct {
	SessionID      string `json:"session_id"`
	Chars          string `json:"chars"`
	YieldTimeMs    int64  `json:"yield_time_ms"`
	MaxOutputBytes int64  `json:"max_output_bytes"`
}

func init() {
	executor.Register(executor.Tool{
		Name:        "write_stdin",
		Description: "向 exec_command 会话写入输入，或轮询增量输出和退出状态",
		Annotations: executor.ToolAnnotations{Group: "runtime", WorkspaceBound: true, Destructive: true},
		Parameters: &executor.ObjectSchema{
			Required: []string{"session_id"},
			Properties: []executor.PropertySchema{
				{Name: "session_id", Type: "string", Description: "exec_command 返回的会话 ID", Review: executor.ReviewInclude},
				{Name: "chars", Type: "string", Description: "写入的内容，留空仅轮询；可用 Ctrl-C 中断", Review: executor.ReviewInclude},
				{Name: "yield_time_ms", Type: "integer", Description: "等候输出或进程退出的毫秒数（默认 5000，范围 250–30000）", Review: executor.ReviewInclude},
				{Name: "max_output_bytes", Type: "integer", Description: "最大输出字节数（默认 32768，范围 256–262144）", Review: executor.ReviewInclude},
			},
		},
		Check: func(args json.RawMessage) (executor.Decision, string) {
			return checkWriteStdin(args, security.Classify)
		},
		PolicyCheck: func(args json.RawMessage, policy *security.Policy) (executor.Decision, string) {
			return checkWriteStdin(args, policy.Classify)
		},
		Execute: func(ctx context.Context, args json.RawMessage) *executor.ToolResult {
			var p writeStdinArgs
			if err := json.Unmarshal(args, &p); err != nil {
				return &executor.ToolResult{Error: fmt.Errorf("解析 write_stdin 参数: %w", err).Error()}
			}
			limit := 0
			if p.MaxOutputBytes != 0 {
				limit = int(min(max(p.MaxOutputBytes, 256), 262144))
			}
			result, err := SessionManagerFromContext(ctx).WriteStdin(ctx, p.SessionID, p.Chars, execYieldMillis(p.YieldTimeMs), limit)
			if err != nil {
				return &executor.ToolResult{Error: err.Error()}
			}
			return sessionToolResult(result, true)
		},
	})
}

func checkWriteStdin(args json.RawMessage, classify func(string) (security.RiskClass, string)) (executor.Decision, string) {
	var p writeStdinArgs
	if err := json.Unmarshal(args, &p); err != nil {
		return executor.DecisionDeny, fmt.Errorf("解析 write_stdin 参数: %w", err).Error()
	}
	if p.Chars != "" {
		if risk, reason := classify(p.Chars); risk == security.RiskForbidden {
			return executor.DecisionDeny, "blocked by security policy: " + reason
		}
	}
	return executor.DecisionAllow, ""
}
