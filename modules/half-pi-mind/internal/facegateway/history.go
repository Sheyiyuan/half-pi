package facegateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	faceHistoryBudget    = 4 << 20
	snapshotMessageLimit = 50
	snapshotToolLimit    = 16
	historyPreviewBytes  = 4 << 10
	// A positive int cursor and the JSON field names fit in this allowance.
	messagePaginationBytes = len(`,"next_before_seq":9223372036854775807`)
)

var errFaceHistoryBudget = errors.New("Face history exceeds response budget")

type faceHistoryView struct {
	chatUsage           bool
	projects            bool
	detailMode          protocol.FaceDetailMode
	resultBlocks        bool
	paging              bool
	thinking            bool
	abortRetention      bool
	models              bool
	delegationApprovals bool
	artifactPrincipalID string
}

func (g *Gateway) historyView(state *connection, identity protocol.FaceIdentity) faceHistoryView {
	view := faceHistoryView{
		detailMode:          g.connectionDetailMode(state),
		resultBlocks:        g.connectionHasFeature(state, protocol.FaceFeatureToolResultBlocks),
		paging:              g.connectionHasFeature(state, protocol.FaceFeatureHistoryPaging),
		thinking:            g.connectionHasFeature(state, protocol.FaceFeatureChatThinking),
		abortRetention:      g.connectionHasFeature(state, protocol.FaceFeatureChatAbortRetention),
		models:              g.connectionHasFeature(state, protocol.FaceFeatureModels),
		chatUsage:           g.connectionHasFeature(state, protocol.FaceFeatureChatUsage),
		projects:            g.connectionHasFeature(state, protocol.FaceFeatureProjects),
		delegationApprovals: g.connectionHasFeature(state, protocol.FaceFeatureDelegationApprovals) && canResolveDelegationApproval(identity),
	}
	if identity.Profile != protocol.FaceProfileOperator {
		view.detailMode = protocol.FaceDetailModeSummary
	}
	if g.artifacts != nil && g.connectionHasFeature(state, protocol.FaceFeatureArtifacts) && hasScope(identity, protocol.FaceArtifactScope) {
		view.artifactPrincipalID = identity.ID
	}
	return view
}

func (g *Gateway) fillSnapshotHistory(requestID string, snapshot protocol.ConversationSnapshot, view faceHistoryView) (protocol.ConversationSnapshot, error) {
	if view.paging {
		snapshot.History = &protocol.ConversationHistoryWindow{}
	}
	size, err := historyJSONSize(protocol.FaceSnapshot{RequestID: requestID, Snapshot: snapshot})
	if err != nil {
		return protocol.ConversationSnapshot{}, err
	}
	if size >= faceHistoryBudget {
		for index, approval := range snapshot.PendingApprovals {
			snapshot.PendingApprovals[index] = projectApprovalForDetailMode(approval, protocol.FaceDetailModeSummary)
		}
		size, err = historyJSONSize(protocol.FaceSnapshot{RequestID: requestID, Snapshot: snapshot})
		if err != nil {
			return protocol.ConversationSnapshot{}, err
		}
		if size >= faceHistoryBudget {
			return protocol.ConversationSnapshot{}, errFaceHistoryBudget
		}
	}

	// Give messages most of the available space and limit the recent tool window independently.
	toolBudget := (faceHistoryBudget-size)/3 - len(`,"tool_history":[]`)
	tools, toolCursor, err := g.historyToolPage(snapshot.ConversationID, nil, snapshotToolLimit, toolBudget, view)
	if err != nil {
		return protocol.ConversationSnapshot{}, err
	}
	snapshot.ToolHistory = tools
	if snapshot.History != nil {
		snapshot.History.ToolNextCursor = toolCursor
	}
	size, err = historyJSONSize(protocol.FaceSnapshot{RequestID: requestID, Snapshot: snapshot})
	if err != nil {
		return protocol.ConversationSnapshot{}, err
	}
	messages, more, err := g.historyMessagePage(snapshot.ConversationID, 0, snapshotMessageLimit, faceHistoryBudget-size-messagePaginationBytes, view)
	if err != nil {
		return protocol.ConversationSnapshot{}, err
	}
	snapshot.Messages = messages
	if more && snapshot.History != nil {
		snapshot.History.NextBeforeSeq = messages[0].Seq
	}
	return snapshot, nil
}

func (g *Gateway) historyMessagePage(conversationID string, beforeSeq, limit, budget int, view faceHistoryView) ([]protocol.FaceMessage, bool, error) {
	messages := make([]protocol.FaceMessage, 0, limit)
	var projectionErr error
	more, err := g.store.VisitFaceMessagesBefore(conversationID, beforeSeq, limit, faceHistoryBudget+1, view.thinking, func(row store.Message) bool {
		message := projectMessage(row, view.abortRetention)
		size, err := historyJSONSize(message)
		if err != nil {
			projectionErr = err
			return false
		}
		if size+1 > budget {
			if len(messages) != 0 {
				return false
			}
			message.ReasoningContent = historyUTF8Prefix(message.ReasoningContent, historyPreviewBytes)
			message.Content = strings.ToValidUTF8(historyUTF8Prefix(message.Content, historyPreviewBytes), "\uFFFD") +
				"\n[Message truncated for history]"
			size, err = historyJSONSize(message)
			if err != nil || size+1 > budget {
				message.ReasoningContent = ""
				message.Content = "[Message truncated for history]"
				size, err = historyJSONSize(message)
				if err != nil || size+1 > budget {
					projectionErr = errFaceHistoryBudget
					return false
				}
			}
		}
		messages = append(messages, message)
		budget -= size + 1
		return true
	})
	if err != nil {
		return nil, false, err
	}
	if projectionErr != nil {
		return nil, false, projectionErr
	}
	slices.Reverse(messages)
	return messages, more, nil
}

func historyUTF8Prefix(content string, limit int) string {
	if len(content) <= limit {
		return content
	}
	for limit > 0 && !utf8.RuneStart(content[limit]) {
		limit--
	}
	return content[:limit]
}

func (g *Gateway) historyToolPage(conversationID string, before *store.ToolDisplayAnchor, limit, budget int, view faceHistoryView) ([]protocol.ToolHistoryProjection, string, error) {
	tools := make([]protocol.ToolHistoryProjection, 0, limit)
	var projectionErr error
	var nextCursor string
	visit := func(row store.ToolDisplayProjection) bool {
		tool := projectToolHistory(row, view)
		cursor := ""
		if view.paging {
			cursor, projectionErr = g.encodeToolHistoryCursor(conversationID, row)
			if projectionErr != nil {
				return false
			}
		}
		cursorSize := 0
		if cursor != "" {
			cursorSize = len(`,"tool_next_cursor":""`) + len(cursor)
		}
		size, err := historyJSONSize(tool)
		if err != nil {
			projectionErr = err
			return false
		}
		if size+1+cursorSize > budget {
			if len(tools) != 0 {
				return false
			}
			tool.Args, tool.Result, tool.ScanWarnings, tool.ProjectionVersion = nil, nil, nil, ""
			size, err = historyJSONSize(tool)
			if err != nil || size+1+cursorSize > budget {
				projectionErr = errFaceHistoryBudget
				return false
			}
		}
		tools = append(tools, tool)
		budget -= size + 1
		nextCursor = cursor
		return true
	}
	more, err := g.store.VisitToolDisplayBefore(conversationID, before, limit, view.detailMode == protocol.FaceDetailModeTransparent,
		view.artifactPrincipalID != "", visit)
	if err != nil {
		return nil, "", err
	}
	if projectionErr != nil {
		return nil, "", projectionErr
	}
	// 在 SQLite 释放历史查询的行之后再检查引用，避免占用同一个连接。
	for i := range tools {
		tool := &tools[i]
		if !containsArtifactResult(tool.Result) {
			continue
		}
		tool.Result = projectArtifactResult(tool.Result,
			view.detailMode == protocol.FaceDetailModeTransparent && tool.DetailMode == protocol.FaceDetailModeTransparent,
			view.resultBlocks, func(block protocol.ToolResultBlock) bool {
				ref, err := protocol.StrictDecode[protocol.ArtifactRef]([]byte(block.Content))
				if err != nil || ref.ConversationID != conversationID {
					return false
				}
				record, err := g.artifacts.Get(context.Background(), ref.ArtifactID)
				return err == nil && record.ConversationID == conversationID && record.RequestID == tool.RequestID &&
					record.PrincipalID == view.artifactPrincipalID
			})
		if tool.Args == nil && tool.Result == nil {
			tool.ProjectionVersion = ""
		}
	}
	if !more {
		nextCursor = ""
	}
	slices.Reverse(tools)
	return tools, nextCursor, nil
}

type toolHistoryCursor struct {
	ConversationID string                  `json:"conversation_id"`
	Before         store.ToolDisplayAnchor `json:"before"`
}

func (g *Gateway) encodeToolHistoryCursor(conversationID string, row store.ToolDisplayProjection) (string, error) {
	payload, err := json.Marshal(toolHistoryCursor{
		ConversationID: conversationID,
		Before:         store.ToolDisplayAnchor{CreatedAt: row.CreatedAt.UnixMilli(), Ordinal: row.Ordinal, RequestID: row.RequestID},
	})
	if err != nil {
		return "", fmt.Errorf("encode tool history cursor: %w", err)
	}
	return g.signCursor(payload), nil
}

func (g *Gateway) decodeToolHistoryCursor(encoded, conversationID string) (*store.ToolDisplayAnchor, bool) {
	payload, ok := g.verifyCursor(encoded)
	if !ok {
		return nil, false
	}
	cursor, err := protocol.StrictDecode[toolHistoryCursor](payload)
	if err != nil || cursor.ConversationID != conversationID || cursor.Before.Ordinal <= 0 || cursor.Before.RequestID == "" {
		return nil, false
	}
	return &cursor.Before, true
}

func historyJSONSize(payload any) (int, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("encode Face history: %w", err)
	}
	return len(encoded), nil
}

func (g *Gateway) sendHistoryPayload(state *connection, typ string, payload any) error {
	env, err := protocol.NewEnvelope("", typ, payload)
	if err != nil {
		return fmt.Errorf("encode Face history payload: %w", err)
	}
	if len(env.Payload) > min(faceHistoryBudget, wss.MaxPlaintextPayload) {
		return errFaceHistoryBudget
	}
	if err := protocol.ValidateFacePayload(typ, env.Payload); err != nil {
		return fmt.Errorf("validate Face history payload: %w", err)
	}
	g.enqueue(state, *env)
	return nil
}

func historyResult(meta protocol.FaceCommandMeta, data any) (protocol.FaceResult, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return protocol.FaceResult{}, fmt.Errorf("encode Face history result: %w", err)
	}
	return protocol.FaceResult{
		RequestID: meta.RequestID, ConversationID: meta.ConversationID,
		Status: protocol.FaceResultSucceeded, Data: raw,
	}, nil
}

func (g *Gateway) sendHistoryResult(state *connection, meta protocol.FaceCommandMeta, op protocol.FaceOperation, data any) error {
	payload, err := historyResult(meta, data)
	if err != nil {
		return err
	}
	if err := protocol.ValidateFaceResultData(op, payload.Data); err != nil {
		return fmt.Errorf("validate Face history result: %w", err)
	}
	return g.sendHistoryPayload(state, protocol.TypeFaceResult, payload)
}

func (g *Gateway) failHistory(state *connection, meta protocol.FaceCommandMeta, err error) {
	message := "conversation history projection failed"
	if errors.Is(err, errFaceHistoryBudget) {
		message = "conversation history exceeds the response byte budget"
	}
	g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, message)
}
