package hand

import (
	"context"
	"errors"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/sandbox"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
)

type handAuthorizer struct {
	hand      *Hand
	rpc       protocol.RPC
	now       time.Time
	rejection protocol.RejectCode
}

func (a *handAuthorizer) Authorize(ctx context.Context, frozen executor.FrozenInvocation) executor.Authorization {
	if len(a.rpc.TransientSecrets) > 0 && frozen.Tool != "exec_command" {
		a.rejection = protocol.RejectInvalidRequest
		return handDeny("transient secrets are only supported on exec_command", string(a.rejection))
	}
	if code := a.hand.toolPermissionRejection(frozen.Tool); code != "" {
		a.rejection = code
		return handDeny("tool is not allowed by Hand policy", string(code))
	}
	tool, decision, reason, found := a.hand.toolCatalog().CheckTool(frozen.Tool, frozen.Args)
	if !found {
		a.rejection = protocol.RejectUnknownTool
		return handDeny(reason, string(a.rejection))
	}
	if decision == executor.DecisionDeny {
		a.rejection = protocol.RejectCheckFailed
		return handDeny(reason, string(a.rejection))
	}
	command := isCommandTool(frozen.Tool)
	nativeWrite := tool.Annotations.Group == "fs" && tool.Annotations.Destructive
	if command || nativeWrite {
		runner, err := a.hand.resolveSandbox(ctx)
		if err != nil {
			a.rejection = protocol.RejectCheckFailed
			return handDeny("sandbox unavailable: "+err.Error(), string(a.rejection))
		}
		if nativeWrite && runner != nil && runner.Info().Mode == sandbox.ModeReadOnly {
			a.rejection = protocol.RejectCheckFailed
			return handDeny("read-only sandbox mode forbids native filesystem writes", string(a.rejection))
		}
	}
	if command {
		if escalate, _ := tools.IsSandboxEscalateCommand(frozen.Tool, frozen.Args); escalate {
			if !a.hand.escalationAllowed() {
				a.rejection = protocol.RejectCheckFailed
				return handDeny("sandbox escalation is disabled by Hand configuration", string(a.rejection))
			}
			if err := protocol.ValidateRPCApproval(a.rpc.Approval, a.rpc, a.hand.nodeID(), a.now); err != nil {
				a.rejection = approvalRejectCode(err)
				return handDeny(err.Error(), string(a.rejection))
			}
		}
	}
	if a.rpc.Background != nil {
		if tools.IsTTYCommand(frozen.Tool, frozen.Args) {
			a.rejection = protocol.RejectCheckFailed
			return handDeny(tools.DurableTTYError, string(a.rejection))
		}
		if err := protocol.ValidateRPCApproval(a.rpc.Approval, a.rpc, a.hand.nodeID(), a.now); err != nil {
			a.rejection = approvalRejectCode(err)
			return handDeny(err.Error(), string(a.rejection))
		}
	} else if decision == executor.DecisionConfirm {
		if err := protocol.ValidateApproval(a.rpc.Approval, a.rpc.RunID, a.hand.nodeID(), a.rpc.Tool, a.rpc.Args, a.now); err != nil {
			a.rejection = approvalRejectCode(err)
			return handDeny(err.Error(), string(a.rejection))
		}
	}
	return executor.Authorization{Allowed: true, Decision: "allow", ReasonCode: "hand_policy_allow"}
}

func isCommandTool(name string) bool {
	switch name {
	case "exec_command", "exec_cmd", "exec_ps":
		return true
	default:
		return false
	}
}

func (h *Hand) nodeID() string {
	if h.conn != nil {
		return h.conn.LocalID()
	}
	if h.cfg != nil && h.cfg.Hand.ID != "" {
		return h.cfg.Hand.ID
	}
	return "hand"
}

func handDeny(reason, code string) executor.Authorization {
	return executor.Authorization{Allowed: false, Reason: reason, ReasonCode: code, Decision: "deny"}
}

func approvalRejectCode(err error) protocol.RejectCode {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, protocol.ErrApprovalExpired):
		return protocol.RejectApprovalExpired
	case errors.Is(err, protocol.ErrApprovalDigestMismatch):
		return protocol.RejectApprovalDigestMismatch
	default:
		return protocol.RejectApprovalRequired
	}
}
