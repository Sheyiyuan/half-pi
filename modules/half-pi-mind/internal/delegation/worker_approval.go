package delegation

import (
	"context"
	"fmt"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
)

const evidenceApprovalPolicyVersion = "delegation-evidence-v1"

// EvidenceApproval 要求用户对读取结构化结果和日志的冻结动作逐次裁决。
type EvidenceApproval struct {
	Broker *approval.Broker
}

func (a *EvidenceApproval) confirm(ctx context.Context, read *workerRead, frozen executor.FrozenInvocation) (approval.Resolution, error) {
	if a == nil || a.Broker == nil || !HasScheduledBudget(ctx) {
		return approval.Resolution{}, ErrApprovalRequired
	}
	record := read.record
	reason := fmt.Sprintf("委派读取任务 %s", read.ref.TaskID)
	if read.ref.Kind == EvidenceLog {
		reason = fmt.Sprintf("%s 的日志（偏移 %d，最多 %d 字节）", reason, read.ref.Offset, read.ref.Limit)
	}
	resolution := a.Broker.Confirm(ctx, approval.Request{
		Meta: frozen.Meta, ConversationID: record.Parent.ConversationID, RequestID: record.Parent.ChatID,
		Tool: frozen.Tool, Reason: reason, ArgsDigest: frozen.ArgsDigest,
		Delegation: approval.DelegationBinding{
			ID: record.ID, HandID: record.Grant.HandID, Step: read.sequence, PolicyVersion: evidenceApprovalPolicyVersion,
		},
	})
	if err := context.Cause(ctx); err != nil {
		return approval.Resolution{}, err
	}
	switch {
	case resolution.Status == approval.StatusExpired:
		return approval.Resolution{}, ErrApprovalExpired
	case resolution.Decision == protocol.FaceApprovalDenyOnce:
		return approval.Resolution{}, ErrApprovalDenied
	case resolution.Status == approval.StatusResolved && resolution.Decision == "":
		return approval.Resolution{}, approval.ErrProcessInterrupted
	case resolution.Decision != protocol.FaceApprovalAllowOnce || resolution.ApprovalID == "" || resolution.ExpiresAt.IsZero():
		return approval.Resolution{}, ErrApprovalRequired
	}
	if err := ResumeAfterApproval(ctx, resolution.ApprovalID); err != nil {
		return approval.Resolution{}, err
	}
	if !time.Now().Before(resolution.ExpiresAt) {
		return approval.Resolution{}, ErrApprovalExpired
	}
	return resolution, nil
}
