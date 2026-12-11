package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// IsFaceCommandType 判断消息类型是否为 Face 发往 Mind 的 command。
func IsFaceCommandType(typ string) bool {
	switch typ {
	case TypeFaceModelList, TypeFaceProviderUpsert, TypeFaceProviderDelete, TypeFaceProviderTest, TypeFaceProviderModels,
		TypeFaceModelUpsert, TypeFaceModelDelete, TypeFaceModelDefaultSet, TypeFaceConversationSettingsSet,
		TypeFaceProjectList, TypeFaceProjectUpsert, TypeFaceProjectDelete, TypeFaceSettingsGet, TypeFaceSettingsSet,
		TypeFaceChat, TypeFaceChatCancel, TypeFaceChatSteer,
		TypeFaceChatStreamGet, TypeFaceChatReceiptGet, TypeFaceCapabilitiesGet,
		TypeFaceConversationList, TypeFaceConversationCreate,
		TypeFaceConversationSnapshot, TypeFaceConversationRename, TypeFaceConversationMessages, TypeFaceConversationToolHistory,
		TypeFaceReportList, TypeFaceToolOutputRead, TypeFaceToolOutputList,
		TypeFaceArtifactList, TypeFaceArtifactGet, TypeFaceArtifactDelete,
		TypeFaceDelegationList, TypeFaceDelegationGet, TypeFaceDelegationCancel, TypeFaceRuleAnalysisSet,
		TypeFaceWorkCreate, TypeFaceWorkGet, TypeFaceWorkTakeover, TypeFaceWorkResume, TypeFaceWorkCancel, TypeFaceWorkList,
		TypeFaceConversationCompact, TypeFaceCompactStatus,
		TypeFaceSubscribe, TypeFaceApprovalResolve,
		TypeFaceRunGet, TypeFaceRunCancel, TypeFaceHandList, TypeFaceHandGet,
		TypeFaceHandSelect, TypeFaceHandCredentialList, TypeFaceHandAdd, TypeFaceHandRemove,
		TypeFaceSecretList, TypeFaceSecretUpsert, TypeFaceSecretVerify, TypeFaceSecretDelete,
		TypeFacePathComplete, TypeFaceSkillList,
		TypeFaceTaskList, TypeFaceTaskGet, TypeFaceTaskLog, TypeFaceTaskCancel, TypeFaceTaskResult:
		return true
	default:
		return false
	}
}

// IsFaceServerMessageType 判断消息类型是否为 Mind 发往 Face 的正式消息。
func IsFaceServerMessageType(typ string) bool {
	switch typ {
	case TypeFaceAccepted, TypeFaceResult, TypeFaceError, TypeFaceSnapshot, TypeFaceEvent,
		TypeFaceChatDelta, TypeFaceChatStreamEnd, TypeFaceRunProgress, TypeFaceChatToolProgress:
		return true
	default:
		return false
	}
}

// IsFaceMessageType 判断消息类型是否属于统一 Face 协议。
func IsFaceMessageType(typ string) bool {
	return IsFaceCommandType(typ) || IsFaceServerMessageType(typ)
}

// ValidateFacePayload 严格解码并校验 Face payload 的结构，不执行权限或业务状态检查。
func ValidateFacePayload(typ string, payload json.RawMessage) error {
	var err error
	switch typ {
	case TypeFaceModelList, TypeFaceProviderUpsert, TypeFaceProviderDelete, TypeFaceProviderTest, TypeFaceProviderModels,
		TypeFaceModelUpsert, TypeFaceModelDelete, TypeFaceModelDefaultSet, TypeFaceConversationSettingsSet:
		err = validateFaceModelCommand(typ, payload)
	case TypeFaceSecretList, TypeFaceSecretUpsert, TypeFaceSecretVerify, TypeFaceSecretDelete:
		err = validateFaceSecretCommand(typ, payload)
	case TypeFaceChat:
		var v FaceChat
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.Content, "content")
		}
		if err == nil && len(v.Content) > MaxFaceChatContentBytes {
			err = fmt.Errorf("content exceeds %d bytes", MaxFaceChatContentBytes)
		}
		if err == nil {
			err = validateFaceChatReferences(v)
		}
		if err == nil {
			err = ValidateFaceChatArtifactIDs(v.ArtifactIDs)
		}
		if err == nil && v.Delegation != nil {
			if !validFaceReportID(v.RequestID, MaxFaceReportIDBytes) {
				err = fmt.Errorf("invalid delegated Chat request ID")
			} else {
				err = ValidateFaceDelegationAuthorization(*v.Delegation)
			}
		}
	case TypeFaceChatSteer:
		var v FaceChatSteer
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id")
		}
		if err == nil && (!utf8.Valid(payload) || !validFaceSteerID(v.SteerID) ||
			v.TargetRequestID != "" && !validFaceSteerID(v.TargetRequestID) || !validFaceSteerContent(v.Content)) {
			err = fmt.Errorf("invalid Chat steer identifier or content")
		}
	case TypeFaceChatCancel:
		var v FaceChatCancel
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.TargetRequestID, "target_request_id", v.ConversationID, "conversation_id")
		}
	case TypeFaceChatStreamGet:
		var v FaceChatStreamGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.TargetRequestID, "target_request_id")
		}
	case TypeFaceChatReceiptGet:
		var v FaceChatReceiptGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.TargetRequestID, "target_request_id")
		}
	case TypeFaceCapabilitiesGet:
		var v FaceCapabilitiesGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil {
			err = validateAcceptedFeatures(v.AcceptFeatures)
		}
	case TypeFaceConversationList:
		var v FaceConversationList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
	case TypeFaceProjectList, TypeFaceSettingsGet, TypeFaceHandCredentialList:
		var v struct {
			RequestID string `json:"request_id"`
		}
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
	case TypeFaceHandAdd:
		var v FaceHandAdd
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && strings.TrimSpace(v.Label) == "" {
			err = fmt.Errorf("label is required")
		}
	case TypeFaceHandRemove:
		var v FaceHandRemove
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && (v.ID < 0 || (v.ID == 0 && strings.TrimSpace(v.Label) == "")) {
			err = fmt.Errorf("id or label is required")
		}
	case TypeFaceProjectUpsert:
		var v FaceProjectUpsert
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil {
			err = ValidateFaceProjectUpsert(v)
		}
	case TypeFaceProjectDelete:
		var v FaceProjectDelete
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && !validModelLabel(v.ID) {
			err = fmt.Errorf("invalid project id")
		}
	case TypeFaceSettingsSet:
		var v FaceSettingsSet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && v.DefaultMode == nil && v.ReviewModelID == nil {
			err = fmt.Errorf("at least one setting must be provided")
		}
		if err == nil && v.DefaultMode != nil && !ValidFaceSecurityMode(*v.DefaultMode) {
			err = fmt.Errorf("invalid default_mode")
		}
		if err == nil && v.ReviewModelID != nil && !validOptionalLabel(*v.ReviewModelID) {
			err = fmt.Errorf("invalid review_model_id")
		}
	case TypeFaceConversationCreate:
		var v FaceConversationCreate
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && !validOptionalLabel(v.ProjectID) {
			err = fmt.Errorf("invalid project_id")
		}
	case TypeFaceConversationSnapshot:
		var v FaceConversationSnapshot
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id")
		}
	case TypeFaceConversationRename:
		var v FaceConversationRename
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.Name, "name")
		}
	case TypeFaceConversationMessages:
		var v FaceConversationMessages
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceConversationMessages(v)
		}
	case TypeFaceConversationToolHistory:
		var v FaceConversationToolHistory
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceConversationToolHistory(v)
		}
	case TypeFaceReportList:
		var v FaceReportList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceReportList(v)
		}
	case TypeFaceArtifactList:
		var v FaceArtifactList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceArtifactList(v)
		}
	case TypeFaceArtifactGet, TypeFaceArtifactDelete:
		var v FaceArtifactGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceArtifactQuery(v)
		}
	case TypeFaceDelegationList:
		var v FaceDelegationList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceDelegationList(v)
		}
	case TypeFaceDelegationGet:
		var v FaceDelegationGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceDelegationCommand(v.RequestID, v.ConversationID, v.DelegationID)
		}
	case TypeFaceDelegationCancel:
		var v FaceDelegationCancel
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceDelegationCommand(v.RequestID, v.ConversationID, v.DelegationID)
		}
	case TypeFaceWorkCreate:
		var v FaceWorkCreate
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceWorkCreate(v)
		}
	case TypeFaceWorkGet:
		var v FaceWorkGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceWorkGet(v)
		}
	case TypeFaceWorkTakeover, TypeFaceWorkResume, TypeFaceWorkCancel:
		var v FaceWorkControl
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceWorkControl(v)
		}
	case TypeFaceWorkList:
		var v FaceWorkList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceWorkList(v)
		}
	case TypeFaceRuleAnalysisSet:
		var v struct {
			FaceRuleAnalysisSet
			ExpectedRevision *int64 `json:"expected_revision"`
			Enabled          *bool  `json:"enabled"`
		}
		err = decodeFacePayload(payload, &v)
		if err == nil {
			if v.ExpectedRevision == nil || v.Enabled == nil {
				err = fmt.Errorf("expected_revision and enabled are required")
			} else {
				v.FaceRuleAnalysisSet.ExpectedRevision = *v.ExpectedRevision
				v.FaceRuleAnalysisSet.Enabled = *v.Enabled
				err = validateFaceRuleAnalysisSet(v.FaceRuleAnalysisSet)
			}
		}
	case TypeFaceConversationCompact:
		var v FaceConversationCompact
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id")
		}
		if err == nil {
			err = validateFaceCompactTarget(v.Target)
		}
	case TypeFaceCompactStatus:
		var v FaceCompactStatusGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id")
		}
	case TypeFaceSubscribe:
		var v FaceSubscribe
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateSubscribe(v)
		}
	case TypeFaceApprovalResolve:
		var v FaceApprovalResolve
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ApprovalID, "approval_id")
		}
		if err == nil && !validFaceApprovalDecision(v.Decision) {
			err = fmt.Errorf("unknown approval decision %q", v.Decision)
		}
		if err == nil && len(v.Reason) > MaxFaceApprovalReasonBytes {
			err = fmt.Errorf("approval reason exceeds %d bytes", MaxFaceApprovalReasonBytes)
		}
	case TypeFaceRunGet:
		var v FaceRunGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.RunID, "run_id")
		}
	case TypeFaceRunCancel:
		var v FaceRunCancel
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.RunID, "run_id")
		}
	case TypeFaceHandList:
		var v FaceHandList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
	case TypeFaceHandGet:
		var v FaceHandGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.HandID, "hand_id")
		}
	case TypeFaceHandSelect:
		var v FaceHandSelect
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.HandID, "hand_id")
		}
	case TypeFacePathComplete:
		var v FacePathComplete
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFacePathComplete(v)
		}
	case TypeFaceSkillList:
		var v FaceSkillList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceSkillList(v)
		}
	case TypeFaceTaskList:
		var v FaceTaskList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceTaskList(v)
		}
	case TypeFaceTaskGet:
		var v FaceTaskGet
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.TaskID, "task_id")
		}
	case TypeFaceTaskLog:
		var v FaceTaskLog
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceTaskLog(v)
		}
	case TypeFaceToolOutputRead:
		var v FaceToolOutputRead
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceToolOutputRead(v)
		}
	case TypeFaceToolOutputList:
		var v FaceToolOutputList
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceToolOutputList(v)
		}
	case TypeFaceTaskCancel:
		var v FaceTaskCancel
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.TaskID, "task_id")
		}
	case TypeFaceTaskResult:
		var v FaceTaskResult
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.TaskID, "task_id")
		}
	case TypeFaceAccepted:
		var v FaceAccepted
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && !validFaceOperation(v.Operation) {
			err = fmt.Errorf("unknown operation %q", v.Operation)
		}
		if err == nil && v.SnapshotVersion < 0 {
			err = fmt.Errorf("snapshot_version must not be negative")
		}
		if err == nil && v.ChatID != "" && (v.Operation != FaceOperationChat || v.ConversationID == "") {
			err = fmt.Errorf("chat_id requires a Chat acceptance")
		}
	case TypeFaceResult:
		var v FaceResult
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil && !validFaceResultStatus(v.Status) {
			err = fmt.Errorf("unknown result status %q", v.Status)
		}
		if err == nil && v.ErrorCode != "" && !validFaceErrorCode(v.ErrorCode) {
			err = fmt.Errorf("unknown error code %q", v.ErrorCode)
		}
		if err == nil && len(v.Data) > 0 {
			err = validateRawJSON(v.Data, "data")
		}
		if err == nil {
			err = validateFaceResult(v)
		}
	case TypeFaceError:
		var v FaceError
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.Message, "message")
		}
		if err == nil && !validFaceErrorCode(v.Code) {
			err = fmt.Errorf("unknown error code %q", v.Code)
		}
	case TypeFaceSnapshot:
		var v FaceSnapshot
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = requireFields(v.RequestID, "request_id")
		}
		if err == nil {
			err = validateConversationSnapshot(v.Snapshot)
		}
	case TypeFaceEvent:
		var v FaceEvent
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceEvent(v)
		}
	case TypeFaceChatDelta:
		var v FaceChatDelta
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceChatDelta(v)
		}
	case TypeFaceChatStreamEnd:
		var v FaceChatStreamEnd
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceChatStreamEnd(v)
		}
	case TypeFaceRunProgress:
		var v FaceRunProgress
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceRunProgress(v)
		}
	case TypeFaceChatToolProgress:
		var v FaceChatToolProgress
		err = decodeFacePayload(payload, &v)
		if err == nil {
			err = validateFaceChatToolProgress(v)
		}
	default:
		return fmt.Errorf("unknown Face message type %q", typ)
	}
	if err != nil {
		return fmt.Errorf("validate %s payload: %w", typ, err)
	}
	return nil
}

func decodeFacePayload(payload json.RawMessage, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON data")
		}
		return fmt.Errorf("trailing JSON data: %w", err)
	}
	return nil
}

func validateRawJSON(data json.RawMessage, field string) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var value any
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("%s contains trailing JSON data", field)
	}
	return nil
}

func requireJSONFields(data json.RawMessage, fields ...string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	for _, field := range fields {
		if _, ok := object[field]; !ok {
			return fmt.Errorf("%s is required", field)
		}
	}
	return nil
}

func requireFields(fields ...string) error {
	for i := 0; i < len(fields); i += 2 {
		if fields[i] == "" {
			return fmt.Errorf("%s is required", fields[i+1])
		}
	}
	return nil
}

// ValidateFaceScopes 校验 Face 权限集合非空、无重复且全部已知。
func ValidateFaceScopes(scopes []FaceScope) error {
	if len(scopes) == 0 {
		return fmt.Errorf("at least one Face scope is required")
	}
	seen := make(map[FaceScope]struct{}, len(scopes))
	for _, scope := range scopes {
		if !validFaceScope(scope) {
			return fmt.Errorf("unknown Face scope %q", scope)
		}
		if _, ok := seen[scope]; ok {
			return fmt.Errorf("duplicate Face scope %q", scope)
		}
		seen[scope] = struct{}{}
	}
	return nil
}

func validateSubscribe(v FaceSubscribe) error {
	if err := requireFields(v.RequestID, "request_id"); err != nil {
		return err
	}
	if v.DetailMode != "" && !validFaceDetailMode(v.DetailMode) {
		return fmt.Errorf("unknown detail_mode %q", v.DetailMode)
	}
	conversationIDs := make(map[string]struct{}, len(v.ConversationIDs))
	for _, id := range v.ConversationIDs {
		if id == "" {
			return fmt.Errorf("conversation_ids must not contain empty values")
		}
		if _, ok := conversationIDs[id]; ok {
			return fmt.Errorf("conversation_ids must not contain duplicate values")
		}
		conversationIDs[id] = struct{}{}
	}
	eventTypes := make(map[FaceEventType]struct{}, len(v.EventTypes))
	for _, typ := range v.EventTypes {
		if !validFaceEventType(typ) {
			return fmt.Errorf("unknown event type %q", typ)
		}
		if _, ok := eventTypes[typ]; ok {
			return fmt.Errorf("event_types must not contain duplicate values")
		}
		eventTypes[typ] = struct{}{}
	}
	transientTypes := make(map[FaceTransientType]struct{}, len(v.TransientTypes))
	for _, typ := range v.TransientTypes {
		if !validFaceTransientType(typ) {
			return fmt.Errorf("unknown transient type %q", typ)
		}
		if _, ok := transientTypes[typ]; ok {
			return fmt.Errorf("transient_types must not contain duplicate values")
		}
		transientTypes[typ] = struct{}{}
	}
	return nil
}

func validFaceDetailMode(mode FaceDetailMode) bool {
	return mode == FaceDetailModeTransparent || mode == FaceDetailModeSummary
}

func validateFaceConversationMessages(v FaceConversationMessages) error {
	if err := requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id"); err != nil {
		return err
	}
	if v.BeforeSeq < 0 {
		return fmt.Errorf("before_seq must not be negative")
	}
	if v.Limit < 0 || v.Limit > MaxFaceMessageListLimit {
		return fmt.Errorf("limit must be zero or between 1 and %d", MaxFaceMessageListLimit)
	}
	return nil
}

func validateFaceTaskList(v FaceTaskList) error {
	if err := requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id"); err != nil {
		return err
	}
	if v.Limit < 0 || v.Limit > MaxFaceTaskListLimit {
		return fmt.Errorf("limit must be zero or between 1 and %d", MaxFaceTaskListLimit)
	}
	statuses := make(map[TaskStatus]struct{}, len(v.Statuses))
	for _, status := range v.Statuses {
		if !validTaskStatus(status) {
			return fmt.Errorf("unknown task status %q", status)
		}
		if _, ok := statuses[status]; ok {
			return fmt.Errorf("statuses must not contain duplicate values")
		}
		statuses[status] = struct{}{}
	}
	return nil
}

func validateFaceTaskLog(v FaceTaskLog) error {
	if err := requireFields(v.RequestID, "request_id", v.ConversationID, "conversation_id", v.TaskID, "task_id"); err != nil {
		return err
	}
	if v.Offset < 0 {
		return fmt.Errorf("offset must not be negative")
	}
	if v.Limit <= 0 || v.Limit > MaxTaskLogResponseBytes {
		return fmt.Errorf("limit must be between 1 and %d", MaxTaskLogResponseBytes)
	}
	return nil
}

func validateFaceResult(v FaceResult) error {
	if v.ChatID != "" && (v.ConversationID == "" || len(v.Data) != 0) {
		return fmt.Errorf("chat_id requires a Chat result")
	}
	switch v.Status {
	case FaceResultSucceeded:
		if v.ErrorCode != "" || v.Error != "" {
			return fmt.Errorf("succeeded result must not contain error_code or error")
		}
	case FaceResultFailed, FaceResultCancelled, FaceResultTimedOut:
		if v.ErrorCode == "" || v.Error == "" {
			return fmt.Errorf("non-succeeded result requires error_code and error")
		}
	}
	return nil
}

func validateFaceChatReferences(v FaceChat) error {
	if len(v.PathReferences) > MaxFacePathReferences || len(v.SkillReferences) > MaxFaceSkillReferences {
		return fmt.Errorf("Chat references exceed protocol limits")
	}
	seenPaths := make(map[string]struct{}, len(v.PathReferences))
	for _, reference := range v.PathReferences {
		if err := requireFields(reference.Token, "path_references.token", reference.HandID, "path_references.hand_id", reference.Path, "path_references.path"); err != nil {
			return err
		}
		if len(reference.Token) > 1024 || !strings.Contains(v.Content, reference.Token) || !validRelativePath(reference.Path) {
			return fmt.Errorf("invalid path reference")
		}
		key := reference.HandID + "\x00" + reference.Path
		if _, exists := seenPaths[key]; exists {
			return fmt.Errorf("path references must be unique")
		}
		seenPaths[key] = struct{}{}
	}
	seenSkills := make(map[string]struct{}, len(v.SkillReferences))
	for _, reference := range v.SkillReferences {
		if reference.Name == "" || len(reference.Name) > 256 || containsControlRune(reference.Name) {
			return fmt.Errorf("invalid Skill reference")
		}
		// revision/digest 全空表示「按名称在 admission 时解析」，用于手工输入的精确名称。
		if reference.Revision == 0 {
			if reference.Digest != "" {
				return fmt.Errorf("invalid Skill reference")
			}
		} else if !validSHA256Digest(reference.Digest) {
			return fmt.Errorf("invalid Skill reference")
		}
		if _, exists := seenSkills[reference.Name]; exists {
			return fmt.Errorf("Skill references must be unique")
		}
		seenSkills[reference.Name] = struct{}{}
	}
	return nil
}

func validateFaceSkillList(v FaceSkillList) error {
	if err := requireFields(v.RequestID, "request_id"); err != nil {
		return err
	}
	if (v.ConversationID == "") == (v.DraftID == "") {
		return fmt.Errorf("exactly one of conversation_id and draft_id is required")
	}
	if len(v.DraftID) > 256 || len(v.Prefix) > 256 || containsControlRune(v.Prefix) {
		return fmt.Errorf("draft id or prefix is invalid")
	}
	return nil
}

func validateFacePathComplete(v FacePathComplete) error {
	if err := requireFields(v.RequestID, "request_id", v.HandID, "hand_id"); err != nil {
		return err
	}
	if (v.ConversationID == "") == (v.DraftID == "") {
		return fmt.Errorf("exactly one of conversation_id and draft_id is required")
	}
	if len(v.DraftID) > 256 {
		return fmt.Errorf("draft id is invalid")
	}
	if v.Directory != "" && !validRelativePath(v.Directory) {
		return fmt.Errorf("directory is invalid")
	}
	if len(v.Prefix) > 256 || strings.ContainsAny(v.Prefix, "/\\\x00") || containsControlRune(v.Prefix) || !utf8.ValidString(v.Prefix) {
		return fmt.Errorf("prefix is invalid")
	}
	return nil
}

func validatePathCompleteResult(v PathCompleteResult) error {
	if v.HandID == "" || v.Candidates == nil || len(v.Candidates) > MaxFacePathCandidates {
		return fmt.Errorf("Hand or candidates are invalid")
	}
	if v.Directory != "" && !validRelativePath(v.Directory) {
		return fmt.Errorf("directory is invalid")
	}
	seen := make(map[string]struct{}, len(v.Candidates))
	for index, candidate := range v.Candidates {
		if !ValidFacePathName(candidate.Name) || candidate.Size < 0 || !validRelativePath(candidate.Path) {
			return fmt.Errorf("invalid path candidate")
		}
		if _, exists := seen[candidate.Path]; exists {
			return fmt.Errorf("path candidates must be unique")
		}
		seen[candidate.Path] = struct{}{}
		if index > 0 {
			previous := v.Candidates[index-1]
			if previous.IsDir != candidate.IsDir {
				if !previous.IsDir {
					return fmt.Errorf("directories must sort before files")
				}
			} else if previous.Name > candidate.Name {
				return fmt.Errorf("path candidates must sort by name")
			}
		}
	}
	return nil
}

func validateSkillListResult(v SkillListResult) error {
	if v.Skills == nil {
		return fmt.Errorf("skills is required")
	}
	seen := make(map[string]struct{}, len(v.Skills))
	for index, skill := range v.Skills {
		if skill.Name == "" || len(skill.Name) > 256 || len(skill.Description) > 4096 || skill.Revision == 0 || !validSHA256Digest(skill.Digest) {
			return fmt.Errorf("invalid Skill summary")
		}
		if _, exists := seen[skill.Name]; exists || index > 0 && v.Skills[index-1].Name > skill.Name {
			return fmt.Errorf("skills must be unique and sorted by name")
		}
		seen[skill.Name] = struct{}{}
	}
	return nil
}

func validRelativePath(value string) bool {
	return value != "" && value != "." && utf8.ValidString(value) && !strings.ContainsRune(value, 0) &&
		!containsControlRune(value) && !path.IsAbs(value) && !strings.Contains(value, "\\") &&
		path.Clean(value) == value && value != ".." && !strings.HasPrefix(value, "../")
}

// ValidFaceRelativePath 报告路径是否为 Face 协议允许的工作区相对路径。
func ValidFaceRelativePath(value string) bool { return validRelativePath(value) }

// ValidFacePathName 报告补全候选名称是否为 Face 协议允许的单段目录项名称。
func ValidFacePathName(value string) bool {
	return value != "" && utf8.ValidString(value) && !containsControlRune(value) && !strings.ContainsAny(value, "/\\\x00")
}

func containsControlRune(value string) bool {
	return strings.IndexFunc(value, unicode.IsControl) >= 0
}

func validFaceSteerID(value string) bool {
	return len(value) <= MaxFaceSteerIDBytes && strings.TrimSpace(value) != "" && utf8.ValidString(value) && !containsControlRune(value)
}

func validFaceSteerContent(content string) bool {
	return len(content) <= MaxFaceChatContentBytes && strings.TrimSpace(content) != "" && utf8.ValidString(content)
}

// ValidateFaceResultData 严格解码并校验支持结构化结果的操作数据。
func ValidateFaceResultData(operation FaceOperation, data json.RawMessage) error {
	var err error
	switch operation {
	case FaceOperationProjectList, FaceOperationProjectUpsert, FaceOperationProjectDelete:
		err = validateFaceProjectResult(operation, data)
	case FaceOperationSettingsGet, FaceOperationSettingsSet:
		err = validateFaceSettingsResult(data)
	case FaceOperationHandCredentialList, FaceOperationHandAdd, FaceOperationHandRemove:
		err = validateFaceHandManageResult(operation, data)
	case FaceOperationSecretList, FaceOperationSecretUpsert, FaceOperationSecretVerify, FaceOperationSecretDelete:
		err = validateFaceSecretResult(operation, data)
	case FaceOperationModelList, FaceOperationProviderUpsert, FaceOperationProviderDelete, FaceOperationProviderTest, FaceOperationProviderModels,
		FaceOperationModelUpsert, FaceOperationModelDelete, FaceOperationModelDefaultSet, FaceOperationConversationSettingsSet:
		err = validateFaceModelResult(operation, data)
	case FaceOperationConversationList:
		var v ConversationListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			if v.Conversations == nil {
				err = fmt.Errorf("conversations is required")
			} else {
				for _, conversation := range v.Conversations {
					if err = validateConversationSummary(conversation); err != nil {
						break
					}
				}
			}
		}
	case FaceOperationConversationCreate:
		var v ConversationCreateResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateConversationSummary(v.Conversation)
		}
	case FaceOperationConversationRename:
		var v ConversationRenameResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateConversationSummary(v.Conversation)
		}
	case FaceOperationCapabilitiesGet:
		var v FaceCapabilitiesResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceCapabilities(v)
		}
	case FaceOperationChatSteer:
		var v struct {
			FaceChatSteerResult
			Accepted *bool `json:"accepted"`
		}
		err = decodeFacePayload(data, &v)
		if err == nil && (!utf8.Valid(data) || v.ConversationID == "" || !validFaceSteerID(v.TargetRequestID) ||
			!validFaceSteerID(v.SteerID) || v.Accepted == nil || v.Applied && !*v.Accepted) {
			err = fmt.Errorf("invalid Chat steer result")
		}
	case FaceOperationChatStreamGet:
		var v ChatStreamGetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateChatStreamGetResult(v)
		}
	case FaceOperationChatReceiptGet:
		var v ChatReceiptGetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateChatReceiptGetResult(v)
		}
	case FaceOperationConversationMessages:
		var v ConversationMessagesResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateConversationMessagesResult(v)
		}
	case FaceOperationConversationToolHistory:
		var v ConversationToolHistoryResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateConversationToolHistoryResult(v)
		}
	case FaceOperationReportList:
		var v FaceReportListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceReportListResult(v)
		}
	case FaceOperationArtifactList:
		var v FaceArtifactListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceArtifactListResult(v)
		}
	case FaceOperationArtifactGet:
		var v FaceArtifactGetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceArtifactGetResult(v)
		}
	case FaceOperationArtifactDelete:
		var v FaceArtifactDeleteResult
		err = decodeFacePayload(data, &v)
		if err == nil && (!ValidArtifactID(v.ArtifactID) || v.Status != ArtifactDeleted) {
			err = fmt.Errorf("invalid artifact deletion result")
		}
	case FaceOperationDelegationList:
		var v FaceDelegationListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceDelegationListResult(v)
		}
	case FaceOperationDelegationGet, FaceOperationDelegationCancel:
		var v FaceDelegation
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceDelegation(v)
		}
		if err == nil && operation == FaceOperationDelegationCancel && !v.Status.Terminal() && v.CancelRequestedAt == nil {
			err = fmt.Errorf("delegation cancellation requires committed intent or a terminal state")
		}
	case FaceOperationWorkCreate, FaceOperationWorkGet, FaceOperationWorkTakeover, FaceOperationWorkResume, FaceOperationWorkCancel:
		var v FaceWork
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceWork(v)
		}
		if err == nil && operation == FaceOperationWorkCancel && v.ReportID == "" && v.ControlState != FaceWorkControlCancelling {
			err = fmt.Errorf("work cancellation requires committed intent or a terminal state")
		}
	case FaceOperationWorkList:
		var v FaceWorkListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceWorkListResult(v)
		}
	case FaceOperationRuleAnalysisSet:
		var v FaceRuleAnalysisSetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceRuleAnalysisSetResult(v)
		}
	case FaceOperationHandList:
		var v HandListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			if v.Hands == nil {
				err = fmt.Errorf("hands is required")
			} else {
				for _, hand := range v.Hands {
					if err = validateHandSummary(hand); err != nil {
						break
					}
				}
			}
		}
	case FaceOperationHandGet:
		var v HandGetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateHandSummary(v.Hand)
		}
	case FaceOperationHandSelect:
		var v HandSelectResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = requireFields(v.ConversationID, "conversation_id", v.ActiveHand, "active_hand")
		}
	case FaceOperationPathComplete:
		var v PathCompleteResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validatePathCompleteResult(v)
		}
	case FaceOperationSkillList:
		var v SkillListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateSkillListResult(v)
		}
	case FaceOperationRunGet:
		var v RunGetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateRemoteRunSummary(v.Run, false)
		}
	case FaceOperationTaskList:
		var v TaskListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			if v.Tasks == nil {
				err = fmt.Errorf("tasks is required")
			} else if len(v.Tasks) > MaxFaceTaskListLimit {
				err = fmt.Errorf("tasks exceeds %d items", MaxFaceTaskListLimit)
			} else {
				for i, task := range v.Tasks {
					if err = validateTaskSummary(task); err != nil {
						break
					}
					if i > 0 && !taskSummaryBefore(v.Tasks[i-1], task) {
						err = fmt.Errorf("tasks must be sorted by updated_at and task_id descending")
						break
					}
				}
			}
		}
	case FaceOperationTaskGet:
		var v TaskGetResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateTaskSummary(v.Task)
		}
	case FaceOperationTaskLog:
		var v TaskLogResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateTaskLogResult(v)
		}
	case FaceOperationToolOutputRead:
		var v ToolOutputPage
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateToolOutputPage(v)
		}
	case FaceOperationToolOutputList:
		var v FaceToolOutputListResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceToolOutputListResult(v)
		}
	case FaceOperationTaskCancel:
		var v FaceTaskCancelResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			switch v.Outcome {
			case string(TaskCancelCancelled), string(TaskCancelAlreadyDone), string(TaskCancelUnknownTask), string(TaskCancelFailed):
				err = validateTaskSummary(v.Task)
			default:
				err = fmt.Errorf("unknown task cancel outcome %q", v.Outcome)
			}
		}
	case FaceOperationTaskResult:
		var v TaskResultResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = requireFields(v.TaskID, "task_id")
		}
		if err == nil && v.Blocks == nil {
			err = fmt.Errorf("blocks is required")
		}
		if err == nil {
			err = validateToolResultBlocks(v.Blocks)
		}
	case FaceOperationConversationCompact:
		var v FaceCompactResult
		err = decodeFacePayload(data, &v)
		if err == nil {
			err = validateFaceCompactResult(v)
		}
	case FaceOperationCompactStatus:
		var v FaceCompactStatus
		err = requireJSONFields(data,
			"enabled", "automatic", "operation_state", "summary_id", "covered_from_seq", "covered_to_seq",
			"last_seq", "message_count", "context_message_count", "summary_node_count", "summary_storage_bytes",
			"summary_bytes", "source_estimated_tokens", "summary_estimated_tokens", "compression_ratio",
			"generation_mode", "candidate_generation_mode", "configured_summary_provider_id", "configured_summary_model_id",
			"active_summary_provider_id", "active_summary_model_id", "estimated_tokens", "input_budget",
			"reserved_output_tokens", "high_limit", "low_target", "compressible_from_seq", "compressible_to_seq",
			"retained_from_seq", "retained_to_seq", "pending", "pending_attempt", "pending_not_before",
			"summary_input_budget", "required_summary_input_estimated_tokens", "context_version", "projection_version",
			"policy_version", "profile", "active_projection_version", "active_policy_version", "active_profile",
			"compact_degraded", "blocker", "warnings")
		if err == nil {
			err = decodeFacePayload(data, &v)
		}
		if err == nil {
			err = validateFaceCompactStatus(v)
		}
	default:
		return fmt.Errorf("operation %q has no structured result data", operation)
	}
	if err != nil {
		return fmt.Errorf("validate %s result data: %w", operation, err)
	}
	return nil
}

func validateConversationSummary(v ConversationSummary) error {
	if err := requireFields(v.ConversationID, "conversation_id", v.Name, "name", v.Mode, "mode"); err != nil {
		return err
	}
	if !validOptionalLabel(v.ProjectID) {
		return fmt.Errorf("invalid project_id")
	}
	if v.MessageCount < 0 || v.UpdatedAt.IsZero() {
		return fmt.Errorf("message_count and updated_at are invalid")
	}
	return nil
}

func validateFaceCapabilities(v FaceCapabilitiesResult) error {
	if v.Revision < 3 || v.Revision > FaceProtocolRevision {
		return fmt.Errorf("revision must be between 3 and %d", FaceProtocolRevision)
	}
	if err := requireFields(v.Identity.ID, "identity.id", v.Identity.Label, "identity.label"); err != nil {
		return err
	}
	if err := ValidateFaceScopes(v.Identity.Scopes); err != nil {
		return fmt.Errorf("identity.scopes: %w", err)
	}
	if v.Identity.Profile != FaceProfileObserver && v.Identity.Profile != FaceProfileOperator {
		return fmt.Errorf("unknown identity profile %q", v.Identity.Profile)
	}
	if v.Features == nil {
		return fmt.Errorf("features is required")
	}
	seen := make(map[FaceFeature]struct{}, len(v.Features))
	for _, feature := range v.Features {
		if !validFaceFeature(feature) {
			return fmt.Errorf("unknown feature %q", feature)
		}
		if _, ok := seen[feature]; ok {
			return fmt.Errorf("features must not contain duplicate values")
		}
		seen[feature] = struct{}{}
	}
	if _, hasApprovals := seen[FaceFeatureDelegationApprovals]; hasApprovals {
		if _, hasDelegations := seen[FaceFeatureDelegations]; !hasDelegations {
			return fmt.Errorf("delegation_approvals.v1 requires delegations.v1")
		}
	}
	if _, hasApprovalState := seen[FaceFeatureDelegationApprovalState]; hasApprovalState {
		if _, hasApprovals := seen[FaceFeatureDelegationApprovals]; !hasApprovals {
			return fmt.Errorf("delegation_approval_state.v1 requires delegation_approvals.v1")
		}
	}
	if _, hasRuleReports := seen[FaceFeatureRuleReports]; hasRuleReports {
		if _, hasReports := seen[FaceFeatureReports]; !hasReports {
			return fmt.Errorf("rule_reports.v1 requires reports.v1")
		}
	}
	if _, hasRuleAnalysis := seen[FaceFeatureRuleAnalysis]; hasRuleAnalysis {
		_, hasRuleReports := seen[FaceFeatureRuleReports]
		_, hasDelegations := seen[FaceFeatureDelegations]
		if !hasRuleReports || !hasDelegations {
			return fmt.Errorf("rule_analysis.v1 requires rule_reports.v1 and delegations.v1")
		}
	}
	if _, hasWork := seen[FaceFeatureWork]; hasWork {
		if _, hasReports := seen[FaceFeatureReports]; !hasReports {
			return fmt.Errorf("work.v1 requires reports.v1")
		}
	}
	if _, hasWorkControl := seen[FaceFeatureWorkControl]; hasWorkControl {
		if _, hasWork := seen[FaceFeatureWork]; !hasWork {
			return fmt.Errorf("work_control.v1 requires work.v1")
		}
	}
	if _, hasWorkCancel := seen[FaceFeatureWorkCancel]; hasWorkCancel {
		if _, hasWorkControl := seen[FaceFeatureWorkControl]; !hasWorkControl {
			return fmt.Errorf("work_cancel.v1 requires work_control.v1")
		}
	}
	limits := v.Limits
	_, artifacts := seen[FaceFeatureArtifacts]
	if artifacts && limits.MaxArtifactBytes <= 0 || !artifacts && limits.MaxArtifactBytes != 0 {
		return fmt.Errorf("max_artifact_bytes must be positive when artifacts.v1 is enabled and absent otherwise")
	}
	streamBytes, streamChunks := MaxFaceChatStreamBytes, MaxFaceChatStreamChunks
	if _, thinking := seen[FaceFeatureChatThinking]; thinking {
		streamBytes += MaxFaceThinkingStreamBytes
		streamChunks = MaxFaceThinkingStreamChunks
	}
	if limits.MaxChatContentBytes != MaxFaceChatContentBytes || limits.MaxChatDeltaBytes != MaxFaceChatDeltaBytes ||
		limits.MaxChatStreamBytes != streamBytes || limits.MaxChatStreamChunks != streamChunks ||
		limits.MaxMessageListLimit != MaxFaceMessageListLimit || limits.MaxToolArgsBytes != MaxFaceToolArgsBytes ||
		limits.MaxToolOutputBytes != MaxFaceToolOutputBytes {
		return fmt.Errorf("limits do not match protocol constants")
	}
	return nil
}

func validateAcceptedFeatures(features []string) error {
	if len(features) > MaxFaceAcceptFeatures {
		return fmt.Errorf("accept_features exceeds %d items", MaxFaceAcceptFeatures)
	}
	seen := make(map[string]struct{}, len(features))
	for _, feature := range features {
		if !validOpenFeature(feature) {
			return fmt.Errorf("invalid accepted feature %q", feature)
		}
		if _, ok := seen[feature]; ok {
			return fmt.Errorf("accept_features must not contain duplicate values")
		}
		seen[feature] = struct{}{}
	}
	return nil
}

func validOpenFeature(feature string) bool {
	if len(feature) == 0 || len(feature) > MaxFaceFeatureBytes || !isLowerFeatureAlphaNum(feature[0]) {
		return false
	}
	for index := 1; index < len(feature); index++ {
		char := feature[index]
		if isLowerFeatureAlphaNum(char) || char == '_' || char == '.' || char == '-' {
			continue
		}
		return false
	}
	return true
}

func isLowerFeatureAlphaNum(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= '0' && char <= '9'
}

func validateFaceCompactTarget(target FaceCompactTarget) error {
	switch target.Mode {
	case FaceCompactTargetDefault, FaceCompactTargetRebase:
		if target.Ratio != nil || target.KeepMessages != nil {
			return fmt.Errorf("%s target must not contain target-specific fields", target.Mode)
		}
	case FaceCompactTargetRatio:
		if target.Ratio == nil || target.KeepMessages != nil || math.IsNaN(*target.Ratio) || math.IsInf(*target.Ratio, 0) || *target.Ratio < .20 || *target.Ratio >= .95 {
			return fmt.Errorf("ratio target requires ratio between 0.20 and 0.95")
		}
	case FaceCompactTargetKeep:
		if target.KeepMessages == nil || target.Ratio != nil || *target.KeepMessages < 1 || *target.KeepMessages > 10_000 {
			return fmt.Errorf("keep_messages target requires a value between 1 and 10000")
		}
	default:
		return fmt.Errorf("unknown compact target mode %q", target.Mode)
	}
	return nil
}

func validateFaceCompactResult(v FaceCompactResult) error {
	if err := requireFields(v.SummaryID, "summary_id"); err != nil {
		return err
	}
	if v.FromSeq != 1 || v.ToSeq < v.FromSeq || v.BeforeEstimatedTokens < 0 || v.AfterEstimatedTokens < 0 ||
		v.RetainedFromSeq < 0 || v.RetainedToSeq < 0 || v.ContextVersion == 0 || !validCompactGenerationMode(v.GenerationMode, false) {
		return fmt.Errorf("compact result range, estimates, mode or context version is invalid")
	}
	if (v.RetainedFromSeq == 0) != (v.RetainedToSeq == 0) || v.RetainedFromSeq > 0 && (v.RetainedFromSeq != v.ToSeq+1 || v.RetainedToSeq < v.RetainedFromSeq) {
		return fmt.Errorf("retained range is invalid")
	}
	tokenVariant := v.TargetTokens != nil || v.TargetMet != nil
	keepVariant := v.RequestedKeepMessages != nil || v.RetainedMessageCount != nil || v.SafetyRetainedExtra != nil || v.CapacityRetainedExtra != nil
	if tokenVariant == keepVariant {
		return fmt.Errorf("compact result requires exactly one target result variant")
	}
	if tokenVariant {
		if v.TargetTokens == nil || v.TargetMet == nil || *v.TargetTokens < 0 {
			return fmt.Errorf("token target result is incomplete")
		}
		return nil
	}
	if v.RequestedKeepMessages == nil || v.RetainedMessageCount == nil || v.SafetyRetainedExtra == nil || v.CapacityRetainedExtra == nil ||
		*v.RequestedKeepMessages < 1 || *v.RetainedMessageCount < 0 || *v.SafetyRetainedExtra < 0 || *v.CapacityRetainedExtra < 0 ||
		*v.RetainedMessageCount != *v.RequestedKeepMessages+*v.SafetyRetainedExtra+*v.CapacityRetainedExtra {
		return fmt.Errorf("keep target result is invalid")
	}
	return nil
}

func validateFaceCompactStatus(v FaceCompactStatus) error {
	if !validCompactOperationState(v.OperationState) || v.LastSeq < 0 || v.MessageCount < 0 || v.ContextMessageCount < 0 ||
		v.ContextMessageCount > v.MessageCount || v.SummaryNodeCount < 0 || v.SummaryStorageBytes < 0 || v.SummaryBytes < 0 ||
		v.SourceEstimatedTokens < 0 || v.SummaryEstimatedTokens < 0 || math.IsNaN(v.CompressionRatio) || math.IsInf(v.CompressionRatio, 0) || v.CompressionRatio < 0 ||
		v.EstimatedTokens < 0 || v.InputBudget < 0 || v.ReservedOutputTokens < 0 || v.HighLimit < 0 || v.LowTarget < 0 ||
		v.PendingAttempt < 0 || v.PendingNotBefore < 0 || v.SummaryInputBudget < 0 || v.RequiredSummaryInputEstimatedTokens < 0 {
		return fmt.Errorf("compact status contains invalid numeric or operation values")
	}
	if !validCompactGenerationMode(v.GenerationMode, true) || !validCompactGenerationMode(v.CandidateGenerationMode, true) {
		return fmt.Errorf("compact status contains an unknown generation mode")
	}
	if (v.SummaryID == "") != (v.CoveredFromSeq == 0 && v.CoveredToSeq == 0) || v.SummaryID != "" && (v.CoveredFromSeq != 1 || v.CoveredToSeq < 1 || v.SummaryBytes < 1) {
		return fmt.Errorf("active compact summary fields are inconsistent")
	}
	if !validOptionalSeqRange(v.CompressibleFromSeq, v.CompressibleToSeq) || !validOptionalSeqRange(v.RetainedFromSeq, v.RetainedToSeq) {
		return fmt.Errorf("compact candidate ranges are invalid")
	}
	if !v.Pending && (v.PendingAttempt != 0 || v.PendingNotBefore != 0) {
		return fmt.Errorf("compact pending fields are inconsistent")
	}
	if v.Blocker != "" && !validCompactErrorCode(v.Blocker) {
		return fmt.Errorf("unknown compact blocker %q", v.Blocker)
	}
	if v.Warnings == nil {
		return fmt.Errorf("warnings is required")
	}
	seenWarnings := make(map[string]struct{}, len(v.Warnings))
	previous := ""
	for _, warning := range v.Warnings {
		switch warning {
		case "shared_summary_model", "summary_node_count_high", "summary_storage_high":
		default:
			return fmt.Errorf("unknown compact warning %q", warning)
		}
		if _, ok := seenWarnings[warning]; ok || previous > warning {
			return fmt.Errorf("compact warnings must be unique and sorted")
		}
		seenWarnings[warning], previous = struct{}{}, warning
	}
	return nil
}

func validOptionalSeqRange(from, to int) bool {
	return from == 0 && to == 0 || from > 0 && to >= from
}

func validCompactOperationState(state string) bool {
	switch state {
	case "idle", "chat_preparing", "compacting_for_chat", "chat_running", "compacting_manual", "compacting_auto", "mutating_context":
		return true
	default:
		return false
	}
}

func validCompactGenerationMode(mode FaceCompactGenerationMode, allowEmpty bool) bool {
	return allowEmpty && mode == "" || mode == FaceCompactGenerationFull || mode == FaceCompactGenerationIncremental || mode == FaceCompactGenerationRebase
}

func validateChatReceiptGetResult(v ChatReceiptGetResult) error {
	if err := requireFields(v.TargetRequestID, "target_request_id"); err != nil {
		return err
	}
	if v.HistorySeq < 0 || (v.State == FaceChatReceiptTerminal) != (v.Result != nil) {
		return fmt.Errorf("invalid Chat receipt result or history_seq")
	}
	if v.State == FaceChatReceiptUnknown && v.ChatID != "" {
		return fmt.Errorf("unknown Chat receipt cannot contain chat_id")
	}
	switch v.State {
	case FaceChatReceiptActive, FaceChatReceiptInterrupted, FaceChatReceiptUnknown:
		if v.HistorySeq != 0 {
			return fmt.Errorf("Chat receipt state %q cannot contain history_seq", v.State)
		}
	case FaceChatReceiptHistoryCommitted:
		if v.HistorySeq == 0 {
			return fmt.Errorf("committed Chat history requires history_seq")
		}
	case FaceChatReceiptExpired:
	case FaceChatReceiptTerminal:
		result := v.Result
		if result.RequestID != v.TargetRequestID || result.ChatID != v.ChatID || result.ConversationID == "" || !validFaceResultStatus(result.Status) ||
			(result.ErrorCode != "" && !validFaceErrorCode(result.ErrorCode)) || len(result.Data) != 0 ||
			(result.Status == FaceResultSucceeded && v.HistorySeq == 0) {
			return fmt.Errorf("invalid Chat receipt terminal result")
		}
		return validateFaceResult(*result)
	default:
		return fmt.Errorf("unknown Chat receipt state %q", v.State)
	}
	return nil
}

func validateChatStreamGetResult(v ChatStreamGetResult) error {
	if err := requireFields(v.TargetRequestID, "target_request_id"); err != nil {
		return err
	}
	if v.LastSeq < 0 || v.LastSeq > MaxFaceThinkingStreamChunks {
		return fmt.Errorf("last_seq is outside the stream limit")
	}
	if v.Responses == nil {
		return fmt.Errorf("responses is required")
	}
	totalBytes, thinkingBytes := 0, 0
	for i, response := range v.Responses {
		if response.ResponseIndex != i+1 {
			return fmt.Errorf("responses must have contiguous response_index values")
		}
		if !utf8.ValidString(response.Content) {
			return fmt.Errorf("response content must be valid UTF-8")
		}
		if len(response.Thinking) > MaxFaceReasoningBytes || !utf8.ValidString(response.Thinking) {
			return fmt.Errorf("response thinking exceeds the UTF-8 limit")
		}
		thinkingBytes += len(response.Thinking)
		if thinkingBytes > MaxFaceThinkingStreamBytes {
			return fmt.Errorf("responses exceed thinking stream byte limit")
		}
		totalBytes += len(response.Content)
		if totalBytes > MaxFaceChatStreamBytes {
			return fmt.Errorf("responses exceed %d bytes", MaxFaceChatStreamBytes)
		}
	}
	if v.Terminal {
		if !validFaceResultStatus(v.Status) {
			return fmt.Errorf("terminal stream requires status")
		}
	} else if v.Status != "" {
		return fmt.Errorf("active stream must not contain status")
	}
	return nil
}

func validateConversationMessagesResult(v ConversationMessagesResult) error {
	if v.Messages == nil {
		return fmt.Errorf("messages is required")
	}
	if len(v.Messages) > MaxFaceMessageListLimit {
		return fmt.Errorf("messages exceeds %d items", MaxFaceMessageListLimit)
	}
	for i, message := range v.Messages {
		if err := validateFaceMessage(message); err != nil {
			return err
		}
		if i > 0 && v.Messages[i-1].Seq >= message.Seq {
			return fmt.Errorf("messages must be sorted by seq ascending")
		}
	}
	if v.NextBeforeSeq < 0 {
		return fmt.Errorf("next_before_seq must not be negative")
	}
	if v.HasMore {
		if len(v.Messages) == 0 || v.NextBeforeSeq != v.Messages[0].Seq {
			return fmt.Errorf("has_more requires next_before_seq at the oldest returned message")
		}
	} else if v.NextBeforeSeq != 0 {
		return fmt.Errorf("next_before_seq requires has_more")
	}
	return nil
}

func validateFaceMessage(v FaceMessage) error {
	if len(v.ReasoningContent) > MaxFaceReasoningBytes || !utf8.ValidString(v.ReasoningContent) ||
		(v.ReasoningContent != "" && v.Role != "assistant") {
		return fmt.Errorf("invalid message reasoning_content")
	}
	if v.Aborted && v.Role != "assistant" {
		return fmt.Errorf("aborted flag is only valid for assistant messages")
	}
	if v.ID <= 0 || v.Seq <= 0 || v.CreatedAt.IsZero() {
		return fmt.Errorf("message id, seq and created_at are required")
	}
	switch v.Role {
	case "system", "user", "assistant", "tool":
	default:
		return fmt.Errorf("unknown message role %q", v.Role)
	}
	if !utf8.ValidString(v.Content) {
		return fmt.Errorf("message content must be valid UTF-8")
	}
	return nil
}

func validateHandSummary(v HandSummary) error {
	if err := requireFields(v.HandID, "hand_id", v.Hostname, "hostname", v.OS, "os", v.Arch, "arch"); err != nil {
		return err
	}
	if !v.Connected {
		return fmt.Errorf("hand must be connected")
	}
	if v.Sandbox != nil {
		if err := validateSandboxInfo(*v.Sandbox); err != nil {
			return fmt.Errorf("hand.sandbox: %w", err)
		}
	}
	return nil
}

func validateSandboxInfo(v SandboxInfo) error {
	switch v.Mode {
	case "auto", "read-only", "workspace-write", "danger-full-access":
	default:
		return fmt.Errorf("unknown sandbox mode %q", v.Mode)
	}
	switch v.Backend {
	case "bwrap", "seatbelt", "none":
	default:
		return fmt.Errorf("unknown sandbox backend %q", v.Backend)
	}
	return nil
}

func validateRemoteRunSummary(v RemoteRunSummary, activeOnly bool) error {
	if err := requireFields(v.RunID, "run_id", v.RequestID, "request_id", v.HandID, "hand_id", v.Tool, "tool"); err != nil {
		return err
	}
	if !validRunStatus(v.Status) {
		return fmt.Errorf("unknown run status %q", v.Status)
	}
	if activeOnly && IsTerminalRunStatus(v.Status) {
		return fmt.Errorf("active run must have a non-terminal status")
	}
	if IsTerminalRunStatus(v.Status) != (v.FinishedAt != nil) {
		return fmt.Errorf("finished_at must be set exactly for terminal status")
	}
	if v.DurationMs < 0 || v.CreatedAt.IsZero() {
		return fmt.Errorf("duration and created_at are invalid")
	}
	if v.FinishedAt != nil && v.FinishedAt.Before(v.CreatedAt) {
		return fmt.Errorf("finished_at must not precede created_at")
	}
	return nil
}

func validateConversationSnapshot(v ConversationSnapshot) error {
	if !validOptionalLabel(v.ProjectID) {
		return fmt.Errorf("invalid project_id")
	}
	if v.Usage != nil {
		if err := validateFaceSessionUsage(*v.Usage); err != nil {
			return fmt.Errorf("snapshot.usage: %w", err)
		}
	}
	if !ValidFaceReasoningEffort(v.ReasoningEffort) || v.ContextWindow < 0 {
		return fmt.Errorf("invalid snapshot model settings")
	}
	if err := requireFields(v.ConversationID, "snapshot.conversation_id", v.Name, "snapshot.name", v.Mode, "snapshot.mode"); err != nil {
		return err
	}
	if v.Messages == nil || v.PendingChats == nil || v.PendingApprovals == nil || v.ActiveRuns == nil || v.Tasks == nil {
		return fmt.Errorf("snapshot collections are required")
	}
	if v.History != nil {
		if v.History.NextBeforeSeq != 0 && (len(v.Messages) == 0 || v.History.NextBeforeSeq != v.Messages[0].Seq) {
			return fmt.Errorf("snapshot next_before_seq must identify the oldest returned message")
		}
		if v.History.ToolNextCursor != "" && len(v.ToolHistory) == 0 {
			return fmt.Errorf("snapshot tool cursor requires tool history")
		}
	}
	for index, projection := range v.ToolHistory {
		if err := validateToolHistoryProjection(projection); err != nil {
			return fmt.Errorf("snapshot.tool_history[%d]: %w", index, err)
		}
		if index > 0 && v.ToolHistory[index-1].CreatedAt.After(projection.CreatedAt) {
			return fmt.Errorf("snapshot.tool_history must be sorted")
		}
	}
	if v.SnapshotVersion < 1 {
		return fmt.Errorf("snapshot.snapshot_version must be positive")
	}
	if v.TaskHistoryLimit < 0 || v.TaskHistoryLimit > MaxFaceTaskHistoryLimit {
		return fmt.Errorf("snapshot.task_history_limit must be between 0 and %d", MaxFaceTaskHistoryLimit)
	}
	for i, message := range v.Messages {
		if err := validateFaceMessage(message); err != nil {
			return err
		}
		if i > 0 && v.Messages[i-1].Seq >= message.Seq {
			return fmt.Errorf("snapshot messages must be sorted by seq ascending")
		}
	}
	for _, chat := range v.PendingChats {
		if err := requireFields(chat.RequestID, "pending_chats.request_id"); err != nil || chat.StartedAt.IsZero() {
			if err != nil {
				return err
			}
			return fmt.Errorf("pending_chats.started_at is required")
		}
	}
	for _, approval := range v.PendingApprovals {
		if err := validateApprovalRequest(approval); err != nil {
			return err
		}
	}
	for _, run := range v.ActiveRuns {
		if err := validateRemoteRunSummary(run, true); err != nil {
			return fmt.Errorf("active_runs: %w", err)
		}
	}
	terminalTasks := 0
	for _, task := range v.Tasks {
		if err := validateTaskSummary(task); err != nil {
			return err
		}
		if task.ConversationID != v.ConversationID {
			return fmt.Errorf("task conversation_id must match snapshot conversation_id")
		}
		if IsTerminalTaskStatus(task.Status) {
			terminalTasks++
		}
	}
	if terminalTasks > v.TaskHistoryLimit {
		return fmt.Errorf("terminal tasks exceed task_history_limit")
	}
	if v.TaskHistoryTruncated && v.TaskHistoryLimit > 0 && terminalTasks != v.TaskHistoryLimit {
		return fmt.Errorf("truncated task history must fill task_history_limit")
	}
	return nil
}

func validateToolHistoryProjection(v ToolHistoryProjection) error {
	if err := requireFields(v.RequestID, "request_id", v.Tool, "tool", v.ArgsDigest, "args_digest"); err != nil {
		return err
	}
	if v.Ordinal <= 0 || v.CreatedAt.IsZero() || !validFaceDetailMode(v.DetailMode) {
		return fmt.Errorf("ordinal, detail_mode and created_at are invalid")
	}
	if v.ArgsBytes < 0 || v.OutputBytes < 0 || v.OutputBytes > 0 && v.OutputDigest == "" {
		return fmt.Errorf("argument or output metadata is invalid")
	}
	if v.Complete != (v.CompletedAt != nil) {
		return fmt.Errorf("completed_at must be present exactly for complete projections")
	}
	if v.Args != nil {
		if v.ProjectionVersion != FaceToolDisplayProjectionVersion || v.Args.ProjectionVersion != v.ProjectionVersion ||
			v.ArgsBytes != v.Args.Bytes || v.ArgsTruncated != v.Args.Truncated || !containsAllWarnings(v.ScanWarnings, v.Args.Warnings) {
			return fmt.Errorf("args projection version is invalid")
		}
		if err := validateToolArgsView(*v.Args); err != nil {
			return err
		}
	}
	if v.Result != nil {
		if !v.Complete || v.ProjectionVersion != FaceToolDisplayProjectionVersion ||
			v.OutputBytes != v.Result.OutputBytes || v.OutputDigest != v.Result.Digest ||
			v.Truncated != v.Result.Truncated || !containsAllWarnings(v.ScanWarnings, v.Result.Warnings) {
			return fmt.Errorf("result requires a complete versioned projection")
		}
		if err := validateToolOutputView(*v.Result); err != nil {
			return err
		}
	}
	if v.Args == nil && v.Result == nil && v.ProjectionVersion != "" {
		return fmt.Errorf("projection version requires args or result")
	}
	return nil
}

func containsAllWarnings(all, subset []string) bool {
	for _, warning := range subset {
		if !slices.Contains(all, warning) {
			return false
		}
	}
	return true
}

func taskSummaryBefore(previous, current TaskSummary) bool {
	if previous.UpdatedAt.Equal(current.UpdatedAt) {
		return previous.TaskID > current.TaskID
	}
	return previous.UpdatedAt.After(current.UpdatedAt)
}

func validateTaskSummary(v TaskSummary) error {
	if err := requireFields(v.TaskID, "task_id", v.ConversationID, "conversation_id", v.HandID, "hand_id", v.Tool, "tool", v.ArgsDigest, "args_digest"); err != nil {
		return err
	}
	if !validTaskStatus(v.Status) {
		return fmt.Errorf("unknown task status %q", v.Status)
	}
	if !validFaceDetailMode(v.DetailMode) {
		return fmt.Errorf("unknown task detail mode %q", v.DetailMode)
	}
	if v.CreatedAt.IsZero() || v.UpdatedAt.IsZero() {
		return fmt.Errorf("created_at and updated_at are required")
	}
	if v.UpdatedAt.Before(v.CreatedAt) {
		return fmt.Errorf("updated_at must not precede created_at")
	}
	if v.StartedAt != nil && v.StartedAt.Before(v.CreatedAt) {
		return fmt.Errorf("started_at must not precede created_at")
	}
	if IsTerminalTaskStatus(v.Status) != (v.FinishedAt != nil) {
		return fmt.Errorf("finished_at must be set exactly for terminal status")
	}
	if v.FinishedAt != nil {
		if v.FinishedAt.Before(v.CreatedAt) || (v.StartedAt != nil && v.FinishedAt.Before(*v.StartedAt)) || v.UpdatedAt.Before(*v.FinishedAt) {
			return fmt.Errorf("finished_at is inconsistent with task timestamps")
		}
	}
	if v.LogBytes < 0 {
		return fmt.Errorf("log_bytes must not be negative")
	}
	wantCode := taskStatusErrorCode(v.Status)
	if v.ErrorCode != wantCode {
		return fmt.Errorf("status %q requires error_code %q", v.Status, wantCode)
	}
	if v.ErrorCode == "" && v.Error != "" {
		return fmt.Errorf("error requires error_code")
	}
	return nil
}

func taskStatusErrorCode(status TaskStatus) FaceErrorCode {
	switch status {
	case TaskFailed:
		return FaceErrorTaskFailed
	case TaskCancelled:
		return FaceErrorTaskCancelled
	case TaskTimedOut:
		return FaceErrorTaskTimedOut
	case TaskLost:
		return FaceErrorTaskLost
	default:
		return ""
	}
}

func validateTaskLogResult(v TaskLogResult) error {
	if err := requireFields(v.TaskID, "task_id"); err != nil {
		return err
	}
	if v.Offset < 0 {
		return fmt.Errorf("offset must not be negative")
	}
	if v.Data == nil {
		return fmt.Errorf("task log data is required")
	}
	if len(v.Data) > MaxTaskLogResponseBytes {
		return fmt.Errorf("task log data exceeds %d bytes", MaxTaskLogResponseBytes)
	}
	dataBytes := v.DataBytes
	if dataBytes < len(v.Data) || dataBytes > MaxTaskLogResponseBytes || len(v.Data) > 0 && dataBytes != len(v.Data) {
		return fmt.Errorf("task log data_bytes is invalid")
	}
	if !validSHA256Digest(v.Digest) {
		return fmt.Errorf("task log digest is required")
	}
	if v.Offset > math.MaxInt64-int64(dataBytes) {
		return fmt.Errorf("next_offset overflows int64")
	}
	if v.NextOffset != v.Offset+int64(dataBytes) {
		return fmt.Errorf("next_offset must equal offset plus data byte count")
	}
	return nil
}

func validateFaceEvent(v FaceEvent) error {
	if v.EventSeq <= 0 {
		return fmt.Errorf("event_seq must be positive")
	}
	if !validFaceEventType(v.Type) {
		return fmt.Errorf("unknown event type %q", v.Type)
	}
	if err := requireFields(v.Source, "source", v.Message, "message"); err != nil {
		return err
	}
	if !validFaceEventLevel(v.Level) {
		return fmt.Errorf("unknown event level %q", v.Level)
	}
	if v.Timestamp.IsZero() {
		return fmt.Errorf("timestamp is required")
	}
	if len(v.Data) == 0 {
		return fmt.Errorf("data is required")
	}
	if err := validateFaceEventCorrelation(v); err != nil {
		return err
	}

	switch v.Type {
	case FaceEventChatUsage:
		var data ChatUsageEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireJSONFields(v.Data, "request_id", "turn", "cumulative", "turns"); err != nil {
			return err
		}
		if err := validateEventRequestID(v, data.RequestID); err != nil {
			return err
		}
		if data.ContextWindow < 0 || data.Turns <= 0 {
			return fmt.Errorf("invalid usage event")
		}
		return validateFaceSessionUsage(FaceSessionUsage{LastTurn: data.Turn, Cumulative: data.Cumulative, Turns: data.Turns})
	case FaceEventChatSteered:
		var data FaceChatSteered
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := validateEventRequestID(v, data.RequestID); err != nil {
			return err
		}
		appliedAt, err := time.Parse(time.RFC3339Nano, data.AppliedAt)
		if !utf8.Valid(v.Data) || data.ConversationID != v.ConversationID || !validFaceSteerID(data.SteerID) ||
			!validFaceSteerContent(data.Content) || data.MessageSeq < 0 || err != nil || appliedAt.IsZero() {
			return fmt.Errorf("invalid Chat steered event data")
		}
		return nil
	case FaceEventChatStarted:
		var data ChatStartedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		return validateEventRequestID(v, data.RequestID)
	case FaceEventChatToolCalled:
		var data ChatToolCalledEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireFields(data.Tool, "data.tool", data.ArgsDigest, "data.args_digest"); err != nil {
			return err
		}
		if data.ArgsBytes < 0 {
			return fmt.Errorf("data.args_bytes must not be negative")
		}
		if data.Args != nil {
			if data.ProjectionVersion != FaceToolDisplayProjectionVersion || data.Args.ProjectionVersion != data.ProjectionVersion ||
				data.ArgsBytes != data.Args.Bytes || data.ArgsTruncated != data.Args.Truncated ||
				!slices.Equal(data.ScanWarnings, data.Args.Warnings) {
				return fmt.Errorf("data projection version is required and must match")
			}
			if err := validateToolArgsView(*data.Args); err != nil {
				return fmt.Errorf("data.args: %w", err)
			}
		} else if data.ProjectionVersion != "" {
			return fmt.Errorf("data projection version requires args")
		}
		return validateEventRequestID(v, data.RequestID)
	case FaceEventChatToolCompleted:
		var data ChatToolCompletedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireFields(data.Tool, "data.tool"); err != nil {
			return err
		}
		if data.OutputBytes < 0 || data.OutputBytes > 0 && data.OutputDigest == "" {
			return fmt.Errorf("data output metadata is invalid")
		}
		if data.Result != nil {
			if data.ProjectionVersion != FaceToolDisplayProjectionVersion || data.OutputBytes != data.Result.OutputBytes ||
				data.OutputDigest != data.Result.Digest || data.Truncated != data.Result.Truncated ||
				!slices.Equal(data.ScanWarnings, data.Result.Warnings) {
				return fmt.Errorf("data projection version is required")
			}
			if err := validateToolOutputView(*data.Result); err != nil {
				return fmt.Errorf("data.result: %w", err)
			}
		} else if data.ProjectionVersion != "" {
			return fmt.Errorf("data projection version requires result")
		}
		return validateEventRequestID(v, data.RequestID)
	case FaceEventChatCompleted:
		var data ChatCompletedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		return validateEventRequestID(v, data.RequestID)
	case FaceEventChatFailed:
		var data ChatFailedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireFields(data.RequestID, "data.request_id"); err != nil {
			return err
		}
		if data.RequestID != v.RequestID {
			return fmt.Errorf("data.request_id must match request_id")
		}
		if !validFaceErrorCode(data.Code) {
			return fmt.Errorf("unknown error code %q", data.Code)
		}
	case FaceEventChatCancelled:
		var data ChatCancelledEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		return validateEventRequestID(v, data.RequestID)
	case FaceEventApprovalRequested:
		var data ApprovalRequestedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := validateApprovalRequest(data); err != nil {
			return err
		}
		if data.ConversationID != v.ConversationID || data.RequestID != v.RequestID {
			return fmt.Errorf("approval data correlation must match event correlation")
		}
	case FaceEventApprovalResolved:
		var data ApprovalResolvedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireFields(data.ApprovalID, "data.approval_id", data.Actor, "data.actor"); err != nil {
			return err
		}
		if !validFaceApprovalDecision(data.Decision) {
			return fmt.Errorf("unknown approval decision %q", data.Decision)
		}
		if data.Delegation != nil {
			if data.Decision != FaceApprovalDenyOnce && data.Decision != FaceApprovalAllowOnce {
				return fmt.Errorf("delegation approval requires a one-time decision")
			}
			return validateDelegationApprovalBinding(*data.Delegation)
		}
	case FaceEventRemoteRunChanged:
		var data RemoteRunChangedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireFields(data.RunID, "data.run_id", data.HandID, "data.hand_id", data.Tool, "data.tool"); err != nil {
			return err
		}
		if !validRunStatus(data.Status) {
			return fmt.Errorf("unknown run status %q", data.Status)
		}
		if data.DurationMs < 0 {
			return fmt.Errorf("data.duration_ms must not be negative")
		}
	case FaceEventHandConnected:
		var data HandConnectedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		return requireFields(data.HandID, "data.hand_id", data.Hostname, "data.hostname", data.OS, "data.os", data.Arch, "data.arch")
	case FaceEventHandDisconnected:
		var data HandDisconnectedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		return requireFields(data.HandID, "data.hand_id")
	case FaceEventConversationChanged:
		var data ConversationChangedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := requireFields(data.ConversationID, "data.conversation_id"); err != nil {
			return err
		}
		if data.ConversationID != v.ConversationID {
			return fmt.Errorf("data.conversation_id must match conversation_id")
		}
		if data.SnapshotVersion < 1 {
			return fmt.Errorf("data.snapshot_version must be positive")
		}
	case FaceEventReportChanged:
		var data FaceReportChangedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		return validateFaceReportChanged(data)
	case FaceEventArtifactReady:
		var data FaceArtifactReadyEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if data.ConversationID != v.ConversationID {
			return fmt.Errorf("data.conversation_id must match conversation_id")
		}
		return validateArtifactRef(data)
	case FaceEventDelegationChanged:
		var data FaceDelegationChangedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if !validFaceReportID(data.DelegationID, MaxFaceReportIDBytes) || data.Version < 1 {
			return fmt.Errorf("invalid delegation change data")
		}
	case FaceEventTaskChanged:
		var data TaskChangedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if err := validateTaskSummary(data); err != nil {
			return err
		}
		if data.ConversationID != v.ConversationID {
			return fmt.Errorf("data.conversation_id must match conversation_id")
		}
	case FaceEventCompactRequested:
		var data CompactRequestedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if !validCompactTrigger(data.Trigger) {
			return fmt.Errorf("unknown compact trigger %q", data.Trigger)
		}
	case FaceEventCompactStarted:
		var data CompactStartedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if !validCompactTrigger(data.Trigger) || data.FromSeq != 1 || data.ToSeq < data.FromSeq ||
			!validCompactGenerationMode(data.GenerationMode, false) || !validSHA256Digest(data.SourceDigest) || data.Attempt < 1 {
			return fmt.Errorf("compact started data is invalid")
		}
	case FaceEventCompactCompleted:
		var data CompactCompletedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if !validCompactTrigger(data.Trigger) || data.SummaryID == "" || data.FromSeq != 1 || data.ToSeq < data.FromSeq ||
			data.BeforeEstimatedTokens < 0 || data.AfterEstimatedTokens < 0 || data.SummaryBytes < 1 ||
			!validSHA256Digest(data.SourceDigest) || data.DurationMS < 0 || data.ContextVersion < 1 {
			return fmt.Errorf("compact completed data is invalid")
		}
	case FaceEventCompactFailed:
		if err := requireJSONFields(v.Data, "trigger", "reason", "duration_ms", "retry_scheduled"); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		var data CompactFailedEventData
		if err := decodeFacePayload(v.Data, &data); err != nil {
			return fmt.Errorf("data: %w", err)
		}
		if !validCompactTrigger(data.Trigger) || !validCompactErrorCode(data.Reason) || data.DurationMS < 0 {
			return fmt.Errorf("compact failed data is invalid")
		}
		hasRange := data.FromSeq != nil || data.ToSeq != nil || data.SourceDigest != ""
		if hasRange && (data.FromSeq == nil || data.ToSeq == nil || *data.FromSeq != 1 || *data.ToSeq < *data.FromSeq || !validSHA256Digest(data.SourceDigest)) {
			return fmt.Errorf("compact failed source fields are incomplete")
		}
		if data.RetryScheduled {
			if data.Reason != FaceErrorCompactRateLimited || data.PendingAttempt == nil || data.RetryNotBefore == nil || *data.PendingAttempt < 0 || *data.RetryNotBefore < 1 {
				return fmt.Errorf("compact failed retry fields are invalid")
			}
		} else if data.PendingAttempt != nil || data.RetryNotBefore != nil {
			return fmt.Errorf("compact failed retry fields require retry_scheduled")
		}
	}
	return nil
}

func validateFaceChatDelta(v FaceChatDelta) error {
	if err := requireFields(v.ConversationID, "conversation_id", v.RequestID, "request_id", v.Delta, "delta"); err != nil {
		return err
	}
	if v.ResponseIndex <= 0 || v.Seq <= 0 || v.Seq > MaxFaceThinkingStreamChunks || v.Offset < 0 {
		return fmt.Errorf("response_index, seq or offset is invalid")
	}
	if !utf8.ValidString(v.Delta) || len(v.Delta) > MaxFaceChatDeltaBytes {
		return fmt.Errorf("delta must be valid UTF-8 and at most %d bytes", MaxFaceChatDeltaBytes)
	}
	limit := MaxFaceChatStreamBytes
	switch v.Kind {
	case "", "text":
	case "thinking":
		limit = MaxFaceReasoningBytes
	default:
		return fmt.Errorf("invalid Chat delta kind")
	}
	if v.Offset > int64(limit-len(v.Delta)) {
		return fmt.Errorf("delta exceeds stream byte limit")
	}
	return nil
}

func validateFaceChatStreamEnd(v FaceChatStreamEnd) error {
	if err := requireFields(v.ConversationID, "conversation_id", v.RequestID, "request_id"); err != nil {
		return err
	}
	if v.LastSeq < 0 || v.LastSeq > MaxFaceThinkingStreamChunks || v.ResponseCount < 0 {
		return fmt.Errorf("last_seq or response_count is invalid")
	}
	if !validFaceResultStatus(v.Status) {
		return fmt.Errorf("unknown result status %q", v.Status)
	}
	if v.Complete != (v.Status == FaceResultSucceeded) {
		return fmt.Errorf("complete must match succeeded status")
	}
	return nil
}

func validateFaceRunProgress(v FaceRunProgress) error {
	if err := requireFields(v.ConversationID, "conversation_id", v.RunID, "run_id"); err != nil {
		return err
	}
	return ValidateRPCProgress(RPCProgress{RunID: v.RunID, Seq: v.Seq, Kind: v.Kind, Data: v.Data})
}

func validateFaceChatToolProgress(v FaceChatToolProgress) error {
	if err := requireFields(v.ConversationID, "conversation_id", v.RequestID, "request_id", v.Tool, "tool", v.Kind, "kind"); err != nil {
		return err
	}
	if v.Seq <= 0 || v.Data == "" || v.Kind != "stdout" && v.Kind != "stderr" ||
		!utf8.ValidString(v.Data) || len(v.Data) > MaxFaceChatDeltaBytes {
		return fmt.Errorf("tool progress sequence or data is invalid")
	}
	return nil
}

func validateToolArgsView(v ToolArgsView) error {
	if v.ProjectionVersion != FaceToolDisplayProjectionVersion || v.Fields == nil || v.Bytes < 0 {
		return fmt.Errorf("projection version, fields or byte count is invalid")
	}
	for name, field := range v.Fields {
		if name == "" || !validToolDisplayState(field.State) || field.Bytes < 0 {
			return fmt.Errorf("invalid field %q", name)
		}
		switch field.State {
		case ToolDisplayShow:
			if field.Preview != "" || field.Truncated {
				return fmt.Errorf("show field %q contains preview metadata", name)
			}
		case ToolDisplayMask:
			masked, ok := field.Value.(string)
			if !ok || masked != "[masked]" || field.Preview != "" || field.Truncated {
				return fmt.Errorf("mask field %q is not fixed", name)
			}
		case ToolDisplayHide:
			if field.Value != nil || field.Preview != "" || field.Truncated {
				return fmt.Errorf("hide field %q contains display data", name)
			}
		case ToolDisplayPreview:
			if field.Value != nil {
				return fmt.Errorf("preview field %q is invalid", name)
			}
		}
	}
	return nil
}

func validateToolOutputView(v ToolOutputView) error {
	if !validSHA256Digest(v.Digest) || v.OutputBytes < v.StdoutBytes+v.StderrBytes {
		return fmt.Errorf("output digest or byte totals are invalid")
	}
	if v.StdoutBytes < 0 || v.StderrBytes < 0 || v.OutputBytes < 0 ||
		!utf8.ValidString(v.Stdout) || !utf8.ValidString(v.Stderr) {
		return fmt.Errorf("output byte count or UTF-8 is invalid")
	}
	if err := validateToolResultBlocks(v.Blocks); err != nil {
		return err
	}
	retained := len(v.Stdout) + len(v.Stderr)
	for _, block := range v.Blocks {
		retained += len(block.Content)
	}
	if retained > MaxFaceToolOutputBytes {
		return fmt.Errorf("retained output exceeds %d bytes", MaxFaceToolOutputBytes)
	}
	return nil
}

func validateToolResultBlocks(blocks []ToolResultBlock) error {
	if len(blocks) > MaxFaceResultBlocks {
		return fmt.Errorf("result blocks exceeds %d items", MaxFaceResultBlocks)
	}
	for _, block := range blocks {
		if err := validateToolResultBlockMetadata(block); err != nil {
			return err
		}
		switch block.Kind {
		case ToolResultBlockDiff:
		case ToolResultBlockFileList:
			var entries []PathCandidate
			if err := decodeFacePayload(json.RawMessage(block.Content), &entries); err != nil || entries == nil || len(entries) > 200 {
				return fmt.Errorf("invalid file list block")
			}
			if err := validatePathCompleteResult(PathCompleteResult{HandID: "projection", Candidates: entries}); err != nil {
				return fmt.Errorf("invalid file list block: %w", err)
			}
		case ToolResultBlockArtifact:
			if block.Truncated {
				return fmt.Errorf("artifact block cannot be truncated")
			}
			var ref ArtifactRef
			if err := decodeFacePayload(json.RawMessage(block.Content), &ref); err != nil {
				return fmt.Errorf("invalid artifact block: %w", err)
			}
			if err := validateArtifactRef(ref); err != nil {
				return fmt.Errorf("invalid artifact block: %w", err)
			}
		default:
			return fmt.Errorf("invalid result block kind")
		}
	}
	return nil
}

func validateToolResultBlockMetadata(block ToolResultBlock) error {
	if block.Bytes < len(block.Content) || block.Bytes > MaxFaceToolOutputBytes ||
		len(block.Title) > 1024 || !utf8.ValidString(block.Title) || !utf8.ValidString(block.Content) {
		return fmt.Errorf("invalid result block")
	}
	if block.Bytes > len(block.Content) && !block.Truncated {
		return fmt.Errorf("result block truncation metadata is invalid")
	}
	for _, warning := range block.Warnings {
		if warning == "" || len(warning) > 1024 || !utf8.ValidString(warning) {
			return fmt.Errorf("invalid result block warning")
		}
	}
	return nil
}

func validToolDisplayState(state ToolDisplayState) bool {
	switch state {
	case ToolDisplayShow, ToolDisplayMask, ToolDisplayHide, ToolDisplayPreview:
		return true
	default:
		return false
	}
}

func validateEventRequestID(v FaceEvent, requestID string) error {
	if err := requireFields(requestID, "data.request_id"); err != nil {
		return err
	}
	if requestID != v.RequestID {
		return fmt.Errorf("data.request_id must match request_id")
	}
	return nil
}

func validateFaceEventCorrelation(v FaceEvent) error {
	switch v.Type {
	case FaceEventChatUsage, FaceEventChatStarted, FaceEventChatSteered, FaceEventChatToolCalled, FaceEventChatToolCompleted,
		FaceEventChatCompleted, FaceEventChatFailed, FaceEventChatCancelled:
		return requireFields(v.ConversationID, "conversation_id", v.RequestID, "request_id")
	case FaceEventApprovalRequested, FaceEventApprovalResolved:
		return requireFields(v.ConversationID, "conversation_id")
	case FaceEventRemoteRunChanged, FaceEventTaskChanged, FaceEventConversationChanged, FaceEventReportChanged, FaceEventDelegationChanged, FaceEventArtifactReady:
		return requireFields(v.ConversationID, "conversation_id")
	case FaceEventCompactRequested, FaceEventCompactStarted, FaceEventCompactCompleted, FaceEventCompactFailed:
		return requireFields(v.ConversationID, "conversation_id", v.RequestID, "request_id")
	case FaceEventHandConnected, FaceEventHandDisconnected:
		if v.ConversationID != "" || v.RequestID != "" {
			return fmt.Errorf("Hand lifecycle event must not contain conversation_id or request_id")
		}
	}
	return nil
}

func validateApprovalRequest(v ApprovalRequest) error {
	if v.TargetNode != "" && (!validFaceReportID(v.TargetNode, 512) || v.RunID == "" || v.Delegation != nil) {
		return fmt.Errorf("invalid target node for approval")
	}
	if err := requireFields(v.ApprovalID, "approval_id", v.ConversationID, "conversation_id", v.Tool, "tool", v.Reason, "reason", v.ArgsDigest, "args_digest"); err != nil {
		return err
	}
	if v.ExpiresAt.IsZero() {
		return fmt.Errorf("expires_at is required")
	}
	if len(v.Reason) > MaxFaceApprovalReasonBytes {
		return fmt.Errorf("approval reason exceeds %d bytes", MaxFaceApprovalReasonBytes)
	}
	if v.Delegation != nil {
		if !validFaceReportID(v.RequestID, MaxFaceReportIDBytes) || !validSHA256Digest(v.ArgsDigest) {
			return fmt.Errorf("delegation approval requires a request ID and SHA-256 argument digest")
		}
		if err := validateDelegationApprovalBinding(*v.Delegation); err != nil {
			return err
		}
	}
	if v.Args != nil {
		if v.ProjectionVersion != FaceToolDisplayProjectionVersion || v.Args.ProjectionVersion != v.ProjectionVersion ||
			v.ArgsBytes != v.Args.Bytes || v.ArgsTruncated != v.Args.Truncated || !slices.Equal(v.ScanWarnings, v.Args.Warnings) {
			return fmt.Errorf("approval projection version is required and must match")
		}
		if err := validateToolArgsView(*v.Args); err != nil {
			return fmt.Errorf("approval args: %w", err)
		}
	} else if v.ProjectionVersion != "" {
		return fmt.Errorf("approval projection version requires args")
	}
	return nil
}

func validFaceErrorCode(code FaceErrorCode) bool {
	switch code {
	case FaceErrorToolOutputNotFound, FaceErrorDelegationNotFound, FaceErrorArtifactNotFound:
		return true
	case FaceErrorInvalidRequest, FaceErrorUnauthorized, FaceErrorForbidden,
		FaceErrorConversationNotFound, FaceErrorConflict, FaceErrorRequestConflict, FaceErrorRequestInProgress,
		FaceErrorApprovalNotFound, FaceErrorApprovalExpired, FaceErrorRunNotFound,
		FaceErrorHandNotFound, FaceErrorTaskFailed, FaceErrorTaskCancelled, FaceErrorTaskTimedOut,
		FaceErrorTaskLost, FaceErrorTaskStale, FaceErrorTaskNotFound, FaceErrorHandOffline,
		FaceErrorLogUnavailable, FaceErrorBusy, FaceErrorRateLimited, FaceErrorCancelled, FaceErrorTimeout, FaceErrorInternal:
		return true
	case FaceErrorCompactUnavailable, FaceErrorNothingToCompact, FaceErrorCompactTarget,
		FaceErrorCompactIncrement, FaceErrorCompactRebase, FaceErrorCompactTimeout,
		FaceErrorCompactRateLimited, FaceErrorCompactProvider, FaceErrorCompactResponse,
		FaceErrorCompactConflict, FaceErrorContextLimit, FaceErrorCompactRepair,
		FaceErrorCompactIntegrity, FaceErrorCompactVersion:
		return true
	default:
		return false
	}
}

func validFaceScope(scope FaceScope) bool {
	switch scope {
	case FaceScopeChat, FaceScopeSessionsRead, FaceScopeSessionsWrite, FaceScopeRunsRead,
		FaceScopeRunsCancel, FaceScopeRunsOutput, FaceScopeApprove, FaceScopeHandsRead, FaceScopeHandsManage, FaceScopeSecretsManage, FaceScopeTasksRead,
		FaceScopeTasksCancel, FaceScopePathsComplete, FaceScopeSkillsUse, FaceScopeRulesManage, FaceScopeModelsManage:
		return true
	default:
		return false
	}
}

func validFaceFeature(feature FaceFeature) bool {
	switch feature {
	case FaceFeatureProjects, FaceFeatureSettings, FaceFeatureChatUsage, FaceFeatureChatSteer, FaceFeatureModels, FaceFeatureChatThinking, FaceFeatureChatStream, FaceFeatureChatStreamResume, FaceFeatureChatReceipts, FaceFeatureChatCorrelation, FaceFeatureRunProgress, FaceFeatureMessagePaging, FaceFeatureHistoryPaging,
		FaceFeatureContextCompaction, FaceFeatureToolVisibility, FaceFeatureHandSelection, FaceFeatureHandsManage, FaceFeatureSecrets,
		FaceFeatureChatAbortRetention, FaceFeatureHandSandbox,
		FaceFeaturePathCompletion, FaceFeatureSkillReferences, FaceFeatureToolResultBlocks, FaceFeatureTaskResults, FaceFeatureReports, FaceFeatureArtifacts,
		FaceFeatureToolOutput, FaceFeatureDelegations, FaceFeatureDelegationApprovals, FaceFeatureDelegationApprovalState,
		FaceFeatureRuleReports, FaceFeatureRuleAnalysis, FaceFeatureWork, FaceFeatureWorkControl, FaceFeatureWorkCancel:
		return true
	default:
		return false
	}
}

func validFaceTransientType(typ FaceTransientType) bool {
	switch typ {
	case FaceTransientChatDelta, FaceTransientRunProgress:
		return true
	case FaceTransientChatToolProgress:
		return true
	default:
		return false
	}
}

func validFaceResultStatus(status FaceResultStatus) bool {
	switch status {
	case FaceResultSucceeded, FaceResultFailed, FaceResultCancelled, FaceResultTimedOut:
		return true
	default:
		return false
	}
}

func validFaceApprovalDecision(decision FaceApprovalDecision) bool {
	switch decision {
	case FaceApprovalAllowOnce, FaceApprovalDenyOnce, FaceApprovalAllowSession, FaceApprovalDenySession:
		return true
	default:
		return false
	}
}

func validFaceEventType(typ FaceEventType) bool {
	switch typ {
	case FaceEventChatUsage, FaceEventChatStarted, FaceEventChatSteered, FaceEventChatToolCalled, FaceEventChatToolCompleted,
		FaceEventChatCompleted, FaceEventChatFailed, FaceEventChatCancelled,
		FaceEventApprovalRequested, FaceEventApprovalResolved, FaceEventRemoteRunChanged,
		FaceEventHandConnected, FaceEventHandDisconnected, FaceEventConversationChanged,
		FaceEventTaskChanged, FaceEventReportChanged, FaceEventDelegationChanged, FaceEventArtifactReady, FaceEventCompactRequested, FaceEventCompactStarted,
		FaceEventCompactCompleted, FaceEventCompactFailed:
		return true
	default:
		return false
	}
}

func validFaceEventLevel(level FaceEventLevel) bool {
	switch level {
	case FaceEventLevelInfo, FaceEventLevelWarn, FaceEventLevelError:
		return true
	default:
		return false
	}
}

func validFaceOperation(operation FaceOperation) bool {
	switch operation {
	case FaceOperationProjectList, FaceOperationProjectUpsert, FaceOperationProjectDelete, FaceOperationSettingsGet, FaceOperationSettingsSet:
		return true
	case FaceOperationModelList, FaceOperationProviderUpsert, FaceOperationProviderDelete, FaceOperationProviderTest, FaceOperationProviderModels,
		FaceOperationModelUpsert, FaceOperationModelDelete, FaceOperationModelDefaultSet, FaceOperationConversationSettingsSet,
		FaceOperationChat, FaceOperationChatCancel, FaceOperationChatSteer, FaceOperationConversationList,
		FaceOperationChatStreamGet, FaceOperationChatReceiptGet, FaceOperationCapabilitiesGet,
		FaceOperationConversationCreate, FaceOperationConversationSnapshot,
		FaceOperationConversationRename, FaceOperationConversationMessages, FaceOperationConversationToolHistory, FaceOperationReportList, FaceOperationSubscribe, FaceOperationApprovalResolve,
		FaceOperationRunGet, FaceOperationRunCancel, FaceOperationHandList, FaceOperationHandGet,
		FaceOperationHandSelect, FaceOperationHandCredentialList, FaceOperationHandAdd, FaceOperationHandRemove,
		FaceOperationSecretList, FaceOperationSecretUpsert, FaceOperationSecretVerify, FaceOperationSecretDelete,
		FaceOperationPathComplete, FaceOperationSkillList,
		FaceOperationTaskList, FaceOperationTaskGet, FaceOperationTaskLog, FaceOperationTaskCancel, FaceOperationTaskResult,
		FaceOperationDelegationList, FaceOperationDelegationGet, FaceOperationDelegationCancel, FaceOperationRuleAnalysisSet,
		FaceOperationWorkCreate, FaceOperationWorkGet, FaceOperationWorkTakeover, FaceOperationWorkResume, FaceOperationWorkCancel, FaceOperationWorkList,
		FaceOperationToolOutputRead, FaceOperationToolOutputList, FaceOperationArtifactList, FaceOperationArtifactGet, FaceOperationArtifactDelete,
		FaceOperationConversationCompact, FaceOperationCompactStatus:
		return true
	default:
		return false
	}
}

func validCompactTrigger(trigger FaceCompactTrigger) bool {
	return trigger == FaceCompactTriggerManual || trigger == FaceCompactTriggerAutomatic
}

func validCompactErrorCode(code FaceErrorCode) bool {
	switch code {
	case FaceErrorCompactUnavailable, FaceErrorNothingToCompact, FaceErrorCompactTarget,
		FaceErrorCompactIncrement, FaceErrorCompactRebase, FaceErrorCompactTimeout,
		FaceErrorCompactRateLimited, FaceErrorCompactProvider, FaceErrorCompactResponse,
		FaceErrorCompactConflict, FaceErrorContextLimit, FaceErrorCompactRepair,
		FaceErrorCompactIntegrity, FaceErrorCompactVersion, FaceErrorInternal:
		return true
	default:
		return false
	}
}

func validSHA256Digest(value string) bool {
	if len(value) != len("sha256:")+64 || value[:len("sha256:")] != "sha256:" {
		return false
	}
	for _, char := range value[len("sha256:"):] {
		if char < '0' || char > '9' && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

func validRunStatus(status RunStatus) bool {
	switch status {
	case RunCreated, RunApproved, RunSent, RunAccepted, RunRunning, RunSucceeded,
		RunFailed, RunRejected, RunCancelRequested, RunCancelled, RunTimedOut, RunLost:
		return true
	default:
		return false
	}
}
