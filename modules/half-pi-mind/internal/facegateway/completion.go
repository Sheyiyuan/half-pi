package facegateway

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func (g *Gateway) handleHandSelect(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceHandSelect](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureHandSelection) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsWrite) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeHandsRead) || !g.requireConversation(state, meta) {
		return
	}
	if peer := g.hub.PeerByType(hub.PeerHand, request.HandID); peer == nil {
		g.sendError(state, meta, protocol.FaceErrorHandOffline, "Hand is not online", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationHandSelect, 0) {
		return
	}
	actor, err := g.conversations.Get(request.ConversationID)
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "conversation runtime is unavailable")
		return
	}
	if err := actor.SetActiveHand(request.HandID); err != nil {
		code := protocol.FaceErrorInternal
		if errors.Is(err, conversation.ErrBusy) {
			code = protocol.FaceErrorBusy
		}
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, code, "Hand selection failed")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationHandSelect, protocol.HandSelectResult{
		ConversationID: request.ConversationID, ActiveHand: request.HandID,
	})
}

func (g *Gateway) handleSkillList(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceSkillList](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureSkillReferences) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeSkillsUse) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) {
		return
	}
	// 草稿没有 conversation，Skill 可见性来自 Manager 的默认 SessionGroup。
	if request.ConversationID != "" && !g.requireConversation(state, meta) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationSkillList, 0) {
		return
	}
	prefix := strings.ToLower(request.Prefix)
	result := protocol.SkillListResult{Skills: []protocol.SkillSummary{}}
	for _, reference := range g.conversations.SkillReferences() {
		if prefix != "" && !strings.HasPrefix(strings.ToLower(reference.Name), prefix) {
			continue
		}
		result.Skills = append(result.Skills, protocol.SkillSummary{
			Name: reference.Name, Description: reference.Description, Revision: reference.Revision, Digest: reference.Digest,
		})
	}
	g.sendResult(state, meta, protocol.FaceOperationSkillList, result)
}

func (g *Gateway) handlePathComplete(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FacePathComplete](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeaturePathCompletion) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopePathsComplete) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeSessionsRead) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeHandsRead) {
		return
	}
	var actor *conversation.Actor
	var err error
	if request.ConversationID != "" {
		if !g.requireConversation(state, meta) {
			return
		}
		actor, err = g.conversations.Get(request.ConversationID)
		if err != nil {
			g.sendError(state, meta, protocol.FaceErrorInternal, "conversation runtime is unavailable", true)
			return
		}
		if actor.Core().ActiveHand() != request.HandID {
			g.sendError(state, meta, protocol.FaceErrorInvalidRequest, "completion Hand is not active", false)
			return
		}
	}
	if peer := g.hub.PeerByType(hub.PeerHand, request.HandID); peer == nil {
		g.sendError(state, meta, protocol.FaceErrorHandOffline, "Hand is not online", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationPathComplete, 0) {
		return
	}
	path := request.Directory
	if path == "" {
		path = "."
	}
	args, _ := json.Marshal(map[string]any{
		"tool": "list_files", "hand_id": request.HandID, "timeout_ms": 3000,
		"args": map[string]any{
			"path": path, "recursive": false, "prefix": request.Prefix, "limit": protocol.MaxFacePathCandidates,
			"structured": true, "workspace_only": true, "include_hidden": strings.HasPrefix(request.Prefix, "."),
		},
	})
	ctx, cancel := context.WithTimeout(state.ctx, handQueryTimeout)
	defer cancel()
	ctx = requestctx.WithRequestID(ctx, request.RequestID)
	ctx = requestctx.WithPrincipalID(ctx, identity.ID)
	ctx = requestctx.WithSource(ctx, "face_completion")
	ctx = requestctx.WithToolDetailMode(ctx, string(protocol.FaceDetailModeTransparent))
	ctx = requestctx.WithAuxiliary(ctx)
	var toolResult *executor.ToolResult
	if actor != nil {
		toolResult = actor.Core().ExecuteAuxiliaryTool(ctx, "use_hand", args, "Face path completion")
	} else {
		toolResult, err = g.conversations.ExecuteDraftAuxiliary(ctx, "use_hand", args, "Face draft path completion")
	}
	if err != nil || toolResult == nil || !toolResult.Success {
		code, message := protocol.FaceErrorHandOffline, "path completion is unavailable"
		if toolResult != nil {
			if failed, ok := toolResult.Data.(local.DeviceCallFailure); ok {
				message = failed.Code
				if failed.Code == "device_workspace_changed" || failed.Code == "device_contract_changed" {
					code = protocol.FaceErrorInvalidRequest
				}
			}
		}
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, code, message)
		return
	}
	candidates, ok := completionCandidates(toolResult.Blocks)
	if !ok {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "path completion result is invalid")
		return
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].IsDir != candidates[j].IsDir {
			return candidates[i].IsDir
		}
		return candidates[i].Name < candidates[j].Name
	})
	g.sendResult(state, meta, protocol.FaceOperationPathComplete, protocol.PathCompleteResult{
		HandID: request.HandID, Directory: request.Directory, Candidates: candidates,
		Truncated: resultBlockWarning(toolResult.Blocks, "file_list_truncated"),
	})
}

func completionCandidates(blocks []executor.ResultBlock) ([]protocol.PathCandidate, bool) {
	for _, block := range blocks {
		if block.Kind != executor.ResultBlockFileList {
			continue
		}
		var decoded []protocol.PathCandidate
		if err := json.Unmarshal([]byte(block.Content), &decoded); err != nil || decoded == nil {
			return nil, false
		}
		// Hand 侧的候选也必须是协议合法的相对路径，非法项直接丢弃而不是让 Face 整条断连。
		candidates := make([]protocol.PathCandidate, 0, len(decoded))
		for _, candidate := range decoded {
			if protocol.ValidFacePathName(candidate.Name) && protocol.ValidFaceRelativePath(candidate.Path) && candidate.Size >= 0 {
				candidates = append(candidates, candidate)
			}
		}
		if len(candidates) > protocol.MaxFacePathCandidates {
			return nil, false
		}
		return candidates, true
	}
	return nil, false
}

func resultBlockWarning(blocks []executor.ResultBlock, warning string) bool {
	for _, block := range blocks {
		for _, current := range block.Warnings {
			if current == warning {
				return true
			}
		}
	}
	return false
}

func (g *Gateway) handleTaskResult(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceTaskResult](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureTaskResults) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeTasksRead) || !g.requireConversation(state, meta) ||
		!g.requireTask(state, meta, request.TaskID) {
		return
	}
	if g.connectionDetailMode(state) != protocol.FaceDetailModeTransparent {
		g.sendError(state, meta, protocol.FaceErrorForbidden, "transparent detail mode is required", false)
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationTaskResult, 0) {
		return
	}
	ctx, cancel := context.WithTimeout(state.ctx, taskQueryTimeout)
	result, err := g.tasks.Result(ctx, request.ConversationID, request.TaskID)
	cancel()
	if err != nil {
		code := protocol.FaceErrorLogUnavailable
		if errors.Is(err, remoteexec.ErrHandOffline) {
			code = protocol.FaceErrorHandOffline
		} else if errors.Is(err, remoteexec.ErrTaskResultHidden) {
			code = protocol.FaceErrorForbidden
		}
		g.sendCommandFailure(state, meta, err, code, "task result is unavailable")
		return
	}
	g.sendResult(state, meta, protocol.FaceOperationTaskResult, protocol.TaskResultResult{
		TaskID: request.TaskID, Blocks: result.Blocks,
	})
}
