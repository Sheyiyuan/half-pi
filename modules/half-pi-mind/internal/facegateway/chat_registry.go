package facegateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/agentcore"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	chatRequestRetention = 10 * time.Minute
	maxTerminalRequests  = 256
	maxPendingSteers     = 8
)

type requestKey struct {
	identityID string
	requestID  string
}

type requestRecord struct {
	key             requestKey
	operation       protocol.FaceOperation
	digest          [sha256.Size]byte
	conversationID  string
	chatID          string
	accepted        protocol.FaceAccepted
	result          protocol.FaceResult
	startedAt       time.Time
	completedAt     time.Time
	terminal        bool
	unconfirmed     bool
	cancelRequested bool
	ctx             context.Context
	cancel          context.CancelFunc
	origin          *connection
	waiters         map[*connection]struct{}
	streamResponses []streamResponseState
	streamSeq       int64
	streamBytes     int
	thinkingBytes   int
	thinkingChunks  int64
	thinkingClosed  bool
	lease           *conversation.OperationLease
	compactErrors   bool
	detailMode      protocol.FaceDetailMode
	resultBlocks    bool
	skills          []agentcore.ActivatedSkill
	paths           []agentcore.BoundPath
	reportWatermark int64
	toolProgressSeq atomic.Int64
	toolProgressLen atomic.Int64
	toolOrdinal     atomic.Int64
	currentTool     atomic.Int64
	pendingSteers   []agentcore.SteerMessage
	steers          map[string]steerEntry
	steersClosed    bool
}

func (record *requestRecord) correlationID() string {
	if record.chatID != "" {
		return record.chatID
	}
	return record.key.requestID
}

func (record *requestRecord) correlationAlias() string {
	if record.correlationID() == record.key.requestID {
		return ""
	}
	return record.chatID
}

type streamResponseState struct {
	content  string
	thinking string
	complete bool
}

type requestAdmission struct {
	record    *requestRecord
	accepted  *protocol.FaceAccepted
	result    *protocol.FaceResult
	code      protocol.FaceErrorCode
	message   string
	retryable bool
	handled   bool
}

type cancelAdmission struct {
	requestAdmission
	target          *requestRecord
	alreadyTerminal bool
}

type chatRegistry struct {
	mu       sync.Mutex
	store    *store.Store
	requests map[requestKey]*requestRecord
	active   map[string]*requestRecord
}

func newChatRegistry() *chatRegistry {
	return &chatRegistry{
		requests: make(map[requestKey]*requestRecord),
		active:   make(map[string]*requestRecord),
	}
}

func faceCommandDigest(operation protocol.FaceOperation, payload any) ([sha256.Size]byte, error) {
	data, err := json.Marshal(struct {
		Operation protocol.FaceOperation `json:"operation"`
		Payload   any                    `json:"payload"`
	}{Operation: operation, Payload: payload})
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(data), nil
}

func (r *chatRegistry) replayChat(identity protocol.FaceIdentity, request protocol.FaceChat, digest [sha256.Size]byte, waiter chatWaiter) (requestAdmission, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	r.pruneLocked(now)
	return r.replayChatLocked(requestKey{identityID: identity.ID, requestID: request.RequestID}, request.ConversationID, digest, now, waiter)
}

func (r *chatRegistry) beginChat(identity protocol.FaceIdentity, request protocol.FaceChat, digest [sha256.Size]byte, waiter chatWaiter, actor *conversation.Actor, compactErrors bool) requestAdmission {
	now := time.Now().UTC()
	key := requestKey{identityID: identity.ID, requestID: request.RequestID}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	if replay, found := r.replayChatLocked(key, request.ConversationID, digest, now, waiter); found {
		return replay
	}
	if r.active[request.ConversationID] != nil {
		return requestAdmission{code: protocol.FaceErrorBusy, message: "conversation is busy", retryable: true}
	}
	var lease *conversation.OperationLease
	if actor != nil {
		var ok bool
		lease, ok = actor.AdmitChat(request.RequestID)
		if !ok {
			return requestAdmission{code: protocol.FaceErrorBusy, message: "conversation is busy", retryable: true}
		}
	}
	var reportWatermark int64
	chatID := request.RequestID
	if r.store != nil {
		correlationID, watermark, err := r.store.CreateFaceChatReceiptWithReportWatermark(store.FaceChatReceipt{
			PrincipalID: key.identityID, RequestID: key.requestID, ConversationID: request.ConversationID,
			Digest: digest, AcceptedAt: now,
		})
		if err != nil || correlationID == "" {
			if lease != nil {
				lease.Release()
			}
			if err == nil {
				if replay, found := r.replayChatLocked(key, request.ConversationID, digest, now, waiter); found {
					return replay
				}
			}
			return chatReceiptStorageError()
		}
		reportWatermark = watermark
		chatID = correlationID
	}
	ctx, cancel := context.WithCancel(context.Background())
	record := &requestRecord{
		key: key, operation: protocol.FaceOperationChat, digest: digest,
		conversationID: request.ConversationID, chatID: chatID,
		accepted: protocol.FaceAccepted{
			RequestID: request.RequestID, ConversationID: request.ConversationID,
			Operation: protocol.FaceOperationChat,
		},
		startedAt: now, ctx: ctx, cancel: cancel, lease: lease, compactErrors: compactErrors,
		reportWatermark: reportWatermark,
	}
	record.accepted.ChatID = record.correlationAlias()
	r.requests[key] = record
	r.active[request.ConversationID] = record
	r.attachChatWaiterLocked(record, waiter)
	return requestAdmission{record: record}
}

type chatWaiter struct {
	connection  *connection
	acknowledge func(protocol.FaceAccepted) bool
}

func (r *chatRegistry) attachChatWaiterLocked(record *requestRecord, waiter chatWaiter) {
	if waiter.connection == nil || waiter.acknowledge == nil || !waiter.acknowledge(record.accepted) {
		return
	}
	if record.waiters == nil {
		record.waiters = make(map[*connection]struct{})
	}
	record.waiters[waiter.connection] = struct{}{}
}

func (r *chatRegistry) removeChatWaiter(state *connection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, record := range r.active {
		delete(record.waiters, state)
	}
}

func (r *chatRegistry) beginCompact(identity protocol.FaceIdentity, request protocol.FaceConversationCompact, digest [sha256.Size]byte, origin *connection, actor *conversation.Actor) requestAdmission {
	now := time.Now().UTC()
	key := requestKey{identityID: identity.ID, requestID: request.RequestID}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	if existing := r.requests[key]; existing != nil {
		return replayRequest(existing, protocol.FaceOperationConversationCompact, digest)
	}
	if conflict, found := r.durableRequestConflict(key); found {
		return conflict
	}
	lease, ok := actor.AdmitCompact(request.RequestID)
	if !ok {
		return requestAdmission{code: protocol.FaceErrorBusy, message: "conversation is busy", retryable: true}
	}
	record := &requestRecord{
		key: key, operation: protocol.FaceOperationConversationCompact, digest: digest,
		conversationID: request.ConversationID,
		accepted: protocol.FaceAccepted{
			RequestID: request.RequestID, ConversationID: request.ConversationID,
			Operation: protocol.FaceOperationConversationCompact,
		},
		startedAt: now, ctx: context.Background(), origin: origin, lease: lease, compactErrors: true,
	}
	r.requests[key] = record
	return requestAdmission{record: record}
}

func (r *chatRegistry) appendStreamDelta(record *requestRecord, responseIndex, pendingBytes int, kind, delta string) (int64, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests[record.key] != record || record.terminal {
		return 0, "", fmt.Errorf("Chat stream is no longer active")
	}
	if record.cancelRequested {
		return 0, "", context.Canceled
	}
	if responseIndex <= 0 || responseIndex > len(record.streamResponses)+1 {
		return 0, "", fmt.Errorf("response index is not contiguous")
	}
	if responseIndex == len(record.streamResponses)+1 {
		record.streamResponses = append(record.streamResponses, streamResponseState{})
	}
	response := &record.streamResponses[responseIndex-1]
	if response.complete {
		return 0, "", fmt.Errorf("response is already complete")
	}
	if kind == "thinking" {
		if record.thinkingClosed {
			return 0, "", nil
		}
		roomChunks := protocol.MaxFaceThinkingStreamChunks - protocol.MaxFaceChatStreamChunks - int(record.thinkingChunks)
		// 最长 Unicode 码点最多向前缩短三个字节的分块边界。
		roomBytes := roomChunks*(protocol.MaxFaceChatDeltaBytes-3) - pendingBytes
		remaining := max(0, min(roomBytes, protocol.MaxFaceThinkingStreamBytes-record.thinkingBytes))
		if len(delta) > remaining {
			delta = historyUTF8Prefix(delta, remaining)
			record.thinkingClosed = true
		}
		offset := int64(len(response.thinking))
		response.thinking += delta
		record.thinkingBytes += len(delta)
		return offset, delta, nil
	}
	if record.streamBytes > protocol.MaxFaceChatStreamBytes-len(delta) {
		return 0, "", fmt.Errorf("Chat stream exceeds %d bytes", protocol.MaxFaceChatStreamBytes)
	}
	offset := int64(len(response.content))
	response.content += delta
	record.streamBytes += len(delta)
	return offset, delta, nil
}

func (r *chatRegistry) emitStreamChunk(record *requestRecord, responseIndex int, offset int64, kind, delta string) (protocol.FaceChatDelta, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	empty := protocol.FaceChatDelta{}
	if r.requests[record.key] != record || record.terminal {
		return empty, 0, fmt.Errorf("Chat stream is no longer active")
	}
	if responseIndex <= 0 || responseIndex > len(record.streamResponses) || delta == "" || len(delta) > protocol.MaxFaceChatDeltaBytes {
		return empty, 0, fmt.Errorf("invalid Chat stream chunk")
	}
	response := record.streamResponses[responseIndex-1]
	retained := response.content
	if kind == "thinking" {
		retained = response.thinking
	}
	if offset < 0 || offset > int64(len(retained))-int64(len(delta)) || retained[offset:offset+int64(len(delta))] != delta {
		return empty, 0, fmt.Errorf("Chat stream chunk does not match retained content")
	}
	if kind == "thinking" {
		record.thinkingChunks++
	} else {
		if record.streamSeq >= protocol.MaxFaceChatStreamChunks {
			return empty, 0, fmt.Errorf("Chat stream exceeds %d chunks", protocol.MaxFaceChatStreamChunks)
		}
		record.streamSeq++
	}
	return protocol.FaceChatDelta{
		ConversationID: record.conversationID, RequestID: record.correlationID(), Kind: kind,
		ResponseIndex: responseIndex, Seq: record.streamSeq + record.thinkingChunks, Offset: offset, Delta: delta,
	}, record.streamSeq, nil
}

func (r *chatRegistry) completeStreamResponse(record *requestRecord, responseIndex int, content string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests[record.key] != record || record.terminal || responseIndex <= 0 || responseIndex > len(record.streamResponses)+1 {
		return fmt.Errorf("Chat stream response is unavailable")
	}
	if responseIndex == len(record.streamResponses)+1 {
		record.streamResponses = append(record.streamResponses, streamResponseState{})
	}
	response := &record.streamResponses[responseIndex-1]
	if response.complete || response.content != content {
		return fmt.Errorf("Chat stream response content mismatch")
	}
	response.complete = true
	return nil
}

func (r *chatRegistry) streamSnapshot(conversationID, requestID, legacyPrincipalID string, includeThinking bool) (protocol.ChatStreamGetResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(time.Now().UTC())
	if r.ambiguousLegacyChatTarget(conversationID, requestID, legacyPrincipalID) {
		return protocol.ChatStreamGetResult{}, false
	}
	for _, record := range r.requests {
		if record.operation != protocol.FaceOperationChat || record.conversationID != conversationID || record.correlationID() != requestID || record.unconfirmed {
			continue
		}
		result := protocol.ChatStreamGetResult{
			TargetRequestID: requestID, LastSeq: record.streamSeq,
			Responses: make([]protocol.ChatStreamResponse, len(record.streamResponses)),
			Terminal:  record.terminal,
		}
		if includeThinking {
			result.LastSeq += record.thinkingChunks
		}
		for index, response := range record.streamResponses {
			result.Responses[index] = protocol.ChatStreamResponse{
				ResponseIndex: index + 1, Content: response.content, Complete: response.complete,
			}
			if includeThinking {
				result.Responses[index].Thinking = response.thinking
			}
		}
		if record.terminal {
			result.Status = record.result.Status
		}
		return result, true
	}
	return protocol.ChatStreamGetResult{}, false
}

// 旧客户端没有携带自己原请求 ID 和共享关联 ID 两个字段的能力。
func (r *chatRegistry) ambiguousLegacyChatTarget(conversationID, targetID, legacyPrincipalID string) bool {
	if legacyPrincipalID == "" {
		return false
	}
	owned := r.requests[requestKey{identityID: legacyPrincipalID, requestID: targetID}]
	return owned != nil && owned.operation == protocol.FaceOperationChat && owned.conversationID == conversationID && owned.correlationID() != targetID
}

func streamEndLocked(record *requestRecord, result protocol.FaceResult) protocol.FaceChatStreamEnd {
	return protocol.FaceChatStreamEnd{
		ConversationID: record.conversationID, RequestID: record.correlationID(),
		LastSeq: record.streamSeq, ResponseCount: len(record.streamResponses),
		Complete: result.Status == protocol.FaceResultSucceeded, Status: result.Status,
	}
}

func (r *chatRegistry) beginCancel(identity protocol.FaceIdentity, request protocol.FaceChatCancel, digest [sha256.Size]byte, origin *connection, legacyPrincipalID string) cancelAdmission {
	now := time.Now().UTC()
	key := requestKey{identityID: identity.ID, requestID: request.RequestID}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	if existing := r.requests[key]; existing != nil {
		return cancelAdmission{requestAdmission: replayRequest(existing, protocol.FaceOperationChatCancel, digest)}
	}
	if conflict, found := r.durableRequestConflict(key); found {
		return cancelAdmission{requestAdmission: conflict}
	}
	if r.ambiguousLegacyChatTarget(request.ConversationID, request.TargetRequestID, legacyPrincipalID) {
		return cancelAdmission{requestAdmission: requestAdmission{code: protocol.FaceErrorInvalidRequest, message: "Chat target is ambiguous; use the conversation Chat ID"}}
	}

	target := r.active[request.ConversationID]
	if target != nil && target.correlationID() != request.TargetRequestID {
		target = nil
	}
	alreadyTerminal := false
	if target == nil {
		for _, candidate := range r.requests {
			if candidate.operation == protocol.FaceOperationChat && candidate.conversationID == request.ConversationID &&
				candidate.correlationID() == request.TargetRequestID && candidate.terminal {
				target = candidate
				alreadyTerminal = true
				break
			}
		}
	}
	if target == nil {
		return cancelAdmission{requestAdmission: requestAdmission{
			code: protocol.FaceErrorInvalidRequest, message: "target Chat was not found",
		}}
	}
	if !alreadyTerminal && target.cancelRequested {
		return cancelAdmission{requestAdmission: requestAdmission{
			code: protocol.FaceErrorRequestInProgress, message: "Chat cancellation is already in progress", retryable: true,
		}}
	}
	record := &requestRecord{
		key: key, operation: protocol.FaceOperationChatCancel, digest: digest,
		conversationID: request.ConversationID,
		accepted: protocol.FaceAccepted{
			RequestID: request.RequestID, ConversationID: request.ConversationID,
			Operation: protocol.FaceOperationChatCancel,
		},
		startedAt: now, origin: origin,
	}
	r.requests[key] = record
	if !alreadyTerminal {
		target.cancelRequested = true
	}
	return cancelAdmission{requestAdmission: requestAdmission{record: record}, target: target, alreadyTerminal: alreadyTerminal}
}

func replayRequest(existing *requestRecord, operation protocol.FaceOperation, digest [sha256.Size]byte) requestAdmission {
	if existing.operation != operation || existing.digest != digest {
		return conflictingRequest()
	}
	if existing.unconfirmed {
		return unconfirmedChatAdmission()
	}
	if existing.terminal {
		result := existing.result
		return requestAdmission{result: &result}
	}
	accepted := existing.accepted
	return requestAdmission{accepted: &accepted}
}

func (r *chatRegistry) abortChat(record *requestRecord) {
	r.mu.Lock()
	if r.requests[record.key] == record && !record.terminal {
		delete(r.requests, record.key)
		if r.active[record.conversationID] == record {
			delete(r.active, record.conversationID)
		}
	}
	r.mu.Unlock()
	if record.cancel != nil {
		record.cancel()
	}
	if record.lease != nil {
		record.lease.Release()
	}
}

func (r *chatRegistry) abortCompact(record *requestRecord) { r.abortChat(record) }

func (r *chatRegistry) abortCancel(record, target *requestRecord) {
	r.mu.Lock()
	if r.requests[record.key] == record && !record.terminal {
		delete(r.requests, record.key)
		if target != nil && !target.terminal {
			target.cancelRequested = false
		}
	}
	r.mu.Unlock()
}

func (r *chatRegistry) complete(record *requestRecord, result protocol.FaceResult) (*connection, bool) {
	r.mu.Lock()
	if r.requests[record.key] != record || record.terminal {
		r.mu.Unlock()
		return nil, false
	}
	origin, cancel := r.completeLocked(record, result)
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return origin, true
}

func (r *chatRegistry) completeChat(record *requestRecord, result protocol.FaceResult, chatErr error, publish func(protocol.FaceResult)) (protocol.FaceResult, map[*connection]struct{}, bool, error) {
	r.mu.Lock()
	if r.requests[record.key] != record || record.terminal {
		r.mu.Unlock()
		return protocol.FaceResult{}, nil, false, nil
	}
	if record.cancelRequested && !errors.Is(chatErr, agentcore.ErrAbortedHistoryWrite) {
		result = protocol.FaceResult{
			RequestID: record.key.requestID, ConversationID: record.conversationID,
			Status: protocol.FaceResultCancelled, ErrorCode: protocol.FaceErrorCancelled,
			Error: "Chat was cancelled",
		}
	}
	result.ChatID = record.correlationAlias()
	var err error
	if r.store != nil {
		err = r.store.CompleteFaceChatReceipt(record.key.identityID, result, time.Now().UTC())
	}
	if err != nil {
		record.unconfirmed = true
	}
	_, cancel := r.completeLocked(record, result)
	waiters := record.waiters
	record.waiters = nil
	// 保持终态事件先于任何并发 replay result 入队；回调不得重新进入 registry。
	if err == nil && publish != nil {
		publish(result)
	}
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return result, waiters, true, err
}

func (r *chatRegistry) completeLocked(record *requestRecord, result protocol.FaceResult) (*connection, context.CancelFunc) {
	record.result = result
	record.terminal = true
	record.pendingSteers = nil
	record.completedAt = time.Now().UTC()
	if r.active[record.conversationID] == record {
		delete(r.active, record.conversationID)
	}
	origin, cancel := record.origin, record.cancel
	record.origin, record.ctx, record.cancel = nil, nil, nil
	record.lease = nil
	return origin, cancel
}

func (r *chatRegistry) cancelTarget(record *requestRecord) bool {
	r.mu.Lock()
	if record.terminal || record.cancel == nil {
		r.mu.Unlock()
		return false
	}
	cancel := record.cancel
	r.mu.Unlock()
	cancel()
	return true
}

func (r *chatRegistry) activeChats(conversationID string) []protocol.ChatSummary {
	r.mu.Lock()
	defer r.mu.Unlock()
	record := r.active[conversationID]
	if record == nil {
		return []protocol.ChatSummary{}
	}
	return []protocol.ChatSummary{{RequestID: record.correlationID(), StartedAt: record.startedAt}}
}

func (r *chatRegistry) pruneLocked(now time.Time) {
	terminal := make([]*requestRecord, 0)
	for key, record := range r.requests {
		if !record.terminal {
			continue
		}
		if now.Sub(record.completedAt) > chatRequestRetention {
			delete(r.requests, key)
			continue
		}
		terminal = append(terminal, record)
	}
	if len(terminal) <= maxTerminalRequests {
		return
	}
	sort.Slice(terminal, func(i, j int) bool { return terminal[i].completedAt.Before(terminal[j].completedAt) })
	for _, record := range terminal[:len(terminal)-maxTerminalRequests] {
		delete(r.requests, record.key)
	}
}
