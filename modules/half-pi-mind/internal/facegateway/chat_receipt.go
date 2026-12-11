package facegateway

import (
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const maxChatReceiptReplyBytes = 4 << 20

func (g *Gateway) handleChatReceiptGet(state *connection, identity protocol.FaceIdentity, env protocol.Envelope) {
	request, _ := protocol.DecodePayload[protocol.FaceChatReceiptGet](&env)
	meta := protocol.FaceCommandMeta{RequestID: request.RequestID, ConversationID: request.ConversationID}
	if !g.requireFeature(state, meta, protocol.FaceFeatureChatReceipts) ||
		!g.requireScope(state, identity, meta, protocol.FaceScopeChat) || !g.requireConversation(state, meta) {
		return
	}
	if !g.sendAccepted(state, meta, protocol.FaceOperationChatReceiptGet, 0) {
		return
	}
	result, err := g.chats.chatReceipt(requestKey{identityID: identity.ID, requestID: request.TargetRequestID}, request.ConversationID)
	if err != nil {
		g.sendFailedResult(state, meta, protocol.FaceResultFailed, protocol.FaceErrorInternal, "Chat receipt lookup failed")
		return
	}
	if !g.connectionHasFeature(state, protocol.FaceFeatureChatCorrelation) {
		result.ChatID = ""
		if result.Result != nil {
			result.Result.ChatID = ""
		}
	}
	g.sendResult(state, meta, protocol.FaceOperationChatReceiptGet, result)
}

func (r *chatRegistry) replayChatLocked(key requestKey, conversationID string, digest [sha256.Size]byte, now time.Time, waiter chatWaiter) (requestAdmission, bool) {
	if existing := r.requests[key]; existing != nil {
		replay := replayRequest(existing, protocol.FaceOperationChat, digest)
		if replay.accepted != nil {
			r.attachChatWaiterLocked(existing, waiter)
			return requestAdmission{handled: true}, true
		}
		return replay, true
	}
	if r.store == nil {
		return requestAdmission{}, false
	}
	receipt, err := r.store.GetFaceChatReceipt(key.identityID, key.requestID)
	if err != nil {
		return chatReceiptStorageError(), true
	}
	if receipt == nil {
		return requestAdmission{}, false
	}
	if receipt.Digest != digest || receipt.ConversationID != conversationID {
		return conflictingRequest(), true
	}
	if receipt.CompletedAt.IsZero() || now.Sub(receipt.CompletedAt) > chatRequestRetention {
		return unconfirmedChatAdmission(), true
	}
	result, err := r.chatReceiptResult(*receipt)
	if err != nil {
		return chatReceiptStorageError(), true
	}
	return requestAdmission{result: &result}, true
}

func (r *chatRegistry) durableRequestConflict(key requestKey) (requestAdmission, bool) {
	if r.store == nil {
		return requestAdmission{}, false
	}
	receipt, err := r.store.GetFaceChatReceipt(key.identityID, key.requestID)
	if err != nil {
		return chatReceiptStorageError(), true
	}
	if receipt != nil {
		return conflictingRequest(), true
	}
	return requestAdmission{}, false
}

func (r *chatRegistry) chatReceipt(key requestKey, conversationID string) (protocol.ChatReceiptGetResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := protocol.ChatReceiptGetResult{TargetRequestID: key.requestID, State: protocol.FaceChatReceiptUnknown}
	record := r.requests[key]
	if record != nil && record.operation == protocol.FaceOperationChat && record.conversationID == conversationID && !record.terminal {
		result.State = protocol.FaceChatReceiptActive
		result.ChatID = record.correlationAlias()
		return result, nil
	}
	receipt, err := r.store.GetFaceChatReceipt(key.identityID, key.requestID)
	if err != nil || receipt == nil || receipt.ConversationID != conversationID {
		return result, err
	}
	result.HistorySeq = receipt.HistorySeq
	result.ChatID = receiptChatAlias(*receipt)
	switch {
	case !receipt.CompletedAt.IsZero() && time.Since(receipt.CompletedAt) > chatRequestRetention:
		result.State = protocol.FaceChatReceiptExpired
	case !receipt.CompletedAt.IsZero():
		terminal, err := r.chatReceiptResult(*receipt)
		if err != nil {
			return result, err
		}
		result.State, result.Result = protocol.FaceChatReceiptTerminal, &terminal
	case receipt.HistorySeq > 0 && !receipt.HistoryAborted:
		result.State = protocol.FaceChatReceiptHistoryCommitted
	default:
		result.State = protocol.FaceChatReceiptInterrupted
		result.HistorySeq = 0
	}
	return result, nil
}

func (r *chatRegistry) chatReceiptResult(receipt store.FaceChatReceipt) (protocol.FaceResult, error) {
	result := protocol.FaceResult{
		RequestID: receipt.RequestID, ConversationID: receipt.ConversationID,
		ChatID: receiptChatAlias(receipt), Status: receipt.ResultStatus, ErrorCode: receipt.ResultCode, Error: receipt.ResultError,
	}
	if result.Status == protocol.FaceResultSucceeded {
		reply, err := r.store.ReadFaceChatReply(receipt)
		if err != nil {
			return result, err
		}
		result.Content = reply
	}
	return boundedChatResult(result), nil
}

func receiptChatAlias(receipt store.FaceChatReceipt) string {
	if receipt.ChatID == receipt.RequestID {
		return ""
	}
	return receipt.ChatID
}

func boundedChatResult(result protocol.FaceResult) protocol.FaceResult {
	if len(result.Content) > (maxChatReceiptReplyBytes-2)/6 {
		encoded, _ := json.Marshal(result.Content)
		if len(encoded) > maxChatReceiptReplyBytes {
			result.Content = ""
		}
	}
	return result
}

func chatReceiptStorageError() requestAdmission {
	return requestAdmission{code: protocol.FaceErrorInternal, message: "Chat request registration failed", retryable: true}
}

func conflictingRequest() requestAdmission {
	return requestAdmission{code: protocol.FaceErrorRequestConflict, message: "request ID is already bound to different payload"}
}

func unconfirmedChatAdmission() requestAdmission {
	return requestAdmission{code: protocol.FaceErrorRequestInProgress, message: "Chat outcome could not be confirmed"}
}
