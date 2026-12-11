package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

// ExecuteWorkspaceToolOnHand 通过 Mind ToolRuntime 审批绑定到指定 Hand 的工作环境调用。
func ExecuteWorkspaceToolOnHand(ctx context.Context, bridge *RemoteBridge, params HandCallOptions) *executor.ToolResult {
	if params.HandID == "" {
		return &executor.ToolResult{Error: "工作环境工具需要已解析的 Hand ID"}
	}
	return executeDeviceTool(ctx, bridge, params)
}

func executeDeviceTool(ctx context.Context, bridge *RemoteBridge, params HandCallOptions) (toolResult *executor.ToolResult) {
	if bridge == nil || bridge.Authority == nil || bridge.Runs == nil || bridge.Hub == nil || bridge.PrepareRemote == nil {
		return &executor.ToolResult{Error: "远程执行系统未初始化"}
	}
	if _, reserved := params.Args[remoteexec.ArtifactTransferArgument]; reserved {
		return &executor.ToolResult{Error: "工具参数包含保留的传输字段"}
	}
	transfer := params.Tool == "publish_file" || params.Tool == "fetch_artifact"
	if transfer && (params.Background || requestctx.Auxiliary(ctx)) {
		return &executor.ToolResult{Error: params.Tool + " 只支持会话内前台执行"}
	}
	sessionID := ""
	// 辅助执行（如路径补全）不归属任何 conversation，避免投影成用户可见 run。
	if bridge.SessionID != nil && !requestctx.Auxiliary(ctx) {
		sessionID = bridge.SessionID()
	}
	step, err := delegation.DispatchStep(ctx, sessionID, params.HandID)
	if err != nil {
		return &executor.ToolResult{Error: "委派调用超出已绑定的会话、设备或步骤"}
	}
	if step.DelegationID != "" && (params.Tool != "list_files" || params.Background) {
		return &executor.ToolResult{Error: "委派调用仅支持已绑定工作区的只读文件列表"}
	}
	// 1. 确定目标 Hand
	handID := params.HandID
	var boundPeer *hub.Peer
	if params.Tool == "write_stdin" {
		if sid, _ := params.Args["session_id"].(string); sid != "" {
			owner, sessionPeer, bound, err := bridge.ResolveExecSession(sid, handID)
			if err != nil {
				return &executor.ToolResult{Error: err.Error()}
			}
			if bound {
				if handID == "" {
					handID = owner
				}
				boundPeer = sessionPeer
			}
		}
	}
	if handID == "" && bridge.ActiveHand != nil {
		handID = bridge.ActiveHand()
	}
	if handID == "" {
		return &executor.ToolResult{Error: "未指定 Hand 且没有默认 Hand。请用 hand(action=select) 设置，或用 hand(action=list) 查看可用设备。"}
	}

	peer := bridge.Hub.PeerByType(hub.PeerHand, handID)
	if peer == nil || peer.Type != hub.PeerHand {
		if boundPeer != nil {
			bridge.InvalidateExecSessionsForPeer(boundPeer)
		}
		return deviceCallFailure(remoteexec.ErrHandOffline)
	}
	if boundPeer != nil && peer != boundPeer {
		bridge.InvalidateExecSessionsForPeer(boundPeer)
		return &executor.ToolResult{Error: fmt.Sprintf("exec session 所属 Hand %q 连接已变化，已拒绝发送输入", handID)}
	}
	if step.DelegationID != "" && (peer.Info == nil || corelifecycle.HashString(peer.Info.WorkDir) != step.WorkspaceDigest) {
		return deviceCallFailure(remoteexec.ErrDeviceWorkspaceChanged)
	}

	binding, advertised, err := bridge.Authority.BindDeviceTool(ctx, peer, params.Tool)
	if err != nil {
		return deviceCallFailure(err)
	}
	if params.Tool == "exec_command" && advertised == nil {
		if name, translated, legacy, mapErr := bindLegacyCommand(ctx, bridge.Authority, peer, params.Args); mapErr != nil {
			return &executor.ToolResult{Error: mapErr.Error()}
		} else if legacy != nil {
			params.Tool, binding, advertised = name, translated, legacy
			delete(params.Args, "shell")
		}
	}

	// 2. 生成完整执行摘要，再进入 conversation 级审批。
	runID := protocol.MustNewMsgID()
	defer func() {
		if toolResult == nil {
			return
		}
		fact := executor.CompactFact{Kind: "remote", HandID: handID, RunID: runID, Tool: params.Tool}
		if params.Background {
			fact.TaskID = runID
		}
		if run, ok := bridge.Runs.Snapshot(runID); ok {
			fact.Status = string(run.Status)
		}
		toolResult.CompactFacts = append(toolResult.CompactFacts, fact)
	}()
	cleanArgs, _ := json.Marshal(params.Args)
	tty := tools.IsTTYCommand(params.Tool, cleanArgs)
	if params.Background && tty {
		return &executor.ToolResult{Error: tools.DurableTTYError}
	}
	timeoutMs := params.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 30000
		if params.Tool == "exec_command" || params.Tool == "write_stdin" {
			// 最大 yield 为 30 秒，额外留出 RPC 往返和终态提交时间。
			timeoutMs += 3000
		}
	}
	if transfer {
		const maxTransferTimeoutMS = 300_000
		if params.TimeoutMs <= 0 {
			timeoutMs = maxTransferTimeoutMS
		}
		timeoutMs = min(timeoutMs, maxTransferTimeoutMS)
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond
	rpc := protocol.RPC{RunID: runID, Tool: params.Tool, Args: params.Args}
	if params.Background {
		if bridge.Tasks == nil {
			return &executor.ToolResult{Error: "后台任务系统未初始化"}
		}
		if params.TaskTimeoutMs <= 0 || params.TaskTimeoutMs > protocol.MaxTaskRuntimeMS {
			return &executor.ToolResult{Error: fmt.Sprintf("task_timeout_ms 必须在 1 到 %d 之间", protocol.MaxTaskRuntimeMS)}
		}
		if sessionID == "" {
			return &executor.ToolResult{Error: "后台任务需要有效会话"}
		}
		rpc.Background = &protocol.RPCBackgroundOptions{TaskID: runID, MaxRuntimeMS: params.TaskTimeoutMs}
	}
	if advertised == nil && (requestctx.Auxiliary(ctx) || step.DelegationID != "") {
		return deviceCallFailure(remoteexec.ErrDeviceContractChanged)
	}
	if params.Tool == "read_file" && params.Args["workspace_instructions"] == true {
		if advertised == nil {
			return deviceCallFailure(remoteexec.ErrDeviceContractChanged)
		}
		props, _ := advertised.Parameters["properties"].(map[string]any)
		if _, supported := props["workspace_instructions"]; !supported {
			return deviceCallFailure(remoteexec.ErrDeviceContractChanged)
		}
	}
	definition, knownContract, err := remoteToolDefinition(bridge, params.Tool, advertised)
	if err != nil {
		return deviceCallFailure(err)
	}
	if transfer && (advertised == nil || !knownContract) {
		return deviceCallFailure(remoteexec.ErrDeviceContractChanged)
	}
	// 远程观测与 Mind 本机隔离，即使 Hand ID 恰好是 local。
	fileNode := handID
	if handID == "local" {
		fileNode = "hand:local"
	}
	write := params.Tool == "edit_file" || params.Tool == "write_file"
	if write && (bridge.FileGuard == nil || !knownContract) {
		return &executor.ToolResult{Error: "目标 Hand 的文件写入守卫不可用"}
	}
	var recordObservation func(string, string, executor.FileObservation)
	if bridge.FileGuard != nil && (write || params.Tool == "read_file" && !requestctx.Auxiliary(ctx)) {
		recordObservation = bridge.FileGuard.FileObservationRecorder()
		cleanArgs, err = bridge.FileGuard.PrepareFileWriteGuard(fileNode, params.Tool, cleanArgs)
		if err != nil {
			return &executor.ToolResult{Error: err.Error()}
		}
	}
	// 先完成远程结果生命周期，再提取有效观测；所有返回路径都剥离内部块。
	defer func() {
		if toolResult == nil {
			return
		}
		var observations []executor.FileObservation
		toolResult.Blocks, observations = executor.StripInternalBlocks(toolResult.Blocks)
		if recordObservation != nil && toolResult.Success && len(observations) == 1 && !params.Background {
			path, _ := params.Args["path"].(string)
			recordObservation(fileNode, path, observations[0])
		}
	}()
	sandboxEscalate, _ := tools.IsSandboxEscalateCommand(params.Tool, cleanArgs)
	secretRefs, secretErr := tools.ExtractExecSecretRefs(params.Tool, cleanArgs)
	if secretErr != nil {
		return &executor.ToolResult{Error: secretErr.Error()}
	}
	var secretForceApproval bool
	if len(secretRefs) > 0 {
		if bridge.Vault == nil {
			return &executor.ToolResult{Error: "密钥保险箱不可用"}
		}
		for _, ref := range secretRefs {
			meta, err := bridge.Vault.GetMeta(ref.SecretName)
			if err != nil {
				return &executor.ToolResult{Error: fmt.Sprintf("校验密钥 %q 失败: %v", ref.SecretName, err)}
			}
			if meta.Kind != ref.Kind {
				return &executor.ToolResult{Error: fmt.Sprintf("密钥 %q 类型为 %q，不能作为 %q 注入", ref.SecretName, meta.Kind, ref.Kind)}
			}
			if !meta.AllowsHand(handID) {
				return &executor.ToolResult{Error: fmt.Sprintf("密钥 %q 不允许在 Hand %q 上使用", ref.SecretName, handID)}
			}
			if meta.RequireConfirm {
				secretForceApproval = true
			}
		}
	}
	handSandboxed := handHasActiveSandbox(peer.Info)
	ttyForceApproval := tty && !handSandboxed
	forceApproval := sandboxEscalate || ttyForceApproval || secretForceApproval || remoteNeedsConfirmation(params.Confirm, params.Background, knownContract)
	if requestctx.Auxiliary(ctx) && forceApproval {
		return deviceCallFailure(remoteexec.ErrDeviceContractChanged)
	}
	var digest string
	var confirmation approval.CheckResult
	meta, ok := executor.LifecycleMetaFromContext(ctx)
	if ok {
		meta = meta.ChildMeta(corelifecycle.SourceMind).WithNode("mind")
	} else {
		meta = corelifecycle.NewMeta(corelifecycle.SourceMind).WithNode("mind")
	}
	purpose := params.Purpose
	if purpose == "" {
		purpose = "remote execution via Hand"
	}
	purpose, purposeIncomplete := executor.ProjectPurpose(purpose, executor.MaxInvocationPurposeBytes)
	var background *executor.BackgroundContract
	if params.Background {
		background = &executor.BackgroundContract{TaskTimeout: time.Duration(params.TaskTimeoutMs) * time.Millisecond}
	}
	prepareCtx := requestctx.WithTargetHandSandboxed(ctx, handSandboxed)
	remotePrepared, terminal := bridge.PrepareRemote(prepareCtx, executor.Invocation{
		Meta: meta, Tool: params.Tool, Args: cleanArgs, TargetNode: handID, RunID: runID,
		Timeout: timeout, Background: background, ForceUserApproval: forceApproval,
		Purpose: purpose, PurposeIncomplete: purposeIncomplete,
	}, definition, func(frozen executor.FrozenInvocation) (string, error) {
		var frozenArgs map[string]any
		decoder := json.NewDecoder(bytes.NewReader(frozen.Args))
		decoder.UseNumber()
		if err := decoder.Decode(&frozenArgs); err != nil {
			return "", err
		}
		if step.DelegationID != "" && frozenArgs["workspace_only"] != true {
			return "", delegation.ErrForbidden
		}
		if _, reserved := frozenArgs[remoteexec.ArtifactTransferArgument]; reserved {
			return "", fmt.Errorf("工具参数包含保留的传输字段")
		}
		rpc.Args = frozenArgs
		return protocol.RPCApprovalDigest(rpc, handID)
	})
	var redactorMu sync.RWMutex
	var secretRedactor *security.SecretRedactor
	var approvalExpired bool
	if remotePrepared == nil {
		confirmation.Blocked, confirmation.Reason = true, terminal.Output
		approvalExpired = terminal.ErrorCode == "approval_expired"
	} else {
		authorization := remotePrepared.Authorization()
		confirmation.Blocked, confirmation.Reason = !authorization.Allowed, authorization.Reason
		approvalExpired = authorization.ReasonCode == "approval_expired"
		confirmation.Resolution = approval.Resolution{
			ApprovalID: authorization.ApprovalID,
			Decision:   protocol.FaceApprovalDecision(authorization.ApprovalDecision),
			Actor:      approval.Actor{ID: authorization.ApprovalActorID, Source: authorization.ApprovalActorSource},
		}
		digest = remotePrepared.Frozen().ApprovalDigest
		unbindProgress := bridge.Authority.BindProgressPolicy(runID, func(observation remoteexec.ProgressObservation) bool {
			redactorMu.RLock()
			r := secretRedactor
			redactorMu.RUnlock()
			if r != nil {
				observation.Progress.Data = r.RedactString(observation.Progress.Data)
			}
			progress := executor.Progress{
				Kind: string(observation.Progress.Kind), Data: observation.Progress.Data,
			}
			if !remotePrepared.ObserveProgress(context.Background(), progress) {
				return false
			}
			executor.ReportProgress(ctx, progress)
			return true
		})
		defer unbindProgress()
		defer func() { toolResult = completeRemoteLifecycle(context.WithoutCancel(ctx), remotePrepared, toolResult) }()
	}
	blocked, reason := confirmation.Blocked, confirmation.Reason
	if digest == "" {
		digest, _ = protocol.RPCApprovalDigest(rpc, handID)
	}
	if blocked && requestctx.Auxiliary(ctx) {
		return &executor.ToolResult{Error: reason}
	}
	if !blocked {
		if err := bridge.Authority.RevalidateDeviceTool(ctx, binding); err != nil {
			return deviceCallFailure(err)
		}
		if !remotePrepared.CatalogCurrent() {
			return deviceCallFailure(remoteexec.ErrDeviceContractChanged)
		}
	} else if bridge.Hub.PeerByType(hub.PeerHand, handID) != peer {
		return deviceCallFailure(remoteexec.ErrDeviceConnectionChanged)
	}
	now := time.Now()
	deadline := now.Add(timeout + cancelAckTimeout)
	if requestctx.Auxiliary(ctx) {
		if end, hasDeadline := ctx.Deadline(); hasDeadline && end.Before(deadline) {
			deadline = end
		}
		if !deadline.After(now) {
			return &executor.ToolResult{Error: context.DeadlineExceeded.Error()}
		}
	}
	rpc.DeadlineAt = deadline.UnixMilli()

	// 3. 创建 run 并发送 RPC
	mode := ""
	if bridge.Mode != nil {
		mode = bridge.Mode()
	}
	approvalSource := "mind"
	approvalActor := ""
	if confirmation.Resolution.Decision != "" {
		approvalSource = confirmation.Resolution.Actor.Source
		approvalActor = confirmation.Resolution.Actor.ID
	}
	detailMode := protocol.FaceDetailMode(requestctx.ToolDetailMode(ctx))
	if detailMode != protocol.FaceDetailModeTransparent && detailMode != protocol.FaceDetailModeSummary {
		detailMode = protocol.FaceDetailModeSummary
	}
	metadata := remoteexec.AuditMetadata{
		RequestID: requestctx.RequestID(ctx), ArgsDigest: digest,
		ApprovalSource: approvalSource, ApprovalMode: mode, ApprovalReason: reason,
		DetailMode: detailMode, DelegationStep: step,
	}
	if remotePrepared != nil {
		frozen := remotePrepared.Frozen()
		metadata.TraceID, metadata.SpanID, metadata.ParentSpanID = frozen.Meta.TraceID, frozen.Meta.SpanID, frozen.Meta.ParentSpanID
		metadata.GroupID, metadata.PrincipalID = frozen.Meta.GroupID, frozen.Meta.PrincipalID
		metadata.Source, metadata.NodeID = frozen.Meta.Source, frozen.Meta.NodeID
	}
	var createErr error
	if params.Background && !blocked {
		task := remoteexec.Task{
			HandPrincipalID: peer.PrincipalID,
			DetailMode:      detailMode,
		}
		if advertised != nil && knownContract {
			task.WorkspaceDigest, task.ContractDigest = binding.Digests()
		}
		createErr = bridge.Runs.CreateTaskForPeer(runID, sessionID, handID, peer.SessionID(), params.Tool, metadata, task)
	} else {
		createErr = bridge.Runs.CreateForPeer(runID, sessionID, handID, peer.SessionID(), params.Tool, metadata)
	}
	if createErr != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("创建远程执行记录失败: %v", createErr)}
	}
	if blocked {
		rejectCode := protocol.RejectCheckFailed
		if approvalExpired {
			rejectCode = protocol.RejectApprovalExpired
		}
		if err := bridge.Runs.RejectLocal(runID, rejectCode, reason); err != nil {
			return remoteRunFailure(bridge, runID, fmt.Sprintf("记录本地拒绝失败: %v", err))
		}
		view, _ := RemoteRunSnapshot(bridge, runID)
		output := fmt.Sprintf("[run=%s hand=%s status=%s] 操作被拒绝: %s", runID, handID, view.Status, reason)
		if approvalExpired {
			output = fmt.Sprintf("[run=%s hand=%s status=%s] 审批已超时过期 (approval_expired)", runID, handID, view.Status)
		}
		return &executor.ToolResult{
			Success:        true,
			Output:         output,
			Data:           view,
			ProgressDigest: remoteRunProgressDigest(view, nil),
		}
	}
	approval := &protocol.Approval{
		Approved: true, Source: approvalSource, Mode: mode, Approver: approvalActor,
		Reason: reason, OneShot: true,
		ArgsDigest: digest, ApprovedAt: now.UnixMilli(), ExpiresAt: deadline.UnixMilli(),
	}
	rpc.Approval = approval
	if err := bridge.Runs.Transition(runID, protocol.RunApproved); err != nil {
		if params.Background {
			return failBackgroundStart(bridge, runID, sessionID, "审批状态更新失败: "+err.Error())
		}
		return remoteRunFailure(bridge, runID, fmt.Sprintf("审批状态更新失败: %v", err))
	}
	done, release, _ := bridge.Runs.Wait(runID)
	defer release()

	operationCtx, stopOperation := context.WithTimeout(ctx, timeout)
	defer stopOperation()
	if transfer {
		revoke, err := bridge.Authority.PrepareArtifactTransfer(operationCtx, peer, &rpc)
		if err != nil {
			const reason = "准备文件传输失败"
			if rejectErr := bridge.Runs.RejectLocal(runID, protocol.RejectInvalidRequest, reason); rejectErr != nil {
				return remoteRunFailure(bridge, runID, fmt.Sprintf("记录文件传输准备失败: %v", rejectErr))
			}
			return &executor.ToolResult{Error: reason + ": " + err.Error()}
		}
		defer revoke()
	}

	if len(secretRefs) > 0 {
		if bridge.Vault == nil {
			const reason = "密钥保险箱不可用"
			if rejectErr := bridge.Runs.RejectLocal(runID, protocol.RejectCheckFailed, reason); rejectErr != nil {
				return remoteRunFailure(bridge, runID, fmt.Sprintf("记录保险箱不可用失败: %v", rejectErr))
			}
			return &executor.ToolResult{Error: reason}
		}
		resolved := make([]vault.ResolvedSecret, 0, len(secretRefs))
		defer func() {
			for i := range resolved {
				resolved[i].Zero()
			}
			for i := range rpc.TransientSecrets {
				security.ZeroBytes(rpc.TransientSecrets[i].Value)
				rpc.TransientSecrets[i].Value = nil
			}
		}()
		redactionList := make([]security.RedactionSecret, 0, len(secretRefs))
		for _, ref := range secretRefs {
			sec, resolveErr := bridge.Vault.ResolveForHand(ref.SecretName, handID)
			if resolveErr != nil {
				if rejectErr := bridge.Runs.RejectLocal(runID, protocol.RejectCheckFailed, resolveErr.Error()); rejectErr != nil {
					return remoteRunFailure(bridge, runID, fmt.Sprintf("记录密钥解析失败: %v", rejectErr))
				}
				return &executor.ToolResult{Error: fmt.Sprintf("解析密钥 %q 失败: %v", ref.SecretName, resolveErr)}
			}
			resolved = append(resolved, sec)
			if sec.Meta.Kind != ref.Kind {
				msg := fmt.Sprintf("密钥 %q 类型为 %q，不能作为 %q 注入", ref.SecretName, sec.Meta.Kind, ref.Kind)
				if rejectErr := bridge.Runs.RejectLocal(runID, protocol.RejectCheckFailed, msg); rejectErr != nil {
					return remoteRunFailure(bridge, runID, fmt.Sprintf("记录密钥类型不匹配失败: %v", rejectErr))
				}
				return &executor.ToolResult{Error: msg}
			}
			rpc.TransientSecrets = append(rpc.TransientSecrets, protocol.TransientSecret{
				EnvName:    ref.EnvName,
				SecretName: ref.SecretName,
				Kind:       ref.Kind,
				Value:      sec.Value,
			})
			redactionList = append(redactionList, security.RedactionSecret{
				Name:  ref.SecretName,
				Value: sec.Value,
			})
		}
		redactorMu.Lock()
		secretRedactor = security.NewSecretRedactor(redactionList)
		redactorMu.Unlock()
	}

	rpcEnv, err := protocol.NewEnvelope("", protocol.TypeRPC, rpc)
	if err != nil {
		if rejectErr := bridge.Runs.RejectLocal(runID, protocol.RejectInvalidRequest, err.Error()); rejectErr != nil {
			return remoteRunFailure(bridge, runID, fmt.Sprintf("记录无效 RPC 失败: %v", rejectErr))
		}
		if params.Background {
			return failBackgroundStart(bridge, runID, sessionID, "创建后台 RPC 失败: "+err.Error())
		}
		return remoteRunResult(bridge, runID, handID, timeout)
	}

	if err := bridge.Runs.Transition(runID, protocol.RunSent); err != nil {
		if errors.Is(err, delegation.ErrStateChanged) || errors.Is(err, delegation.ErrForbidden) {
			err = errors.Join(err, bridge.Runs.RejectLocal(runID, protocol.RejectCheckFailed, "委派已停止派发"))
		}
		if params.Background {
			return failBackgroundStart(bridge, runID, sessionID, "发送状态更新失败: "+err.Error())
		}
		return remoteRunFailure(bridge, runID, fmt.Sprintf("发送状态更新失败: %v", err))
	}
	if err := bridge.Hub.SendPeerContext(operationCtx, peer, *rpcEnv); err != nil {
		if transitionErr := bridge.Runs.Transition(runID, protocol.RunLost); transitionErr != nil {
			return remoteRunFailure(bridge, runID, fmt.Sprintf("记录 RPC 发送失败: %v", transitionErr))
		}
		if params.Background {
			if ctx.Err() != nil {
				return cancelBackgroundStart(bridge, runID, sessionID)
			}
			return backgroundStartFailure(bridge, runID, sessionID, "后台任务发送状态未知: "+err.Error())
		}
		return remoteRunResult(bridge, runID, handID, timeout)
	}
	if !requestctx.Auxiliary(ctx) {
		notifyRunStarted(ctx, runID)
	}

	// 5. 等待终态；后台启动通过 task 协议对账，不使用前台 rpc_cancel。
	select {
	case <-done:
	case <-operationCtx.Done():
		if requestctx.Auxiliary(ctx) {
			// 只读辅助 RPC 自带 Hand deadline，不等待取消往返。
			_ = bridge.Runs.MarkTimedOut(runID)
			return &executor.ToolResult{Error: operationCtx.Err().Error()}
		}
		if params.Background {
			if ctx.Err() != nil {
				return cancelBackgroundStart(bridge, runID, sessionID)
			}
			_ = bridge.Runs.MarkTimedOut(runID)
			return reconcileBackgroundStart(bridge, runID, sessionID, "后台任务启动确认超时")
		}
		reason := "timeout"
		if ctx.Err() != nil {
			reason = "user"
		}
		requestRemoteCancel(bridge, runID, reason)
	}
	result := remoteRunResult(bridge, runID, handID, timeout)
	redactorMu.RLock()
	r := secretRedactor
	redactorMu.RUnlock()
	if r != nil && result != nil {
		result.Output = r.RedactString(result.Output)
		result.Error = r.RedactString(result.Error)
		for i := range result.Blocks {
			result.Blocks[i].Content = r.RedactString(result.Blocks[i].Content)
			result.Blocks[i].Title = r.RedactString(result.Blocks[i].Title)
		}
	}
	if !params.Background {
		switch params.Tool {
		case "exec_command":
			if result.Success {
				if sid := extractRunningExecSessionID(result.Output); sid != "" {
					bridge.RecordExecSessionForPeer(sid, peer)
				}
			}
		case "write_stdin":
			if sid, _ := params.Args["session_id"].(string); sid != "" {
				if !result.Success && bridge.Hub.PeerByType(hub.PeerHand, handID) != peer {
					bridge.InvalidateExecSessionsForPeer(peer)
				} else if !result.Success || !strings.Contains(result.Output, "running=true") {
					bridge.ForgetExecSession(sid)
				}
			}
		}
	}
	if params.Background {
		run, ok := bridge.Runs.Snapshot(runID)
		if !ok || run.Result == nil || !result.Success {
			if ok && run.HandRejectedBeforeAdmission() {
				return failBackgroundStart(bridge, runID, sessionID, result.Error)
			}
			return backgroundStartFailure(bridge, runID, sessionID, result.Error)
		}
		task, err := bridge.Tasks.ApplyStartResult(runID, sessionID, *run.Result)
		if err != nil {
			return &executor.ToolResult{Error: fmt.Sprintf("保存后台任务快照失败: %v", err)}
		}
		if task.Stale {
			return reconcileBackgroundStart(bridge, runID, sessionID, "后台任务已进入终态，正在补全快照")
		}
		return taskToolResult(task)
	}
	return result
}

// DeviceCallFailure 是未派发设备调用的稳定结果，可供辅助入口映射错误。
type DeviceCallFailure struct {
	Code string
}

func deviceCallFailure(err error) *executor.ToolResult {
	code := "device_info_unavailable"
	switch {
	case errors.Is(err, remoteexec.ErrHandOffline):
		code = "device_offline"
	case errors.Is(err, remoteexec.ErrDeviceConnectionChanged):
		code = remoteexec.ErrDeviceConnectionChanged.Error()
	case errors.Is(err, remoteexec.ErrDeviceWorkspaceChanged):
		code = remoteexec.ErrDeviceWorkspaceChanged.Error()
	case errors.Is(err, remoteexec.ErrDeviceContractChanged):
		code = remoteexec.ErrDeviceContractChanged.Error()
	}
	return &executor.ToolResult{Error: code, Data: DeviceCallFailure{Code: code}}
}

func backgroundStartFailure(bridge *RemoteBridge, taskID, sessionID, message string) *executor.ToolResult {
	message = "后台任务状态待对账: " + message
	task, err := bridge.Tasks.MarkStartStale(taskID, sessionID, message)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("%s; 保存 stale 任务快照失败: %v", message, err)}
	}
	result := taskToolResult(task)
	result.Success = false
	result.Error = message
	return result
}

func failBackgroundStart(bridge *RemoteBridge, taskID, sessionID, message string) *executor.ToolResult {
	task, err := bridge.Tasks.FailStart(taskID, sessionID, message)
	if err != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("%s; 保存后台任务终态失败: %v", message, err)}
	}
	result := taskToolResult(task)
	result.Success = false
	result.Error = message
	return result
}

func reconcileBackgroundStart(bridge *RemoteBridge, taskID, sessionID, message string) *executor.ToolResult {
	queryCtx, cancel := context.WithTimeout(context.Background(), taskQueryTimeout)
	defer cancel()
	task, err := bridge.Tasks.Get(queryCtx, sessionID, taskID)
	if err == nil {
		return taskToolResult(task)
	}
	return backgroundStartFailure(bridge, taskID, sessionID, fmt.Sprintf("%s: %v", message, err))
}

func cancelBackgroundStart(bridge *RemoteBridge, taskID, sessionID string) *executor.ToolResult {
	cancelCtx, cancel := context.WithTimeout(context.Background(), taskQueryTimeout)
	result, cancelErr := bridge.Tasks.Cancel(cancelCtx, sessionID, taskID, "user")
	cancel()
	_ = bridge.Runs.MarkLost(taskID, "background start cancelled by caller")
	if cancelErr != nil {
		return &executor.ToolResult{Error: fmt.Sprintf("后台任务启动已取消，但无法确认任务已停止: %v", cancelErr)}
	}
	if result.Status != protocol.TaskCancelCancelled {
		return &executor.ToolResult{Error: fmt.Sprintf("后台任务启动等待已取消，但任务未被取消: %s", result.Status), Data: result}
	}
	return &executor.ToolResult{Error: "后台任务启动已取消，Hand 已确认取消"}
}

func remoteNeedsConfirmation(requested, background, knownLocally bool) bool {
	return requested || background || !knownLocally
}

func handHasActiveSandbox(info *protocol.HandInfo) bool {
	if info == nil || info.Sandbox == nil || !info.Sandbox.Available {
		return false
	}
	return info.Sandbox.Mode == "workspace-write" || info.Sandbox.Mode == "read-only"
}

func completeRemoteLifecycle(ctx context.Context, prepared *executor.PreparedExternal, toolResult *executor.ToolResult) *executor.ToolResult {
	if prepared == nil {
		return toolResult
	}
	if toolResult == nil {
		toolResult = &executor.ToolResult{Error: "remote execution returned no result"}
	}
	output := toolResult.Output
	outcome := executor.ExecutionSucceeded
	errorCode := ""
	if !toolResult.Success {
		outcome = executor.ExecutionFailed
		errorCode = "remote_failed"
		if toolResult.Error != "" {
			output = toolResult.Error
		}
	}
	completed := prepared.Complete(ctx, executor.Result{
		ExecutionOutcome: outcome, DeliveryOutcome: corelifecycle.OutcomeSucceeded,
		Output: output, Data: toolResult.Data, Blocks: append([]executor.ResultBlock(nil), toolResult.Blocks...), ErrorCode: errorCode,
		ProgressDigest: toolResult.ProgressDigest,
	})
	result := &executor.ToolResult{Data: completed.Data, Blocks: append([]executor.ResultBlock(nil), completed.Blocks...), ProgressDigest: completed.ProgressDigest}
	if completed.ExecutionOutcome == executor.ExecutionSucceeded && completed.DeliveryOutcome == corelifecycle.OutcomeSucceeded {
		result.Success, result.Output = true, completed.Output
		return result
	}
	result.Error = completed.Output
	if result.Error == "" {
		result.Error = completed.ErrorCode
	}
	return result
}

func remoteRunFailure(bridge *RemoteBridge, runID, message string) *executor.ToolResult {
	bridge.Runs.FailClosed(runID, message)
	view, err := RemoteRunSnapshot(bridge, runID)
	if err != nil {
		return &executor.ToolResult{Error: message}
	}
	return &executor.ToolResult{
		Error: fmt.Sprintf("[run=%s status=%s] %s", runID, view.Status, message), Data: view,
		ProgressDigest: remoteRunProgressDigest(view, nil),
	}
}

const cancelAckTimeout = 3 * time.Second

func requestRemoteCancel(bridge *RemoteBridge, runID, reason string) {
	if bridge == nil || bridge.Authority == nil || bridge.SessionID == nil {
		return
	}
	_, _ = bridge.Authority.CancelRun(context.Background(), bridge.SessionID(), runID, reason)
}

func remoteRunResult(bridge *RemoteBridge, runID, handID string, timeout time.Duration) (outcome *executor.ToolResult) {
	run, ok := bridge.Runs.Snapshot(runID)
	if !ok {
		const reason = "远程执行记录不存在"
		return &executor.ToolResult{Error: fmt.Sprintf("远程执行记录 %q 不存在", runID), ProgressDigest: corelifecycle.HashString(reason)}
	}
	view := remoteRunView(run)
	progressDigest := remoteRunProgressDigest(view, run.Result)
	defer func() {
		if outcome != nil {
			outcome.ProgressDigest = progressDigest
		}
	}()
	switch run.Status {
	case protocol.RunSucceeded, protocol.RunFailed:
		if run.Result == nil {
			return &executor.ToolResult{Error: fmt.Sprintf("[run=%s hand=%s status=%s] 远程执行缺少最终结果", runID, handID, run.Status), Data: view}
		}
		result := run.Result
		toolResult := &executor.ToolResult{
			Success: result.Success,
			Output: fmt.Sprintf("[run=%s hand=%s status=%s duration_ms=%d truncated=%t]\n%s",
				runID, handID, run.Status, view.DurationMs, view.Truncated, result.Output),
			Error:  result.Error,
			Data:   view,
			Blocks: executorResultBlocks(result.Blocks),
		}
		if toolResult.Error != "" {
			toolResult.Error = fmt.Sprintf("[run=%s hand=%s status=%s] %s", runID, handID, run.Status, toolResult.Error)
		}
		return toolResult
	case protocol.RunRejected:
		if run.RejectedByHand() {
			message := "Hand 返回错误"
			if run.HandRejectedBeforeAdmission() {
				message = "Hand 拒绝执行"
			}
			return &executor.ToolResult{Error: fmt.Sprintf("[run=%s hand=%s status=%s] %s (%s): %s", runID, handID, run.Status, message, run.Rejection.Code, run.Rejection.Reason), Data: view}
		}
		if run.Error != "" {
			return &executor.ToolResult{Error: fmt.Sprintf("[run=%s hand=%s status=%s] %s", runID, handID, run.Status, run.Error), Data: view}
		}
	case protocol.RunCancelled:
		return &executor.ToolResult{Error: fmt.Sprintf("[run=%s hand=%s status=%s] 操作已取消", runID, handID, run.Status), Data: view}
	case protocol.RunTimedOut:
		return &executor.ToolResult{Error: fmt.Sprintf("[run=%s hand=%s status=%s] 执行超时 (%v)", runID, handID, run.Status, timeout), Data: view}
	case protocol.RunLost:
		return &executor.ToolResult{Error: fmt.Sprintf("[run=%s hand=%s status=%s] 连接中断，执行状态未知", runID, handID, run.Status), Data: view}
	}
	return &executor.ToolResult{Error: fmt.Sprintf("[%s] 远程执行未进入终态: %s", handID, run.Status), Data: view}
}

func remoteRunProgressDigest(view RemoteRunView, result *protocol.RPCResult) string {
	state := struct {
		HandID     string
		Status     protocol.RunStatus
		RejectCode protocol.RejectCode
		Output     string
		Error      string
		Truncated  bool
		Progress   string
		HasResult  bool
		Blocks     []protocol.ToolResultBlock
	}{
		HandID: view.HandID, Status: view.Status, RejectCode: view.RejectCode,
		Output: view.Output, Error: view.Error, Truncated: view.Truncated, HasResult: result != nil,
	}
	if result != nil {
		state.Blocks = result.Blocks
		state.Progress = result.ProgressDigest
		if state.Progress != "" {
			state.Output, state.Error = "", ""
		} else if view.Tool == "write_stdin" {
			// 旧版 Hand 仅返回展示头，兼容它们的轮询结果。
			state.Output, state.Error = stableStdinOutput(state.Output), stableStdinOutput(state.Error)
		}
	}
	encoded, _ := json.Marshal(state)
	return corelifecycle.HashDigest(encoded)
}

func stableStdinOutput(output string) string {
	header, body, ok := strings.Cut(output, "\n")
	if !ok || !strings.HasSuffix(header, "]") ||
		(!strings.HasPrefix(header, "[session_id=") && !strings.HasPrefix(header, "[running=false exit_code=")) {
		return output
	}
	before, after, ok := strings.Cut(header, " duration_ms=")
	if !ok {
		return output
	}
	duration, truncated, ok := strings.Cut(after, " truncated=")
	if _, err := strconv.ParseUint(duration, 10, 64); !ok || err != nil || (truncated != "false]" && truncated != "true]") {
		return output
	}
	return before + " truncated=" + truncated + "\n" + body
}

func executorResultBlocks(blocks []protocol.ToolResultBlock) []executor.ResultBlock {
	if blocks == nil {
		return nil
	}
	result := make([]executor.ResultBlock, 0, len(blocks))
	for _, block := range blocks {
		result = append(result, executor.ResultBlock{
			Kind: executor.ResultBlockKind(block.Kind), Title: block.Title, Content: block.Content,
			Truncated: block.Truncated, Warnings: append([]string(nil), block.Warnings...),
		})
	}
	return result
}
