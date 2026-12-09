package facegateway

import (
	"crypto/sha256"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/agentcore"
)

type steerEntry struct {
	digest  [sha256.Size]byte
	applied bool
}

func (r *chatRegistry) enqueueSteer(conversationID, targetRequestID, steerID, content, legacyPrincipalID string) (protocol.FaceChatSteerResult, protocol.FaceErrorCode, string) {
	digest := sha256.Sum256([]byte(content))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(time.Now().UTC())

	record := r.active[conversationID]
	if targetRequestID != "" {
		if r.ambiguousLegacyChatTarget(conversationID, targetRequestID, legacyPrincipalID) {
			return protocol.FaceChatSteerResult{}, protocol.FaceErrorInvalidRequest, "Chat target is ambiguous; use the conversation Chat ID"
		}
		record = r.steerTargetLocked(conversationID, targetRequestID, record)
	}
	if record == nil {
		message := "no active Chat in conversation"
		if targetRequestID != "" {
			message = "target Chat is not active"
		}
		return protocol.FaceChatSteerResult{}, protocol.FaceErrorConflict, message
	}

	result := protocol.FaceChatSteerResult{
		ConversationID: conversationID, TargetRequestID: record.correlationID(), SteerID: steerID, Accepted: true,
	}
	if entry, exists := record.steers[steerID]; exists && (!record.terminal || targetRequestID != "") {
		if entry.digest == digest {
			result.Applied = entry.applied
			return result, "", ""
		}
		if !record.terminal {
			return protocol.FaceChatSteerResult{}, protocol.FaceErrorRequestConflict, "steer ID is already bound to different content"
		}
	}
	if record.terminal || record.cancelRequested || record.steersClosed {
		return protocol.FaceChatSteerResult{}, protocol.FaceErrorConflict, "target Chat is no longer active"
	}
	if len(record.pendingSteers) >= maxPendingSteers {
		return protocol.FaceChatSteerResult{}, protocol.FaceErrorBusy, "steer queue is full"
	}
	if record.steers == nil {
		record.steers = make(map[string]steerEntry)
	}
	record.steers[steerID] = steerEntry{digest: digest}
	record.pendingSteers = append(record.pendingSteers, agentcore.SteerMessage{SteerID: steerID, Content: content})
	return result, "", ""
}

func (r *chatRegistry) steerTargetLocked(conversationID, targetID string, active *requestRecord) *requestRecord {
	if active != nil && active.correlationID() == targetID {
		return active
	}
	var legacy *requestRecord
	ambiguous := false
	for _, candidate := range r.requests {
		if candidate.operation != protocol.FaceOperationChat || candidate.conversationID != conversationID || !candidate.terminal {
			continue
		}
		if candidate.correlationID() == targetID {
			return candidate
		}
		if candidate.key.requestID == targetID {
			ambiguous = legacy != nil
			legacy = candidate
		}
	}
	if ambiguous {
		return nil
	}
	if active != nil && active.key.requestID == targetID {
		if legacy != nil {
			return nil
		}
		return active
	}
	return legacy
}

func (r *chatRegistry) drainSteers(record *requestRecord, final bool) []agentcore.SteerMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	if record == nil || record.terminal || record.cancelRequested {
		return nil
	}
	pending := record.pendingSteers
	record.pendingSteers = nil
	if final && len(pending) == 0 {
		// 关闭接纳和最后一次检查共用同一把锁，避免在最终回执写入前接纳无法生效的插话。
		record.steersClosed = true
	}
	return pending
}

func (r *chatRegistry) markSteerApplied(record *requestRecord, steerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, exists := record.steers[steerID]; exists {
		entry.applied = true
		record.steers[steerID] = entry
	}
}
