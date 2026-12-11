package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const delegationEvidenceBytes = 4096

type delegationEvidence struct {
	store        *store.Store
	authority    *remoteexec.Authority
	tasks        *remoteexec.TaskService
	pilot        config.DelegationConfig
	rulesEnabled bool
}

func (d delegationEvidence) allowed(_ context.Context, conversationID, principalID string) bool {
	return d.pilot.Enabled && slices.Contains(d.pilot.ConversationIDs, conversationID) && slices.Contains(d.pilot.PrincipalIDs, principalID)
}

func (d delegationEvidence) grant(ctx context.Context, conversationID, handID string, taskIDs []string) (delegation.Grant, error) {
	peer := d.authority.Hub.PeerByType(hub.PeerHand, handID)
	if peer == nil || peer.Info == nil || strings.TrimSpace(peer.Info.WorkDir) == "" {
		return delegation.Grant{}, delegation.ErrDeviceUnavailable
	}
	for _, id := range taskIDs {
		if _, err := d.ownedTask(ctx, conversationID, handID, id); err != nil {
			return delegation.Grant{}, err
		}
	}
	if d.authority.Hub.PeerByType(hub.PeerHand, handID) != peer {
		return delegation.Grant{}, delegation.ErrDeviceChanged
	}
	return delegation.Grant{HandID: handID, WorkspaceDigest: lifecycle.HashString(peer.Info.WorkDir), TaskIDs: taskIDs}, nil
}

func (d delegationEvidence) eligible(ctx context.Context, record delegation.Record) error {
	if !d.permits(ctx, record) {
		return delegation.ErrForbidden
	}
	return d.validatePeer(record, nil)
}

type delegationPeerKey struct{}

func (d delegationEvidence) pin(worker delegation.Worker) delegation.Worker {
	return func(ctx context.Context, record delegation.Record) (delegation.Outcome, error) {
		peer := d.authority.Hub.PeerByType(hub.PeerHand, record.Grant.HandID)
		if peer == nil {
			return delegation.Outcome{Status: delegation.StatusFailed, Reason: delegation.ReasonDeviceUnavailable}, nil
		}
		return worker(context.WithValue(ctx, delegationPeerKey{}, peer), record)
	}
}

func (d delegationEvidence) validatePeer(record delegation.Record, pinned *hub.Peer) error {
	peer := d.authority.Hub.PeerByType(hub.PeerHand, record.Grant.HandID)
	if pinned != nil && peer != pinned {
		return delegation.ErrDeviceChanged
	}
	if peer == nil {
		return delegation.ErrDeviceUnavailable
	}
	if peer.Info == nil || strings.TrimSpace(peer.Info.WorkDir) == "" || lifecycle.HashString(peer.Info.WorkDir) != record.Grant.WorkspaceDigest {
		return delegation.ErrDeviceChanged
	}
	return nil
}

func (d delegationEvidence) Check(ctx context.Context, record delegation.Record) error {
	if !d.permits(ctx, record) {
		return delegation.ErrForbidden
	}
	peer, _ := ctx.Value(delegationPeerKey{}).(*hub.Peer)
	if peer == nil {
		return delegation.ErrDeviceUnavailable
	}
	if err := d.validatePeer(record, peer); err != nil {
		return err
	}
	return d.store.CheckDelegationEvidence(ctx, record)
}

func (d delegationEvidence) permits(ctx context.Context, record delegation.Record) bool {
	if record.RuleOrigin != nil {
		return d.rulesEnabled
	}
	if record.WorkOrigin != nil {
		return d.allowsWork(ctx, record.Parent.ConversationID, record.Parent.PrincipalID)
	}
	return d.allowed(ctx, record.Parent.ConversationID, record.Parent.PrincipalID)
}

func (d delegationEvidence) allowsWork(ctx context.Context, conversationID, principalID string) bool {
	return d.pilot.WorkEnabled && !d.pilot.ApproveDetails && d.allowed(ctx, conversationID, principalID)
}

// CheckEvidence 复核将随下一个模型请求或结论使用的全部证据。
func (d delegationEvidence) CheckEvidence(ctx context.Context, record delegation.Record, refs []delegation.EvidenceRef) error {
	checked := make(map[string]bool, len(refs))
	for _, ref := range refs {
		detailed := ref.Kind != delegation.EvidenceStatus
		previous, exists := checked[ref.TaskID]
		if exists && (previous || !detailed) {
			continue
		}
		task, err := d.source(ctx, record, ref.TaskID, detailed)
		if err != nil {
			return err
		}
		if task.WorkspaceDigest != "" && task.ContractDigest != "" {
			if _, err := d.bind(ctx, record, task); err != nil {
				return err
			}
		}
		checked[ref.TaskID] = detailed
	}
	return d.Check(ctx, record)
}

func (d delegationEvidence) ownedTask(ctx context.Context, conversationID, handID, taskID string) (remoteexec.Task, error) {
	task, err := d.store.GetRemoteTaskContext(ctx, taskID)
	if err != nil || task.SessionID != conversationID || task.HandID != handID {
		if ctx.Err() != nil {
			return remoteexec.Task{}, ctx.Err()
		}
		return remoteexec.Task{}, delegation.ErrForbidden
	}
	return task, nil
}

func (d delegationEvidence) source(ctx context.Context, record delegation.Record, taskID string, detailed bool) (remoteexec.Task, error) {
	if !slices.Contains(record.Grant.TaskIDs, taskID) {
		return remoteexec.Task{}, delegation.ErrForbidden
	}
	if err := d.Check(ctx, record); err != nil {
		return remoteexec.Task{}, err
	}
	task, err := d.ownedTask(ctx, record.Parent.ConversationID, record.Grant.HandID, taskID)
	if err != nil {
		return remoteexec.Task{}, err
	}
	if detailed && (record.DetailMode != protocol.FaceDetailModeTransparent || task.DetailMode != protocol.FaceDetailModeTransparent || task.WorkspaceDigest == "" || task.ContractDigest == "") {
		return remoteexec.Task{}, delegation.ErrEvidenceUnavailable
	}
	return task, nil
}

func (d delegationEvidence) bind(ctx context.Context, record delegation.Record, task remoteexec.Task) (remoteexec.DeviceToolBinding, error) {
	peer, _ := ctx.Value(delegationPeerKey{}).(*hub.Peer)
	if peer == nil || task.HandPrincipalID == "" || peer.PrincipalID == "" || peer.PrincipalID != task.HandPrincipalID {
		return remoteexec.DeviceToolBinding{}, delegation.ErrDeviceChanged
	}
	binding, advertised, err := d.authority.BindDeviceTool(ctx, peer, task.Tool)
	if err != nil {
		return remoteexec.DeviceToolBinding{}, delegationDeviceError(ctx, err)
	}
	workspace, contract := binding.Digests()
	if advertised == nil || workspace != record.Grant.WorkspaceDigest || workspace != task.WorkspaceDigest || contract != task.ContractDigest {
		return remoteexec.DeviceToolBinding{}, delegation.ErrDeviceChanged
	}
	return binding, d.Check(ctx, record)
}

func (d delegationEvidence) verifyDelivery(ctx context.Context, record delegation.Record, binding remoteexec.DeviceToolBinding) error {
	if err := d.authority.RevalidateDeviceTool(ctx, binding); err != nil {
		return delegationDeviceError(ctx, err)
	}
	return d.Check(ctx, record)
}

// Status 返回持久状态摘要，新任务可经原认证连接刷新。
func (d delegationEvidence) Status(ctx context.Context, record delegation.Record, taskID string) (any, error) {
	task, err := d.source(ctx, record, taskID, false)
	if err != nil {
		return nil, err
	}
	if task.WorkspaceDigest != "" && task.ContractDigest != "" {
		binding, err := d.bind(ctx, record, task)
		if err != nil {
			return nil, err
		}
		if !task.ConfirmedTerminal() || task.Stale {
			task, err = d.tasks.Get(remoteexec.WithTaskEvidenceBinding(ctx, binding), task.SessionID, taskID)
			if err != nil {
				return nil, delegationDeviceError(ctx, err)
			}
			if err := d.verifyDelivery(ctx, record, binding); err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"status": task.Status, "confirmed_terminal": task.ConfirmedTerminal(), "stale": task.Stale, "log_bytes": task.LogBytes, "truncated": task.Truncated}, nil
}

// Result 返回有界且脱敏的结构化文本证据。
func (d delegationEvidence) Result(ctx context.Context, record delegation.Record, taskID string) (any, error) {
	task, err := d.source(ctx, record, taskID, true)
	if err != nil {
		return nil, err
	}
	binding, err := d.bind(ctx, record, task)
	if err != nil {
		return nil, err
	}
	result, err := d.tasks.Result(remoteexec.WithTaskEvidenceBinding(ctx, binding), task.SessionID, taskID)
	if err != nil {
		return nil, delegationDeviceError(ctx, err)
	}
	if err := d.verifyDelivery(ctx, record, binding); err != nil {
		return nil, err
	}
	type block struct {
		Kind      protocol.ToolResultBlockKind `json:"kind"`
		Content   string                       `json:"content"`
		Truncated bool                         `json:"truncated,omitempty"`
	}
	blocks := make([]block, 0, min(len(result.Blocks), 8))
	remaining := delegationEvidenceBytes
	for _, entry := range result.Blocks {
		if remaining == 0 || len(blocks) == 8 {
			break
		}
		content := boundedEvidenceText(entry.Content, remaining)
		blocks = append(blocks, block{Kind: entry.Kind, Content: content, Truncated: entry.Truncated || len(entry.Content) > remaining})
		remaining -= len(content)
	}
	return map[string]any{"blocks": blocks, "truncated": len(blocks) < len(result.Blocks)}, nil
}

// Log 返回授权任务的脱敏日志页。
func (d delegationEvidence) Log(ctx context.Context, record delegation.Record, taskID string, offset int64, limit int) (any, error) {
	task, err := d.source(ctx, record, taskID, true)
	if err != nil {
		return nil, err
	}
	binding, err := d.bind(ctx, record, task)
	if err != nil {
		return nil, err
	}
	page, err := d.tasks.ReadTransparentLog(remoteexec.WithTaskEvidenceBinding(ctx, binding), task.SessionID, taskID, offset, min(limit, delegationEvidenceBytes))
	if err != nil {
		return nil, delegationDeviceError(ctx, err)
	}
	if err := d.verifyDelivery(ctx, record, binding); err != nil {
		return nil, err
	}
	return map[string]any{"text": boundedEvidenceText(string(page.Data), delegationEvidenceBytes), "offset": page.Offset, "next_offset": page.NextOffset, "eof": page.EOF, "truncated": page.Truncated}, nil
}

func boundedEvidenceText(raw string, limit int) string {
	if strings.Contains(raw, "PRIVATE KEY-----") {
		return "[redacted]"
	}
	safe := security.RedactSensitiveText(strings.ToValidUTF8(raw, "\uFFFD")).Text
	if len(safe) <= limit {
		return safe
	}
	for limit > 0 && !utf8.RuneStart(safe[limit]) {
		limit--
	}
	return safe[:limit]
}

func delegationDeviceError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, remoteexec.ErrDeviceConnectionChanged), errors.Is(err, remoteexec.ErrDeviceWorkspaceChanged), errors.Is(err, remoteexec.ErrDeviceContractChanged), errors.Is(err, remoteexec.ErrHandPrincipalMismatch):
		return delegation.ErrDeviceChanged
	case errors.Is(err, remoteexec.ErrHandOffline), errors.Is(err, remoteexec.ErrDeviceInfoUnavailable):
		return delegation.ErrDeviceUnavailable
	default:
		return delegation.ErrEvidenceUnavailable
	}
}
