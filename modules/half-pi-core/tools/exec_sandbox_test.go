package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
)

type spySandboxRunner struct {
	wrapped atomic.Int32
}

func (s *spySandboxRunner) Wrap(cmd *exec.Cmd) (*exec.Cmd, error) {
	s.wrapped.Add(1)
	return cmd, nil
}

func (s *spySandboxRunner) Info() sandbox.Info {
	return sandbox.Info{
		Mode:         sandbox.ModeWorkspaceWrite,
		Backend:      sandbox.BackendBwrap,
		AllowNetwork: true,
		Available:    true,
	}
}

func TestExecCommandSandboxSchemaAndCheck(t *testing.T) {
	tool, ok := executor.FindTool("exec_command")
	if !ok {
		t.Fatal("exec_command not registered")
	}
	found := map[string]executor.PropertySchema{}
	for _, prop := range tool.Parameters.Properties {
		found[prop.Name] = prop
	}
	if prop, ok := found["sandbox_escalate"]; !ok || prop.Type != "boolean" || prop.Review != executor.ReviewInclude {
		t.Fatalf("unexpected sandbox_escalate schema: %+v", prop)
	}
	if prop, ok := found["justification"]; !ok || prop.Type != "string" || prop.Review != executor.ReviewInclude {
		t.Fatalf("unexpected justification schema: %+v", prop)
	}

	// 缺少或纯空白 justification 时拒绝。
	for _, raw := range []string{
		`{"command":"echo ok","sandbox_escalate":true}`,
		`{"command":"echo ok","sandbox_escalate":true,"justification":"   "}`,
	} {
		dec, reason := tool.Check(json.RawMessage(raw))
		if dec != executor.DecisionDeny || !strings.Contains(reason, "justification") {
			t.Fatalf("Check(%s) = (%v, %q), want DecisionDeny with justification reason", raw, dec, reason)
		}
		res := tool.Execute(context.Background(), json.RawMessage(raw))
		if res.Success || !strings.Contains(res.Error, "justification") {
			t.Fatalf("Execute(%s) = %+v, want error mentioning justification", raw, res)
		}
	}

	// 提供合法 justification 时必须进入确认态。
	dec, reason := tool.Check(json.RawMessage(`{"command":"echo ok","sandbox_escalate":true,"justification":"need host docker socket"}`))
	if dec != executor.DecisionConfirm || !strings.Contains(reason, "need host docker socket") {
		t.Fatalf("Check valid escalate = (%v, %q), want DecisionConfirm", dec, reason)
	}

	if escalate, why := IsSandboxEscalateCommand("exec_command", json.RawMessage(`{"command":"echo ok","sandbox_escalate":true,"justification":"  need access  "}`)); !escalate || why != "need access" {
		t.Fatalf("IsSandboxEscalateCommand = (%t, %q)", escalate, why)
	}
}

func TestExecSandboxWrappingAndEscalationApproval(t *testing.T) {
	tool, ok := executor.FindTool("exec_command")
	if !ok {
		t.Fatal("exec_command not registered")
	}

	runner := &spySandboxRunner{}
	ctx := WithExecSandbox(context.Background(), runner)

	// 1. 普通 SessionManager 执行必须走沙箱包装。
	res := tool.Execute(ctx, json.RawMessage(`{"command":"echo hi"}`))
	if !res.Success {
		t.Fatalf("normal exec failed: %+v", res)
	}
	if runner.wrapped.Load() != 1 {
		t.Fatalf("wrapped count after normal exec = %d, want 1", runner.wrapped.Load())
	}

	// 2. 仅传 sandbox_escalate=true 但上下文未批准时，仍必须走沙箱包装。
	res = tool.Execute(ctx, json.RawMessage(`{"command":"echo hi","sandbox_escalate":true,"justification":"need host"}`))
	if !res.Success {
		t.Fatalf("unapproved escalate exec failed: %+v", res)
	}
	if runner.wrapped.Load() != 2 {
		t.Fatalf("wrapped count after unapproved escalate = %d, want 2", runner.wrapped.Load())
	}

	// 3. 上下文显式批准且参数声明 sandbox_escalate=true 时，跳过沙箱包装。
	approvedCtx := WithSandboxEscalationApproved(ctx)
	res = tool.Execute(approvedCtx, json.RawMessage(`{"command":"echo hi","sandbox_escalate":true,"justification":"need host"}`))
	if !res.Success {
		t.Fatalf("approved escalate exec failed: %+v", res)
	}
	if runner.wrapped.Load() != 2 {
		t.Fatalf("wrapped count after approved escalate = %d, want 2", runner.wrapped.Load())
	}

	// 4. 传统同步超时路径（legacyTimeout）同样遵守沙箱包装与批准规则。
	res = tool.Execute(ctx, json.RawMessage(`{"command":"echo legacy","timeout":5}`))
	if !res.Success {
		t.Fatalf("legacy exec failed: %+v", res)
	}
	if runner.wrapped.Load() != 3 {
		t.Fatalf("wrapped count after legacy exec = %d, want 3", runner.wrapped.Load())
	}
	res = tool.Execute(approvedCtx, json.RawMessage(`{"command":"echo legacy","timeout":5,"sandbox_escalate":true,"justification":"need host"}`))
	if !res.Success {
		t.Fatalf("approved legacy exec failed: %+v", res)
	}
	if runner.wrapped.Load() != 3 {
		t.Fatalf("wrapped count after approved legacy exec = %d, want 3", runner.wrapped.Load())
	}
}

func TestSandboxEscalationRejectsSessionAdmission(t *testing.T) {
	tool, _ := executor.FindTool("exec_command")
	args := json.RawMessage(`{"command":"echo hi","sandbox_escalate":true,"justification":"test only","tty":true}`)
	if decision, reason := tool.Check(args); decision != executor.DecisionDeny || reason != errSandboxEscalationSession.Error() {
		t.Fatalf("interactive escalation check = (%v, %q)", decision, reason)
	}
	ctx := WithSandboxEscalationApproved(t.Context())
	if result := tool.Execute(ctx, args); result.Success || result.Error != errSandboxEscalationSession.Error() {
		t.Fatalf("interactive escalation execution = %+v", result)
	}
	manager := NewSessionManager(SessionManagerConfig{})
	t.Cleanup(manager.Close)
	_, err := manager.Start(ctx, ExecSessionRequest{Command: "echo hi", SandboxEscalate: true, Justification: "test only"})
	if !errors.Is(err, errSandboxEscalationSession) {
		t.Fatalf("direct session admission = %v", err)
	}
}
