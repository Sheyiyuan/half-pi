package facegateway

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type runProjection struct {
	conversationID string
	summary        protocol.RemoteRunSummary
}

func (g *Gateway) conversationSummary(session store.Session, projects bool) (protocol.ConversationSummary, error) {
	count, err := g.store.GetMessageCount(session.ID)
	if err != nil {
		return protocol.ConversationSummary{}, err
	}
	summary := protocol.ConversationSummary{
		ConversationID: session.ID, Name: conversationName(session), Mode: session.Mode,
		ActiveHand: session.ActiveHand, MessageCount: count, UpdatedAt: session.UpdatedAt,
	}
	if projects {
		summary.ProjectID = session.ProjectID
	}
	return summary, nil
}

func conversationName(session store.Session) string {
	if name := strings.TrimSpace(session.Name); name != "" {
		return name
	}
	return session.ID
}

func (g *Gateway) snapshot(identity protocol.FaceIdentity, conversationID string) (protocol.ConversationSnapshot, error) {
	return g.snapshotForRequest(identity, conversationID, "", faceHistoryView{detailMode: defaultDetailMode(identity)})
}

func (g *Gateway) snapshotForRequest(identity protocol.FaceIdentity, conversationID, requestID string, view faceHistoryView) (protocol.ConversationSnapshot, error) {
	session, err := g.store.GetSession(conversationID)
	if err != nil {
		return protocol.ConversationSnapshot{}, err
	}
	if session == nil || session.GroupID != g.conversations.GroupID() {
		return protocol.ConversationSnapshot{}, fmt.Errorf("conversation %q not found", conversationID)
	}
	activeRuns, err := g.activeRuns(conversationID)
	if err != nil {
		return protocol.ConversationSnapshot{}, err
	}
	snapshot := protocol.ConversationSnapshot{
		ConversationID: conversationID, Name: conversationName(*session), Mode: session.Mode,
		ActiveHand:   session.ActiveHand,
		Messages:     []protocol.FaceMessage{},
		PendingChats: []protocol.ChatSummary{}, PendingApprovals: []protocol.ApprovalSummary{},
		ActiveRuns: activeRuns, Tasks: []protocol.TaskSummary{},
		SnapshotVersion: g.version.Load(),
	}
	if view.projects {
		snapshot.ProjectID = session.ProjectID
	}
	if view.chatUsage {
		usage, err := g.store.GetSessionUsage(conversationID)
		if err != nil {
			return protocol.ConversationSnapshot{}, err
		}
		if usage.Turns > 0 {
			snapshot.Usage = &usage
		}
	}
	if view.models {
		snapshot.ModelID, snapshot.ReasoningEffort, snapshot.ContextWindow = session.ModelID, session.ReasoningEffort, session.ContextWindow
	}
	if hasScope(identity, protocol.FaceScopeChat) {
		snapshot.PendingChats = g.chats.activeChats(conversationID)
	}
	if hasScope(identity, protocol.FaceScopeApprove) {
		pending, err := g.approvals.Pending(conversationID)
		if err != nil {
			return protocol.ConversationSnapshot{}, err
		}
		showDelegationApprovals := view.delegationApprovals && g.canCurrentFaceResolveDelegationApproval(identity)
		for _, request := range pending {
			if request.Delegation == nil || showDelegationApprovals {
				snapshot.PendingApprovals = append(snapshot.PendingApprovals, projectApprovalForDetailMode(request, view.detailMode))
			}
		}
	}
	if hasScope(identity, protocol.FaceScopeTasksRead) {
		tasks, err := g.tasks.List(conversationID)
		if err != nil {
			return protocol.ConversationSnapshot{}, err
		}
		snapshot.Tasks, snapshot.TaskHistoryTruncated = snapshotTasks(tasks, protocol.DefaultFaceTaskHistoryLimit)
		snapshot.TaskHistoryLimit = protocol.DefaultFaceTaskHistoryLimit
	}
	return g.fillSnapshotHistory(requestID, snapshot, view)
}

func projectToolHistory(record store.ToolDisplayProjection, view faceHistoryView) protocol.ToolHistoryProjection {
	details := view.detailMode == protocol.FaceDetailModeTransparent && record.DetailMode == protocol.FaceDetailModeTransparent
	args := record.Args
	projectionVersion := record.ProjectionVersion
	if !details {
		args = nil
	}
	var visible func(protocol.ToolResultBlock) bool
	if view.artifactPrincipalID != "" {
		visible = func(protocol.ToolResultBlock) bool { return true }
	}
	result := projectArtifactResult(record.Result, details, view.resultBlocks, visible)
	if args == nil && result == nil {
		projectionVersion = ""
	}
	var completedAt *time.Time
	if !record.CompletedAt.IsZero() {
		value := record.CompletedAt
		completedAt = &value
	}
	return protocol.ToolHistoryProjection{
		RequestID: record.RequestID, Ordinal: record.Ordinal, Tool: record.Tool, DetailMode: record.DetailMode,
		ArgsDigest: record.ArgsDigest, ArgsBytes: record.ArgsBytes, ArgsTruncated: record.ArgsTruncated,
		Args: args, Result: result, OutputBytes: record.OutputBytes, OutputDigest: record.OutputDigest,
		Truncated: record.Truncated, ErrorCategory: record.ErrorCategory, Success: record.Success, Complete: record.Complete,
		ProjectionVersion: projectionVersion, ScanWarnings: append([]string(nil), record.ScanWarnings...),
		CreatedAt: record.CreatedAt, CompletedAt: completedAt,
	}
}

func projectApprovalForDetailMode(request protocol.ApprovalRequest, detailMode protocol.FaceDetailMode) protocol.ApprovalRequest {
	if detailMode != protocol.FaceDetailModeTransparent {
		request.Args = nil
		request.ProjectionVersion = ""
	}
	return request
}

func projectMessage(message store.Message, showAborted bool) protocol.FaceMessage {
	content := message.Content
	if message.Role == "tool" {
		content = protocol.FaceToolHistorySummary
	}
	return protocol.FaceMessage{
		ReasoningContent: message.ReasoningContent,
		ID:               message.ID, Role: message.Role, Content: content, RequestID: message.RequestID,
		ToolID: message.ToolID, Aborted: showAborted && message.Aborted, Seq: message.Seq, CreatedAt: message.CreatedAt,
	}
}

func (g *Gateway) activeRuns(conversationID string) ([]protocol.RemoteRunSummary, error) {
	byID := make(map[string]runProjection)
	seen := make(map[string]struct{})
	for _, run := range g.authority.Registry.SnapshotsBySession(conversationID) {
		seen[run.ID] = struct{}{}
		if !protocol.IsTerminalRunStatus(run.Status) {
			byID[run.ID] = projectMemoryRun(run)
		}
	}
	records, err := g.store.ListRemoteRunsBySession(conversationID)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if _, exists := seen[record.ID]; exists || protocol.IsTerminalRunStatus(record.Status) {
			continue
		}
		projection := projectStoredRun(record)
		byID[record.ID] = projection
	}
	result := make([]protocol.RemoteRunSummary, 0, len(byID))
	for _, run := range byID {
		result = append(result, run.summary)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].RunID < result[j].RunID
		}
		return result[i].CreatedAt.Before(result[j].CreatedAt)
	})
	return result, nil
}

func (g *Gateway) lookupRun(runID string) (runProjection, bool, error) {
	if run, ok := g.authority.Registry.Snapshot(runID); ok {
		return projectMemoryRun(run), true, nil
	}
	record, err := g.store.GetRemoteRun(runID)
	if errors.Is(err, sql.ErrNoRows) {
		return runProjection{}, false, nil
	}
	if err != nil {
		return runProjection{}, false, err
	}
	return projectStoredRun(record), true, nil
}

func projectMemoryRun(run remoteexec.Run) runProjection {
	finishedAt := timePointer(run.FinishedAt)
	duration := time.Since(run.CreatedAt).Milliseconds()
	if finishedAt != nil {
		duration = finishedAt.Sub(run.CreatedAt).Milliseconds()
	}
	if duration < 0 {
		duration = 0
	}
	requestID := run.Metadata.RequestID
	if requestID == "" {
		requestID = run.ID
	}
	return runProjection{conversationID: run.SessionID, summary: protocol.RemoteRunSummary{
		RunID: run.ID, RequestID: requestID, HandID: run.HandID, Tool: run.Tool,
		Status: run.Status, DurationMs: duration, CreatedAt: run.CreatedAt, FinishedAt: finishedAt,
	}}
}

func projectStoredRun(run store.RemoteRunRecord) runProjection {
	finishedAt := timePointer(run.FinishedAt)
	requestID := run.RequestID
	if requestID == "" {
		requestID = run.ID
	}
	return runProjection{conversationID: run.SessionID, summary: protocol.RemoteRunSummary{
		RunID: run.ID, RequestID: requestID, HandID: run.HandID, Tool: run.Tool,
		Status: run.Status, DurationMs: max(run.DurationMs, 0), CreatedAt: run.CreatedAt, FinishedAt: finishedAt,
	}}
}

func snapshotTasks(tasks []remoteexec.Task, terminalLimit int) ([]protocol.TaskSummary, bool) {
	sortTasks(tasks)
	result := make([]protocol.TaskSummary, 0, len(tasks))
	terminalCount := 0
	truncated := false
	for _, task := range tasks {
		if protocol.IsTerminalTaskStatus(task.Status) {
			if terminalCount >= terminalLimit {
				truncated = true
				continue
			}
			terminalCount++
		}
		result = append(result, projectTask(task))
	}
	return result, truncated
}

func projectTask(task remoteexec.Task) protocol.TaskSummary {
	createdAt, updatedAt := task.CreatedAt, task.UpdatedAt
	if updatedAt.Before(createdAt) {
		updatedAt = createdAt
	}
	startedAt := timePointer(task.StartedAt)
	if startedAt != nil && startedAt.Before(createdAt) {
		startedAt = nil
	}
	finishedAt := timePointer(task.FinishedAt)
	if protocol.IsTerminalTaskStatus(task.Status) && finishedAt == nil {
		finished := updatedAt
		if finished.Before(createdAt) {
			finished = createdAt
		}
		finishedAt = &finished
	}
	if !protocol.IsTerminalTaskStatus(task.Status) {
		finishedAt = nil
	}
	if finishedAt != nil {
		if finishedAt.Before(createdAt) {
			*finishedAt = createdAt
		}
		if startedAt != nil && finishedAt.Before(*startedAt) {
			*finishedAt = *startedAt
		}
		if updatedAt.Before(*finishedAt) {
			updatedAt = *finishedAt
		}
	}
	errorCode := taskErrorCode(task.Status)
	return protocol.TaskSummary{
		TaskID: task.TaskID, ConversationID: task.SessionID, HandID: task.HandID,
		Tool: task.Tool, ArgsDigest: task.ArgsDigest, Status: task.Status,
		DetailMode: task.DetailMode,
		CreatedAt:  createdAt, StartedAt: startedAt, FinishedAt: finishedAt, UpdatedAt: updatedAt,
		LogBytes: max(task.LogBytes, 0), Truncated: task.Truncated, Stale: task.Stale,
		ErrorCode: errorCode, Error: taskErrorMessage(task.Status),
	}
}

func taskErrorMessage(status protocol.TaskStatus) string {
	switch status {
	case protocol.TaskFailed:
		return "task failed"
	case protocol.TaskCancelled:
		return "task cancelled"
	case protocol.TaskTimedOut:
		return "task timed out"
	case protocol.TaskLost:
		return "task state was lost"
	default:
		return ""
	}
}

func taskErrorCode(status protocol.TaskStatus) protocol.FaceErrorCode {
	switch status {
	case protocol.TaskFailed:
		return protocol.FaceErrorTaskFailed
	case protocol.TaskCancelled:
		return protocol.FaceErrorTaskCancelled
	case protocol.TaskTimedOut:
		return protocol.FaceErrorTaskTimedOut
	case protocol.TaskLost:
		return protocol.FaceErrorTaskLost
	default:
		return ""
	}
}

func sortTasks(tasks []remoteexec.Task) {
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].UpdatedAt.Equal(tasks[j].UpdatedAt) {
			return tasks[i].TaskID > tasks[j].TaskID
		}
		return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
	})
}

func timePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copy := value
	return &copy
}
