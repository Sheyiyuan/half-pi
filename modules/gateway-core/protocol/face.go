package protocol

import (
	"encoding/json"
	"time"
)

const (
	// FaceProtocolRevision 是注册后 Face 应用协议的当前修订号。
	FaceProtocolRevision = 4
	// FaceToolDisplayProjectionVersion 是工具参数与结果展示投影的当前版本。
	FaceToolDisplayProjectionVersion = "tool-display.v1"
	// DefaultFaceMessageListLimit 是会话消息分页的默认大小。
	DefaultFaceMessageListLimit = 100
	// MaxFaceMessageListLimit 是会话消息分页的最大大小。
	MaxFaceMessageListLimit = 500
	// MaxFaceChatContentBytes 限制单次 Face Chat 输入的 UTF-8 字节数。
	MaxFaceChatContentBytes = 256 << 10
	// MaxFaceSteerIDBytes 限制插话及其目标请求标识符的 UTF-8 字节数。
	MaxFaceSteerIDBytes = 128
	// MaxFaceChatDeltaBytes 限制单条 Chat 增量的 UTF-8 字节数。
	MaxFaceChatDeltaBytes = 4 << 10
	// MaxFaceChatStreamBytes 限制单个 Chat 可恢复文本的总字节数。
	MaxFaceChatStreamBytes = 2 << 20
	// MaxFaceReasoningBytes 限制每条历史或流响应的思考文本。
	MaxFaceReasoningBytes = 128 << 10
	// MaxFaceThinkingStreamBytes 限制整个 Chat 的思考恢复缓存。
	MaxFaceThinkingStreamBytes = 512 << 10
	// MaxFaceThinkingStreamChunks 限制协商思考能力后整个双通道流的增量数量。
	MaxFaceThinkingStreamChunks = 2 * MaxFaceChatStreamChunks
	// MaxFaceChatStreamChunks 限制单个 Chat 的聚合增量数量。
	MaxFaceChatStreamChunks = 2048
	// MaxFaceToolArgsBytes 限制透明工具参数投影保留的 UTF-8 字节数。
	MaxFaceToolArgsBytes = MaxFaceChatContentBytes
	// MaxFaceToolOutputBytes 限制透明工具结果投影保留的输出字节数。
	MaxFaceToolOutputBytes = 1 << 20
	// MaxFaceAcceptFeatures 限制一次 capabilities 协商的开放 feature 数量。
	MaxFaceAcceptFeatures = 64
	// MaxFaceFeatureBytes 限制开放 feature 名称的 ASCII 字节数。
	MaxFaceFeatureBytes = 64
	// DefaultFaceTaskListLimit 是 Face 任务列表的默认分页大小。
	DefaultFaceTaskListLimit = 50
	// MaxFaceTaskListLimit 是 Face 任务列表的最大分页大小。
	MaxFaceTaskListLimit = 200
	// DefaultFaceTaskHistoryLimit 是快照默认包含的终态任务数量。
	DefaultFaceTaskHistoryLimit = 50
	// MaxFaceTaskHistoryLimit 是快照可包含的终态任务硬上限。
	MaxFaceTaskHistoryLimit = 500
	// MaxFacePathReferences 限制单次 Chat 的唯一 Hand 路径引用数量。
	MaxFacePathReferences = 32
	// MaxFaceSkillReferences 限制单次 Chat 显式激活的唯一 Skill 数量。
	MaxFaceSkillReferences = 4
	// MaxFaceSkillBytes 限制单次 Chat 激活的 Skill 正文总量。
	MaxFaceSkillBytes = 256 << 10
	// MaxFacePathCandidates 限制一次路径补全返回的候选数。
	MaxFacePathCandidates = 50
	// MaxFaceResultBlocks 限制单个工具结果携带的语义块数量。
	MaxFaceResultBlocks = 8
)

const (
	TypeFaceChat = "face.chat"
	// TypeFaceChatSteer 标识 Mid-turn Steer 命令。
	TypeFaceChatSteer            = "face.chat.steer"
	TypeFaceChatCancel           = "face.chat.cancel"
	TypeFaceChatStreamGet        = "face.chat.stream.get"
	TypeFaceChatReceiptGet       = "face.chat.receipt.get"
	TypeFaceCapabilitiesGet      = "face.capabilities.get"
	TypeFaceConversationList     = "face.conversation.list"
	TypeFaceConversationCreate   = "face.conversation.create"
	TypeFaceConversationSnapshot = "face.conversation.snapshot"
	TypeFaceConversationRename   = "face.conversation.rename"
	TypeFaceConversationMessages = "face.conversation.messages"
	TypeFaceConversationCompact  = "face.conversation.compact"
	TypeFaceCompactStatus        = "face.conversation.compact.status"
	TypeFaceSubscribe            = "face.subscribe"
	TypeFaceApprovalResolve      = "face.approval.resolve"
	TypeFaceRunGet               = "face.run.get"
	TypeFaceRunCancel            = "face.run.cancel"
	TypeFaceHandList             = "face.hand.list"
	TypeFaceHandGet              = "face.hand.get"
	TypeFaceHandSelect           = "face.hand.select"
	// TypeFaceHandCredentialList 请求列出已注册的 Hand 凭据及在线状态。
	TypeFaceHandCredentialList = "face.hand.credentials.list"
	// TypeFaceHandAdd 请求创建新的 Hand 凭据。
	TypeFaceHandAdd = "face.hand.add"
	// TypeFaceHandRemove 请求撤销指定的 Hand 凭据。
	TypeFaceHandRemove = "face.hand.remove"
	// TypeFaceSecretList 请求列出保险箱密钥元数据（不含明文）。
	TypeFaceSecretList = "face.secret.list"
	// TypeFaceSecretUpsert 请求写入或轮换保险箱密钥。
	TypeFaceSecretUpsert = "face.secret.upsert"
	// TypeFaceSecretVerify 请求核验保险箱密钥候选值。
	TypeFaceSecretVerify = "face.secret.verify"
	// TypeFaceSecretDelete 请求删除指定保险箱密钥。
	TypeFaceSecretDelete = "face.secret.delete"
	TypeFacePathComplete = "face.path.complete"
	TypeFaceSkillList    = "face.skill.list"
	TypeFaceTaskList     = "face.task.list"
	TypeFaceTaskGet      = "face.task.get"
	TypeFaceTaskLog      = "face.task.log"
	TypeFaceTaskCancel   = "face.task.cancel"
	TypeFaceTaskResult   = "face.task.result"

	TypeFaceAccepted = "face.accepted"
	TypeFaceResult   = "face.result"
	TypeFaceError    = "face.error"
	TypeFaceSnapshot = "face.snapshot"
	TypeFaceEvent    = "face.event"

	TypeFaceChatDelta        = "face.chat.delta"
	TypeFaceChatStreamEnd    = "face.chat.stream.end"
	TypeFaceRunProgress      = "face.run.progress"
	TypeFaceChatToolProgress = "face.chat.tool.progress"
)

// FaceScope 是 Face 身份可被授予的权限。
type FaceScope string

const (
	FaceScopeModelsManage  FaceScope = "face:models:manage"
	FaceScopeChat          FaceScope = "face:chat"
	FaceScopeSessionsRead  FaceScope = "face:sessions:read"
	FaceScopeSessionsWrite FaceScope = "face:sessions:write"
	FaceScopeRunsRead      FaceScope = "face:runs:read"
	FaceScopeRunsCancel    FaceScope = "face:runs:cancel"
	FaceScopeRunsOutput    FaceScope = "face:runs:output"
	FaceScopeApprove       FaceScope = "face:approve"
	FaceScopeHandsRead     FaceScope = "face:hands:read"
	// FaceScopeHandsManage 允许 Face 列出、创建和撤销 Hand 凭据。
	FaceScopeHandsManage FaceScope = "face:hands:manage"
	// FaceScopeSecretsManage 允许 Face 列出、写入、核验和删除保险箱密钥元数据与凭据。
	FaceScopeSecretsManage FaceScope = "face:secrets:manage"
	FaceScopeTasksRead     FaceScope = "face:tasks:read"
	FaceScopeTasksCancel   FaceScope = "face:tasks:cancel"
	FaceScopePathsComplete FaceScope = "face:paths:complete"
	FaceScopeSkillsUse     FaceScope = "face:skills:use"
)

// FaceFeature 是 Mind 声明支持的可选 Face 应用能力。
type FaceFeature string

const (
	FaceFeatureModels            FaceFeature = "models.v1"
	FaceFeatureChatThinking      FaceFeature = "chat_thinking.v1"
	FaceFeatureChatStream        FaceFeature = "chat_stream.v1"
	FaceFeatureChatStreamResume  FaceFeature = "chat_stream_resume.v1"
	FaceFeatureChatReceipts      FaceFeature = "chat_receipts.v1"
	FaceFeatureChatCorrelation   FaceFeature = "chat_correlation.v1"
	FaceFeatureRunProgress       FaceFeature = "run_progress.v1"
	FaceFeatureMessagePaging     FaceFeature = "message_pagination.v1"
	FaceFeatureContextCompaction FaceFeature = "context_compaction.v1"
	FaceFeatureToolVisibility    FaceFeature = "tool_visibility.v1"
	FaceFeatureHandSelection     FaceFeature = "hand_selection.v1"
	FaceFeaturePathCompletion    FaceFeature = "path_completion.v1"
	FaceFeatureSkillReferences   FaceFeature = "skill_refs.v1"
	FaceFeatureToolResultBlocks  FaceFeature = "tool_result_blocks.v1"
	FaceFeatureTaskResults       FaceFeature = "task_results.v1"
	// FaceFeatureChatAbortRetention 协商历史消息的中断标记。
	FaceFeatureChatAbortRetention FaceFeature = "chat_abort_retention.v1"
	// FaceFeatureHandSandbox 协商 Hand 摘要的沙箱状态。
	FaceFeatureHandSandbox FaceFeature = "hand_sandbox.v1"
	// FaceFeatureArtifacts 协商会话产物查询、下载和变更事件。
	FaceFeatureArtifacts FaceFeature = "artifacts.v1"
	// FaceFeatureHandsManage 协商 Hand 凭据管理能力。
	FaceFeatureHandsManage FaceFeature = "hands_manage.v1"
	// FaceFeatureSecrets 协商保险箱密钥只写管理能力。
	FaceFeatureSecrets FaceFeature = "secrets.v1"
)

// FaceProfile 是凭据的用户角色。observer 永远不能请求透明工具详情。
type FaceProfile string

const (
	FaceProfileObserver FaceProfile = "observer"
	FaceProfileOperator FaceProfile = "operator"
)

// FaceDetailMode 是连接协商的工具详情视图。
type FaceDetailMode string

const (
	FaceDetailModeTransparent FaceDetailMode = "transparent"
	FaceDetailModeSummary     FaceDetailMode = "summary"
)

// ToolDisplayState 描述单个参数字段的展示状态。
type ToolDisplayState string

const (
	ToolDisplayShow    ToolDisplayState = "show"
	ToolDisplayMask    ToolDisplayState = "mask"
	ToolDisplayHide    ToolDisplayState = "hide"
	ToolDisplayPreview ToolDisplayState = "preview"
)

// FaceTransientType 是必须显式订阅的非权威增量类型。
type FaceTransientType string

const (
	FaceTransientChatDelta        FaceTransientType = "chat.delta"
	FaceTransientRunProgress      FaceTransientType = "run.progress"
	FaceTransientChatToolProgress FaceTransientType = "chat.tool.progress"
)

// FaceIdentity 是通过鉴权的 Face 身份及其权限集合。
type FaceIdentity struct {
	ID      string      `json:"id"`
	Label   string      `json:"label"`
	Scopes  []FaceScope `json:"scopes"`
	Profile FaceProfile `json:"profile,omitempty"`
}

// FaceErrorCode 是 Face 协议的稳定错误码。
type FaceErrorCode string

const (
	FaceErrorInvalidRequest       FaceErrorCode = "invalid_request"
	FaceErrorUnauthorized         FaceErrorCode = "unauthorized"
	FaceErrorForbidden            FaceErrorCode = "forbidden"
	FaceErrorConversationNotFound FaceErrorCode = "conversation_not_found"
	FaceErrorConflict             FaceErrorCode = "conflict"
	FaceErrorRequestConflict      FaceErrorCode = "request_conflict"
	FaceErrorRequestInProgress    FaceErrorCode = "request_in_progress"
	FaceErrorApprovalNotFound     FaceErrorCode = "approval_not_found"
	FaceErrorApprovalExpired      FaceErrorCode = "approval_expired"
	FaceErrorRunNotFound          FaceErrorCode = "run_not_found"
	FaceErrorHandNotFound         FaceErrorCode = "hand_not_found"
	FaceErrorTaskFailed           FaceErrorCode = "task_failed"
	FaceErrorTaskCancelled        FaceErrorCode = "task_cancelled"
	FaceErrorTaskTimedOut         FaceErrorCode = "task_timed_out"
	FaceErrorTaskLost             FaceErrorCode = "task_lost"
	FaceErrorTaskStale            FaceErrorCode = "task_stale"
	FaceErrorTaskNotFound         FaceErrorCode = "task_not_found"
	FaceErrorHandOffline          FaceErrorCode = "hand_offline"
	FaceErrorLogUnavailable       FaceErrorCode = "log_unavailable"
	FaceErrorBusy                 FaceErrorCode = "busy"
	FaceErrorRateLimited          FaceErrorCode = "rate_limited"
	FaceErrorCancelled            FaceErrorCode = "cancelled"
	FaceErrorTimeout              FaceErrorCode = "timeout"
	FaceErrorInternal             FaceErrorCode = "internal_error"
	FaceErrorCompactUnavailable   FaceErrorCode = "compact_unavailable"
	FaceErrorNothingToCompact     FaceErrorCode = "nothing_to_compact"
	FaceErrorCompactTarget        FaceErrorCode = "compact_target_unreachable"
	FaceErrorCompactIncrement     FaceErrorCode = "compact_increment_too_large"
	FaceErrorCompactRebase        FaceErrorCode = "compact_rebase_too_large"
	FaceErrorCompactTimeout       FaceErrorCode = "compact_timeout"
	FaceErrorCompactRateLimited   FaceErrorCode = "compact_rate_limited"
	FaceErrorCompactProvider      FaceErrorCode = "compact_provider_error"
	FaceErrorCompactResponse      FaceErrorCode = "compact_invalid_response"
	FaceErrorCompactConflict      FaceErrorCode = "compact_conflict"
	FaceErrorContextLimit         FaceErrorCode = "context_limit"
	FaceErrorCompactRepair        FaceErrorCode = "compact_repair_required"
	FaceErrorCompactIntegrity     FaceErrorCode = "compact_integrity_error"
	FaceErrorCompactVersion       FaceErrorCode = "compact_unsupported_version"
)

// FaceResultStatus 是已接受请求的终态。
type FaceResultStatus string

const (
	FaceResultSucceeded FaceResultStatus = "succeeded"
	FaceResultFailed    FaceResultStatus = "failed"
	FaceResultCancelled FaceResultStatus = "cancelled"
	FaceResultTimedOut  FaceResultStatus = "timed_out"
)

// FaceApprovalDecision 是 Face 对审批请求的裁决。
type FaceApprovalDecision string

const (
	// MaxFaceApprovalReasonBytes 限制审批请求和裁决原因的 UTF-8 字节数。
	MaxFaceApprovalReasonBytes = 1024

	FaceApprovalAllowOnce    FaceApprovalDecision = "allow_once"
	FaceApprovalDenyOnce     FaceApprovalDecision = "deny_once"
	FaceApprovalAllowSession FaceApprovalDecision = "allow_session"
	FaceApprovalDenySession  FaceApprovalDecision = "deny_session"
)

// FaceEventType 是可订阅的稳定业务事件类型。
type FaceEventType string

const (
	// FaceEventChatSteered 表示插话已写入会话历史。
	FaceEventChatSteered         FaceEventType = "chat.steered"
	FaceEventChatStarted         FaceEventType = "chat.started"
	FaceEventChatToolCalled      FaceEventType = "chat.tool_called"
	FaceEventChatToolCompleted   FaceEventType = "chat.tool_completed"
	FaceEventChatCompleted       FaceEventType = "chat.completed"
	FaceEventChatFailed          FaceEventType = "chat.failed"
	FaceEventChatCancelled       FaceEventType = "chat.cancelled"
	FaceEventApprovalRequested   FaceEventType = "approval.requested"
	FaceEventApprovalResolved    FaceEventType = "approval.resolved"
	FaceEventRemoteRunChanged    FaceEventType = "remote_run.changed"
	FaceEventHandConnected       FaceEventType = "hand.connected"
	FaceEventHandDisconnected    FaceEventType = "hand.disconnected"
	FaceEventConversationChanged FaceEventType = "conversation.changed"
	FaceEventTaskChanged         FaceEventType = "task.changed"
	FaceEventCompactRequested    FaceEventType = "compact.requested"
	FaceEventCompactStarted      FaceEventType = "compact.started"
	FaceEventCompactCompleted    FaceEventType = "compact.completed"
	FaceEventCompactFailed       FaceEventType = "compact.failed"
)

// FaceEventLevel 是 Face 事件的严重级别。
type FaceEventLevel string

const (
	FaceEventLevelInfo  FaceEventLevel = "info"
	FaceEventLevelWarn  FaceEventLevel = "warn"
	FaceEventLevelError FaceEventLevel = "error"
)

// FaceOperation 标识 accepted 响应接受的操作。
type FaceOperation string

const (
	FaceOperationChat FaceOperation = "chat"
	// FaceOperationChatSteer 标识插话命令的接纳与结果。
	FaceOperationChatSteer            FaceOperation = "chat.steer"
	FaceOperationChatCancel           FaceOperation = "chat.cancel"
	FaceOperationChatStreamGet        FaceOperation = "chat.stream.get"
	FaceOperationChatReceiptGet       FaceOperation = "chat.receipt.get"
	FaceOperationCapabilitiesGet      FaceOperation = "capabilities.get"
	FaceOperationConversationList     FaceOperation = "conversation.list"
	FaceOperationConversationCreate   FaceOperation = "conversation.create"
	FaceOperationConversationSnapshot FaceOperation = "conversation.snapshot"
	FaceOperationConversationRename   FaceOperation = "conversation.rename"
	FaceOperationConversationMessages FaceOperation = "conversation.messages"
	FaceOperationSubscribe            FaceOperation = "subscribe"
	FaceOperationApprovalResolve      FaceOperation = "approval.resolve"
	FaceOperationRunGet               FaceOperation = "run.get"
	FaceOperationRunCancel            FaceOperation = "run.cancel"
	FaceOperationHandList             FaceOperation = "hand.list"
	FaceOperationHandGet              FaceOperation = "hand.get"
	FaceOperationHandSelect           FaceOperation = "hand.select"
	// FaceOperationHandCredentialList 标识列出 Hand 凭据的操作。
	FaceOperationHandCredentialList FaceOperation = "hand.credentials.list"
	// FaceOperationHandAdd 标识创建 Hand 凭据的操作。
	FaceOperationHandAdd FaceOperation = "hand.add"
	// FaceOperationHandRemove 标识撤销 Hand 凭据的操作。
	FaceOperationHandRemove FaceOperation = "hand.remove"
	// FaceOperationSecretList 标识列出保险箱密钥元数据的操作。
	FaceOperationSecretList FaceOperation = "secret.list"
	// FaceOperationSecretUpsert 标识写入或轮换保险箱密钥的操作。
	FaceOperationSecretUpsert FaceOperation = "secret.upsert"
	// FaceOperationSecretVerify 标识核验保险箱密钥的操作。
	FaceOperationSecretVerify FaceOperation = "secret.verify"
	// FaceOperationSecretDelete 标识删除保险箱密钥的操作。
	FaceOperationSecretDelete        FaceOperation = "secret.delete"
	FaceOperationPathComplete        FaceOperation = "path.complete"
	FaceOperationSkillList           FaceOperation = "skill.list"
	FaceOperationTaskList            FaceOperation = "task.list"
	FaceOperationTaskGet             FaceOperation = "task.get"
	FaceOperationTaskLog             FaceOperation = "task.log"
	FaceOperationTaskCancel          FaceOperation = "task.cancel"
	FaceOperationTaskResult          FaceOperation = "task.result"
	FaceOperationConversationCompact FaceOperation = "conversation.compact"
	FaceOperationCompactStatus       FaceOperation = "conversation.compact.status"
)

// FaceCompactTrigger 表示 Compact 由人工还是自动策略触发。
type FaceCompactTrigger string

const (
	FaceCompactTriggerManual    FaceCompactTrigger = "manual"
	FaceCompactTriggerAutomatic FaceCompactTrigger = "automatic"
)

// FaceCompactTargetMode 是 Compact command 的目标 variant。
type FaceCompactTargetMode string

const (
	FaceCompactTargetDefault FaceCompactTargetMode = "default"
	FaceCompactTargetRatio   FaceCompactTargetMode = "ratio"
	FaceCompactTargetKeep    FaceCompactTargetMode = "keep_messages"
	FaceCompactTargetRebase  FaceCompactTargetMode = "rebase"
)

// FaceCompactGenerationMode 是摘要节点的生成方式。
type FaceCompactGenerationMode string

const (
	FaceCompactGenerationFull        FaceCompactGenerationMode = "full"
	FaceCompactGenerationIncremental FaceCompactGenerationMode = "incremental"
	FaceCompactGenerationRebase      FaceCompactGenerationMode = "rebase"
)

// FaceCommandMeta 是所有 Face command 共用的关联字段。
type FaceCommandMeta struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id,omitempty"`
}

// FaceChat 请求在指定对话中发起一轮 Chat。
type FaceChat struct {
	RequestID       string                       `json:"request_id"`
	ConversationID  string                       `json:"conversation_id"`
	Content         string                       `json:"content"`
	PathReferences  []FacePathReference          `json:"path_references,omitempty"`
	SkillReferences []FaceSkillReference         `json:"skill_references,omitempty"`
	ArtifactIDs     []string                     `json:"artifact_ids,omitempty"`
	Delegation      *FaceDelegationAuthorization `json:"delegation,omitempty"`
}

// FacePathReference 把用户消息中的路径 token 绑定到一个 Hand 工作区相对路径。
type FacePathReference struct {
	Token  string `json:"token"`
	HandID string `json:"hand_id"`
	Path   string `json:"path"`
}

// FaceSkillReference 是 Face 请求在本轮 Chat 显式激活的 Skill 身份。
type FaceSkillReference struct {
	Name     string `json:"name"`
	Revision uint64 `json:"revision"`
	Digest   string `json:"digest"`
}

// FaceChatCancel 请求取消指定 Chat。
type FaceChatCancel struct {
	RequestID       string `json:"request_id"`
	TargetRequestID string `json:"target_request_id"`
	ConversationID  string `json:"conversation_id"`
	Reason          string `json:"reason,omitempty"`
}

// FaceFeatureChatSteer 协商对活跃 Chat 轮次的中途插话。
const FaceFeatureChatSteer FaceFeature = "chat_steer.v1"

// FaceChatSteer 请求向当前活跃的 Chat 轮次注入一条中途插话消息。
type FaceChatSteer struct {
	RequestID       string `json:"request_id"`
	ConversationID  string `json:"conversation_id"`
	TargetRequestID string `json:"target_request_id,omitempty"`
	SteerID         string `json:"steer_id"`
	Content         string `json:"content"`
}

// FaceChatSteerResult 返回中途插话命令的接纳与生效状态。
type FaceChatSteerResult struct {
	ConversationID  string `json:"conversation_id"`
	TargetRequestID string `json:"target_request_id"`
	SteerID         string `json:"steer_id"`
	Accepted        bool   `json:"accepted"`
	Applied         bool   `json:"applied,omitempty"`
}

// FaceChatSteered 表示中途插话已写入会话历史并生效。
type FaceChatSteered struct {
	ConversationID string `json:"conversation_id"`
	RequestID      string `json:"request_id"`
	SteerID        string `json:"steer_id"`
	Content        string `json:"content"`
	MessageSeq     int    `json:"message_seq,omitempty"`
	AppliedAt      string `json:"applied_at"`
}

// FaceChatStreamGet 请求读取活动或短期保留 Chat 的可恢复文本前缀。
type FaceChatStreamGet struct {
	RequestID       string `json:"request_id"`
	ConversationID  string `json:"conversation_id"`
	TargetRequestID string `json:"target_request_id"`
}

// FaceChatReceiptGet 查询本身份发起的 Chat 接纳与终态。
type FaceChatReceiptGet struct {
	RequestID       string `json:"request_id"`
	ConversationID  string `json:"conversation_id"`
	TargetRequestID string `json:"target_request_id"`
}

// FaceCapabilitiesGet 请求当前 Face 身份、应用能力和协议限额。
type FaceCapabilitiesGet struct {
	RequestID      string   `json:"request_id"`
	AcceptFeatures []string `json:"accept_features,omitempty"`
}

// FaceConversationList 请求列出可访问的对话。
type FaceConversationList struct {
	RequestID string `json:"request_id"`
}

// FaceConversationCreate 请求创建对话。
type FaceConversationCreate struct {
	ProjectID    string `json:"project_id,omitempty"`
	RequestID    string `json:"request_id"`
	Name         string `json:"name,omitempty"`
	ActiveHandID string `json:"active_hand_id,omitempty"`
}

// FaceConversationSnapshot 请求指定对话的权威快照。
type FaceConversationSnapshot struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
}

// FaceConversationRename 请求重命名指定对话。
type FaceConversationRename struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	Name           string `json:"name"`
}

// FaceConversationMessages 请求按稳定 seq 向前分页读取会话消息。
type FaceConversationMessages struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	BeforeSeq      int    `json:"before_seq,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// FaceCompactTarget 是 default、ratio、keep_messages、rebase 的严格 tagged union。
type FaceCompactTarget struct {
	Mode         FaceCompactTargetMode `json:"mode"`
	Ratio        *float64              `json:"ratio,omitempty"`
	KeepMessages *int                  `json:"keep_messages,omitempty"`
}

// FaceConversationCompact 请求对指定 conversation 执行手动 Compact。
type FaceConversationCompact struct {
	RequestID      string            `json:"request_id"`
	ConversationID string            `json:"conversation_id"`
	Target         FaceCompactTarget `json:"target"`
}

// FaceCompactStatusGet 请求读取指定 conversation 的权威 Compact 状态。
type FaceCompactStatusGet struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
}

// FaceSubscribe 设置连接的增量事件订阅。
type FaceSubscribe struct {
	RequestID       string              `json:"request_id"`
	ConversationIDs []string            `json:"conversation_ids,omitempty"`
	EventTypes      []FaceEventType     `json:"event_types,omitempty"`
	TransientTypes  []FaceTransientType `json:"transient_types,omitempty"`
	DetailMode      FaceDetailMode      `json:"detail_mode,omitempty"`
}

// FaceApprovalResolve 裁决一个待处理审批。
type FaceApprovalResolve struct {
	RequestID  string               `json:"request_id"`
	ApprovalID string               `json:"approval_id"`
	Decision   FaceApprovalDecision `json:"decision"`
	Reason     string               `json:"reason,omitempty"`
}

// FaceRunGet 请求读取指定远程执行。
type FaceRunGet struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	RunID          string `json:"run_id"`
}

// FaceRunCancel 请求取消指定远程执行。
type FaceRunCancel struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	RunID          string `json:"run_id"`
	Reason         string `json:"reason,omitempty"`
}

// FaceHandList 请求列出可见 Hand。
type FaceHandList struct {
	RequestID string `json:"request_id"`
}

// FaceHandGet 请求读取指定 Hand 的详情。
type FaceHandGet struct {
	RequestID string `json:"request_id"`
	HandID    string `json:"hand_id"`
}

// FaceHandSelect 请求原子更新 conversation 的 active Hand。
type FaceHandSelect struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	HandID         string `json:"hand_id"`
}

// FacePathComplete 请求枚举 Hand WorkDir 内一层路径候选。
type FacePathComplete struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	DraftID        string `json:"draft_id,omitempty"`
	HandID         string `json:"hand_id"`
	Directory      string `json:"directory,omitempty"`
	Prefix         string `json:"prefix,omitempty"`
}

// FaceSkillList 请求列出当前 conversation group 可激活的 Skill 摘要。
// 新草稿没有 conversation，使用 draft_id 表明 Skill 可见性来自默认 SessionGroup。
type FaceSkillList struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	DraftID        string `json:"draft_id,omitempty"`
	Prefix         string `json:"prefix,omitempty"`
}

// FaceTaskList 请求分页列出指定对话的后台任务。
type FaceTaskList struct {
	RequestID      string       `json:"request_id"`
	ConversationID string       `json:"conversation_id"`
	HandID         string       `json:"hand_id,omitempty"`
	Statuses       []TaskStatus `json:"statuses,omitempty"`
	Cursor         string       `json:"cursor,omitempty"`
	Limit          int          `json:"limit,omitempty"`
}

// FaceTaskGet 请求读取指定对话中的后台任务。
type FaceTaskGet struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	TaskID         string `json:"task_id"`
}

// FaceTaskLog 请求从精确字节偏移读取后台任务日志。
type FaceTaskLog struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	TaskID         string `json:"task_id"`
	Offset         int64  `json:"offset"`
	Limit          int    `json:"limit"`
}

// FaceTaskCancel 请求取消指定对话中的后台任务。
type FaceTaskCancel struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	TaskID         string `json:"task_id"`
	Reason         string `json:"reason,omitempty"`
}

// FaceTaskResult 请求按需读取 Hand 保存的后台任务结构化结果。
type FaceTaskResult struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	TaskID         string `json:"task_id"`
}

// FaceAccepted 表示 command 已进入处理流程。
type FaceAccepted struct {
	RequestID       string        `json:"request_id"`
	ChatID          string        `json:"chat_id,omitempty"`
	ConversationID  string        `json:"conversation_id,omitempty"`
	Operation       FaceOperation `json:"operation"`
	SnapshotVersion int64         `json:"snapshot_version,omitempty"`
}

// FaceResult 是已接受请求的最终结果。
type FaceResult struct {
	RequestID      string           `json:"request_id"`
	ChatID         string           `json:"chat_id,omitempty"`
	ConversationID string           `json:"conversation_id,omitempty"`
	Status         FaceResultStatus `json:"status"`
	Content        string           `json:"content,omitempty"`
	Data           json.RawMessage  `json:"data,omitempty"`
	ErrorCode      FaceErrorCode    `json:"error_code,omitempty"`
	Error          string           `json:"error,omitempty"`
}

// FaceError 是未接受请求的结构化错误。
type FaceError struct {
	RequestID      string        `json:"request_id,omitempty"`
	ConversationID string        `json:"conversation_id,omitempty"`
	Code           FaceErrorCode `json:"code"`
	Message        string        `json:"message"`
	Retryable      bool          `json:"retryable"`
}

// FaceSnapshot 携带一次对话快照响应。
type FaceSnapshot struct {
	RequestID string               `json:"request_id"`
	Snapshot  ConversationSnapshot `json:"snapshot"`
}

// FaceEvent 是 Mind 向 Face 投递的有序业务事件。
type FaceEvent struct {
	EventSeq       int64           `json:"event_seq"`
	ConversationID string          `json:"conversation_id,omitempty"`
	RequestID      string          `json:"request_id,omitempty"`
	Type           FaceEventType   `json:"type"`
	Source         string          `json:"source"`
	Level          FaceEventLevel  `json:"level"`
	Message        string          `json:"message"`
	Data           json.RawMessage `json:"data,omitempty"`
	Timestamp      time.Time       `json:"timestamp"`
}

// FaceChatDelta 是一次 Chat 中用户可见文本的有界增量。
type FaceChatDelta struct {
	Kind           string `json:"kind,omitempty"`
	ConversationID string `json:"conversation_id"`
	RequestID      string `json:"request_id"`
	ResponseIndex  int    `json:"response_index"`
	Seq            int64  `json:"seq"`
	Offset         int64  `json:"offset"`
	Delta          string `json:"delta"`
}

// FaceChatStreamEnd 是 Chat 瞬时流的可靠终止屏障。
type FaceChatStreamEnd struct {
	ConversationID string           `json:"conversation_id"`
	RequestID      string           `json:"request_id"`
	LastSeq        int64            `json:"last_seq"`
	ResponseCount  int              `json:"response_count"`
	Complete       bool             `json:"complete"`
	Status         FaceResultStatus `json:"status"`
}

// FaceRunProgress 是 foreground run 的有界 stdout/stderr 增量。
type FaceRunProgress struct {
	ConversationID string       `json:"conversation_id"`
	RequestID      string       `json:"request_id,omitempty"`
	RunID          string       `json:"run_id"`
	Seq            int64        `json:"seq"`
	Kind           ProgressKind `json:"kind"`
	Data           string       `json:"data"`
	Gap            bool         `json:"gap"`
}

// ConversationSummary 是对话列表中的稳定摘要。
type ConversationSummary struct {
	ProjectID      string    `json:"project_id,omitempty"`
	ConversationID string    `json:"conversation_id"`
	Name           string    `json:"name"`
	Mode           string    `json:"mode"`
	ActiveHand     string    `json:"active_hand,omitempty"`
	MessageCount   int       `json:"message_count"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// FaceMessage 是对话快照中的一条历史消息。
type FaceMessage struct {
	ReasoningContent string    `json:"reasoning_content,omitempty"`
	ID               int64     `json:"id"`
	Role             string    `json:"role"`
	Content          string    `json:"content"`
	RequestID        string    `json:"request_id,omitempty"`
	ToolID           string    `json:"tool_id,omitempty"`
	Aborted          bool      `json:"aborted,omitempty"`
	Seq              int       `json:"seq"`
	CreatedAt        time.Time `json:"created_at"`
}

// ChatSummary 是快照中的活动 Chat 摘要。
type ChatSummary struct {
	RequestID string    `json:"request_id"`
	StartedAt time.Time `json:"started_at"`
}

// ApprovalRequest 是等待 Face 裁决的审批请求。
type ApprovalRequest struct {
	ApprovalID        string                     `json:"approval_id"`
	ConversationID    string                     `json:"conversation_id"`
	RequestID         string                     `json:"request_id,omitempty"`
	RunID             string                     `json:"run_id,omitempty"`
	TargetNode        string                     `json:"target_node,omitempty"`
	Tool              string                     `json:"tool"`
	Reason            string                     `json:"reason"`
	ArgsDigest        string                     `json:"args_digest"`
	Args              *ToolArgsView              `json:"args,omitempty"`
	ProjectionVersion string                     `json:"projection_version,omitempty"`
	ScanWarnings      []string                   `json:"scan_warnings,omitempty"`
	ArgsBytes         int                        `json:"args_bytes,omitempty"`
	ArgsTruncated     bool                       `json:"args_truncated,omitempty"`
	ExpiresAt         time.Time                  `json:"expires_at"`
	Delegation        *DelegationApprovalBinding `json:"delegation,omitempty"`
}

// ApprovalSummary 是快照中的待处理审批摘要。
type ApprovalSummary = ApprovalRequest

// RemoteRunSummary 是 Face 可见的远程执行摘要。
type RemoteRunSummary struct {
	RunID      string     `json:"run_id"`
	RequestID  string     `json:"request_id"`
	HandID     string     `json:"hand_id"`
	Tool       string     `json:"tool"`
	Status     RunStatus  `json:"status"`
	DurationMs int64      `json:"duration_ms"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// HandSummary 是 Hand 列表和详情使用的设备摘要。
type HandSummary struct {
	HandID    string       `json:"hand_id"`
	Hostname  string       `json:"hostname"`
	OS        string       `json:"os"`
	Arch      string       `json:"arch"`
	WorkDir   string       `json:"work_dir,omitempty"`
	Connected bool         `json:"connected"`
	Tools     []ToolInfo   `json:"tools,omitempty"`
	Sandbox   *SandboxInfo `json:"sandbox,omitempty"`
}

// TaskSummary 是 Face 可见的后台任务完整摘要。
type TaskSummary struct {
	TaskID         string         `json:"task_id"`
	ConversationID string         `json:"conversation_id"`
	HandID         string         `json:"hand_id"`
	Tool           string         `json:"tool"`
	ArgsDigest     string         `json:"args_digest"`
	DetailMode     FaceDetailMode `json:"detail_mode,omitempty"`
	Status         TaskStatus     `json:"status"`
	CreatedAt      time.Time      `json:"created_at"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	FinishedAt     *time.Time     `json:"finished_at,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
	LogBytes       int64          `json:"log_bytes"`
	Truncated      bool           `json:"truncated"`
	Stale          bool           `json:"stale"`
	ErrorCode      FaceErrorCode  `json:"error_code,omitempty"`
	Error          string         `json:"error,omitempty"`
}

// ConversationSnapshot 是断线恢复所需的对话权威状态。
type ConversationSnapshot struct {
	ProjectID            string                     `json:"project_id,omitempty"`
	Usage                *FaceSessionUsage          `json:"usage,omitempty"`
	ModelID              string                     `json:"model_id,omitempty"`
	ReasoningEffort      string                     `json:"reasoning_effort,omitempty"`
	ContextWindow        int                        `json:"context_window,omitempty"`
	ConversationID       string                     `json:"conversation_id"`
	Name                 string                     `json:"name"`
	Mode                 string                     `json:"mode"`
	ActiveHand           string                     `json:"active_hand,omitempty"`
	Messages             []FaceMessage              `json:"messages"`
	PendingChats         []ChatSummary              `json:"pending_chats"`
	PendingApprovals     []ApprovalSummary          `json:"pending_approvals"`
	ActiveRuns           []RemoteRunSummary         `json:"active_runs"`
	Tasks                []TaskSummary              `json:"tasks"`
	ToolHistory          []ToolHistoryProjection    `json:"tool_history,omitempty"`
	History              *ConversationHistoryWindow `json:"history,omitempty"`
	TaskHistoryLimit     int                        `json:"task_history_limit"`
	TaskHistoryTruncated bool                       `json:"task_history_truncated"`
	SnapshotVersion      int64                      `json:"snapshot_version"`
}

// ToolHistoryProjection 是新工具调用在断线恢复时使用的持久化展示记录。
type ToolHistoryProjection struct {
	RequestID         string          `json:"request_id"`
	Ordinal           int64           `json:"ordinal"`
	Tool              string          `json:"tool"`
	DetailMode        FaceDetailMode  `json:"detail_mode"`
	ArgsDigest        string          `json:"args_digest"`
	ArgsBytes         int             `json:"args_bytes,omitempty"`
	ArgsTruncated     bool            `json:"args_truncated,omitempty"`
	Args              *ToolArgsView   `json:"args,omitempty"`
	Result            *ToolOutputView `json:"result,omitempty"`
	OutputBytes       int             `json:"output_bytes,omitempty"`
	OutputDigest      string          `json:"output_digest,omitempty"`
	Truncated         bool            `json:"truncated,omitempty"`
	ErrorCategory     string          `json:"error_category,omitempty"`
	Success           bool            `json:"success"`
	Complete          bool            `json:"complete"`
	ProjectionVersion string          `json:"projection_version,omitempty"`
	ScanWarnings      []string        `json:"scan_warnings,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	CompletedAt       *time.Time      `json:"completed_at,omitempty"`
}

// ConversationListResult 是 conversation.list 的结构化结果。
type ConversationListResult struct {
	Conversations []ConversationSummary `json:"conversations"`
}

// ConversationCreateResult 是 conversation.create 的结构化结果。
type ConversationCreateResult struct {
	Conversation ConversationSummary `json:"conversation"`
}

// ConversationRenameResult 是 conversation.rename 的结构化结果。
type ConversationRenameResult struct {
	Conversation ConversationSummary `json:"conversation"`
}

// FaceProtocolLimits 是客户端可依赖的 Face 应用协议硬限额。
type FaceProtocolLimits struct {
	MaxChatContentBytes int `json:"max_chat_content_bytes"`
	MaxChatDeltaBytes   int `json:"max_chat_delta_bytes"`
	MaxChatStreamBytes  int `json:"max_chat_stream_bytes"`
	MaxChatStreamChunks int `json:"max_chat_stream_chunks"`
	MaxMessageListLimit int `json:"max_message_list_limit"`
	MaxToolArgsBytes    int `json:"max_tool_args_bytes"`
	MaxToolOutputBytes  int `json:"max_tool_output_bytes"`
	// MaxArtifactBytes 是协商 artifacts.v1 时服务器公布的单文件上限。
	MaxArtifactBytes int64 `json:"max_artifact_bytes,omitempty"`
}

// FaceCapabilitiesResult 返回当前身份、可选能力和协议限额。
type FaceCapabilitiesResult struct {
	Revision int                `json:"revision"`
	Identity FaceIdentity       `json:"identity"`
	Features []FaceFeature      `json:"features"`
	Limits   FaceProtocolLimits `json:"limits"`
}

// FaceCompactResult 是 conversation.compact 的成功结果。目标结果字段严格二选一。
type FaceCompactResult struct {
	SummaryID             string                    `json:"summary_id"`
	FromSeq               int                       `json:"from_seq"`
	ToSeq                 int                       `json:"to_seq"`
	BeforeEstimatedTokens int64                     `json:"before_estimated_tokens"`
	AfterEstimatedTokens  int64                     `json:"after_estimated_tokens"`
	TargetTokens          *int64                    `json:"target_tokens,omitempty"`
	TargetMet             *bool                     `json:"target_met,omitempty"`
	RequestedKeepMessages *int                      `json:"requested_keep_messages,omitempty"`
	RetainedMessageCount  *int                      `json:"retained_message_count,omitempty"`
	SafetyRetainedExtra   *int                      `json:"safety_retained_extra,omitempty"`
	CapacityRetainedExtra *int                      `json:"capacity_retained_extra,omitempty"`
	RetainedFromSeq       int                       `json:"retained_from_seq"`
	RetainedToSeq         int                       `json:"retained_to_seq"`
	GenerationMode        FaceCompactGenerationMode `json:"generation_mode"`
	ContextVersion        uint64                    `json:"context_version"`
	Reused                bool                      `json:"reused"`
}

// FaceCompactStatus 是 conversation.compact.status 的完整无正文诊断结果。
type FaceCompactStatus struct {
	Enabled                             bool                      `json:"enabled"`
	Automatic                           bool                      `json:"automatic"`
	OperationState                      string                    `json:"operation_state"`
	SummaryID                           string                    `json:"summary_id"`
	CoveredFromSeq                      int                       `json:"covered_from_seq"`
	CoveredToSeq                        int                       `json:"covered_to_seq"`
	LastSeq                             int                       `json:"last_seq"`
	MessageCount                        int                       `json:"message_count"`
	ContextMessageCount                 int                       `json:"context_message_count"`
	SummaryNodeCount                    int                       `json:"summary_node_count"`
	SummaryStorageBytes                 int64                     `json:"summary_storage_bytes"`
	SummaryBytes                        int                       `json:"summary_bytes"`
	SourceEstimatedTokens               int64                     `json:"source_estimated_tokens"`
	SummaryEstimatedTokens              int64                     `json:"summary_estimated_tokens"`
	CompressionRatio                    float64                   `json:"compression_ratio"`
	GenerationMode                      FaceCompactGenerationMode `json:"generation_mode"`
	CandidateGenerationMode             FaceCompactGenerationMode `json:"candidate_generation_mode"`
	ConfiguredSummaryProviderID         string                    `json:"configured_summary_provider_id"`
	ConfiguredSummaryModelID            string                    `json:"configured_summary_model_id"`
	ActiveSummaryProviderID             string                    `json:"active_summary_provider_id"`
	ActiveSummaryModelID                string                    `json:"active_summary_model_id"`
	EstimatedTokens                     int64                     `json:"estimated_tokens"`
	InputBudget                         int64                     `json:"input_budget"`
	ReservedOutputTokens                int64                     `json:"reserved_output_tokens"`
	HighLimit                           int64                     `json:"high_limit"`
	LowTarget                           int64                     `json:"low_target"`
	CompressibleFromSeq                 int                       `json:"compressible_from_seq"`
	CompressibleToSeq                   int                       `json:"compressible_to_seq"`
	RetainedFromSeq                     int                       `json:"retained_from_seq"`
	RetainedToSeq                       int                       `json:"retained_to_seq"`
	Pending                             bool                      `json:"pending"`
	PendingAttempt                      int64                     `json:"pending_attempt"`
	PendingNotBefore                    int64                     `json:"pending_not_before"`
	SummaryInputBudget                  int64                     `json:"summary_input_budget"`
	RequiredSummaryInputEstimatedTokens int64                     `json:"required_summary_input_estimated_tokens"`
	ContextVersion                      uint64                    `json:"context_version"`
	ProjectionVersion                   string                    `json:"projection_version"`
	PolicyVersion                       string                    `json:"policy_version"`
	Profile                             string                    `json:"profile"`
	ActiveProjectionVersion             string                    `json:"active_projection_version"`
	ActivePolicyVersion                 string                    `json:"active_policy_version"`
	ActiveProfile                       string                    `json:"active_profile"`
	CompactDegraded                     bool                      `json:"compact_degraded"`
	Blocker                             FaceErrorCode             `json:"blocker"`
	Warnings                            []string                  `json:"warnings"`
}

// ChatStreamResponse 是一次 provider response 的可恢复可见文本。
type ChatStreamResponse struct {
	Thinking      string `json:"thinking,omitempty"`
	ResponseIndex int    `json:"response_index"`
	Content       string `json:"content"`
	Complete      bool   `json:"complete"`
}

// ChatStreamGetResult 是活动或短期保留 Chat 的流快照。
type ChatStreamGetResult struct {
	TargetRequestID string               `json:"target_request_id"`
	LastSeq         int64                `json:"last_seq"`
	Responses       []ChatStreamResponse `json:"responses"`
	Terminal        bool                 `json:"terminal"`
	Status          FaceResultStatus     `json:"status,omitempty"`
}

// FaceChatReceiptState 表示 Chat 回执的持久化及执行状态。
type FaceChatReceiptState string

const (
	FaceChatReceiptActive           FaceChatReceiptState = "active"
	FaceChatReceiptInterrupted      FaceChatReceiptState = "interrupted"
	FaceChatReceiptHistoryCommitted FaceChatReceiptState = "history_committed"
	FaceChatReceiptTerminal         FaceChatReceiptState = "terminal"
	FaceChatReceiptExpired          FaceChatReceiptState = "expired"
	FaceChatReceiptUnknown          FaceChatReceiptState = "unknown"
)

// ChatReceiptGetResult 是原 Chat 的回执，可携带最终历史位置和已提交终态。
type ChatReceiptGetResult struct {
	TargetRequestID string               `json:"target_request_id"`
	ChatID          string               `json:"chat_id,omitempty"`
	State           FaceChatReceiptState `json:"state"`
	HistorySeq      int                  `json:"history_seq,omitempty"`
	Result          *FaceResult          `json:"result,omitempty"`
}

// ConversationMessagesResult 是稳定 seq 消息分页结果。
type ConversationMessagesResult struct {
	Messages      []FaceMessage `json:"messages"`
	NextBeforeSeq int           `json:"next_before_seq,omitempty"`
	HasMore       bool          `json:"has_more"`
}

// HandListResult 是 hand.list 的结构化结果。
type HandListResult struct {
	Hands []HandSummary `json:"hands"`
}

// HandGetResult 是 hand.get 的结构化结果。
type HandGetResult struct {
	Hand HandSummary `json:"hand"`
}

// HandSelectResult 是 hand.select 的权威结果。
type HandSelectResult struct {
	ConversationID string `json:"conversation_id"`
	ActiveHand     string `json:"active_hand"`
}

// PathCandidate 是 active Hand WorkDir 内的一个补全候选。
type PathCandidate struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size,omitempty"`
}

// PathCompleteResult 是 path.complete 的有界候选结果。
type PathCompleteResult struct {
	HandID     string          `json:"hand_id"`
	Directory  string          `json:"directory"`
	Candidates []PathCandidate `json:"candidates"`
	Truncated  bool            `json:"truncated"`
}

// SkillSummary 是 Face 可见且不含正文的 Skill 补全项。
type SkillSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Revision    uint64 `json:"revision"`
	Digest      string `json:"digest"`
}

// SkillListResult 是 skill.list 的可激活 Skill 摘要。
type SkillListResult struct {
	Skills []SkillSummary `json:"skills"`
}

// RunGetResult 是 run.get 的结构化结果。
type RunGetResult struct {
	Run RemoteRunSummary `json:"run"`
}

// TaskListResult 是 task.list 的分页结果。
type TaskListResult struct {
	Tasks      []TaskSummary `json:"tasks"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// TaskGetResult 是 task.get 的结构化结果。
type TaskGetResult struct {
	Task TaskSummary `json:"task"`
}

// TaskLogResult 是 task.log 的字节区间结果。
// encoding/json 会将 Data 的 []byte 表示编码为 base64 字符串。
type TaskLogResult struct {
	TaskID     string `json:"task_id"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"next_offset"`
	Data       []byte `json:"data"`
	DataBytes  int    `json:"data_bytes,omitempty"`
	Digest     string `json:"digest,omitempty"`
	EOF        bool   `json:"eof"`
	Truncated  bool   `json:"truncated"`
}

// TaskResultResult 是 task.result 的按需结构化结果。
type TaskResultResult struct {
	TaskID string            `json:"task_id"`
	Blocks []ToolResultBlock `json:"blocks"`
}

// FaceTaskCancelResult 是 task.cancel 的结构化结果。
type FaceTaskCancelResult struct {
	Outcome string      `json:"outcome"`
	Task    TaskSummary `json:"task"`
}

// ChatStartedEventData 是 chat.started 的结构化数据。
type ChatStartedEventData struct {
	RequestID string `json:"request_id"`
}

// ChatToolCalledEventData 是 chat.tool_called 的结构化数据。
type ChatToolCalledEventData struct {
	RequestID         string        `json:"request_id"`
	Tool              string        `json:"tool"`
	ArgsDigest        string        `json:"args_digest"`
	Args              *ToolArgsView `json:"args,omitempty"`
	ProjectionVersion string        `json:"projection_version,omitempty"`
	ScanWarnings      []string      `json:"scan_warnings,omitempty"`
	ArgsBytes         int           `json:"args_bytes,omitempty"`
	ArgsTruncated     bool          `json:"args_truncated,omitempty"`
}

// ChatToolCompletedEventData 是 chat.tool_completed 的结构化数据。
type ChatToolCompletedEventData struct {
	RequestID         string          `json:"request_id"`
	Tool              string          `json:"tool"`
	Success           bool            `json:"success"`
	Result            *ToolOutputView `json:"result,omitempty"`
	ProjectionVersion string          `json:"projection_version,omitempty"`
	ScanWarnings      []string        `json:"scan_warnings,omitempty"`
	OutputBytes       int             `json:"output_bytes,omitempty"`
	OutputDigest      string          `json:"output_digest,omitempty"`
	Truncated         bool            `json:"truncated,omitempty"`
	ErrorCategory     string          `json:"error_category,omitempty"`
}

// ToolFieldView 是参数投影中的一个字段。Value 只在 show 状态下携带原值。
type ToolFieldView struct {
	State     ToolDisplayState `json:"state"`
	Value     any              `json:"value,omitempty"`
	Preview   string           `json:"preview,omitempty"`
	Bytes     int              `json:"bytes,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
}

// ToolArgsView 是版本化的结构化参数展示投影。
type ToolArgsView struct {
	ProjectionVersion string                   `json:"projection_version"`
	Fields            map[string]ToolFieldView `json:"fields"`
	Bytes             int                      `json:"bytes"`
	Truncated         bool                     `json:"truncated"`
	Warnings          []string                 `json:"warnings"`
}

// ToolOutputView 是版本化的结构化工具终态输出投影。
type ToolOutputView struct {
	Stdout      string            `json:"stdout,omitempty"`
	Stderr      string            `json:"stderr,omitempty"`
	StdoutBytes int               `json:"stdout_bytes"`
	StderrBytes int               `json:"stderr_bytes"`
	OutputBytes int               `json:"output_bytes"`
	Digest      string            `json:"digest"`
	Truncated   bool              `json:"truncated"`
	Warnings    []string          `json:"warnings"`
	Blocks      []ToolResultBlock `json:"blocks,omitempty"`
}

// ToolResultBlockKind 是协议中可渲染的工具语义结果类型。
type ToolResultBlockKind string

const (
	// ToolResultBlockDiff 表示 unified diff 文本。
	ToolResultBlockDiff ToolResultBlockKind = "diff"
	// ToolResultBlockFileList 表示严格 JSON 编码的目录候选数组。
	ToolResultBlockFileList ToolResultBlockKind = "file_list"
	// ToolResultBlockArtifact 携带已提交产物的 JSON 元数据。
	ToolResultBlockArtifact ToolResultBlockKind = "artifact"
	// ToolResultBlockFileObservation 仅用于 Hand 与 Mind 间的前台 RPC 结果。
	ToolResultBlockFileObservation ToolResultBlockKind = "file_observation"
)

// ToolResultBlock 是经过 ToolRuntime Transformer 和展示投影的语义结果块。
type ToolResultBlock struct {
	Kind      ToolResultBlockKind `json:"kind"`
	Title     string              `json:"title,omitempty"`
	Content   string              `json:"content"`
	Bytes     int                 `json:"bytes"`
	Truncated bool                `json:"truncated,omitempty"`
	Warnings  []string            `json:"warnings,omitempty"`
}

// FaceChatToolProgress 是允许丢失的工具 stdout/stderr 增量。
type FaceChatToolProgress struct {
	ConversationID string `json:"conversation_id"`
	RequestID      string `json:"request_id"`
	Tool           string `json:"tool"`
	Seq            int64  `json:"seq"`
	Kind           string `json:"kind"`
	Data           string `json:"data"`
	Gap            bool   `json:"gap"`
}

// ChatCompletedEventData 是 chat.completed 的结构化数据。
type ChatCompletedEventData struct {
	RequestID string `json:"request_id"`
}

// ChatFailedEventData 是 chat.failed 的结构化数据。
type ChatFailedEventData struct {
	RequestID string        `json:"request_id"`
	Code      FaceErrorCode `json:"code"`
}

// ChatCancelledEventData 是 chat.cancelled 的结构化数据。
type ChatCancelledEventData struct {
	RequestID string `json:"request_id"`
	Reason    string `json:"reason,omitempty"`
}

// ApprovalRequestedEventData 是 approval.requested 的结构化数据。
type ApprovalRequestedEventData = ApprovalRequest

// ApprovalResolvedEventData 是 approval.resolved 的结构化数据。
type ApprovalResolvedEventData struct {
	ApprovalID string                     `json:"approval_id"`
	Decision   FaceApprovalDecision       `json:"decision"`
	Actor      string                     `json:"actor"`
	Delegation *DelegationApprovalBinding `json:"delegation,omitempty"`
}

// RemoteRunChangedEventData 是 remote_run.changed 的结构化数据。
type RemoteRunChangedEventData struct {
	RunID      string    `json:"run_id"`
	HandID     string    `json:"hand_id"`
	Tool       string    `json:"tool"`
	Status     RunStatus `json:"status"`
	DurationMs int64     `json:"duration_ms"`
}

// HandConnectedEventData 是 hand.connected 的结构化数据。
type HandConnectedEventData struct {
	HandID   string `json:"hand_id"`
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

// HandDisconnectedEventData 是 hand.disconnected 的结构化数据。
type HandDisconnectedEventData struct {
	HandID string `json:"hand_id"`
}

// ConversationChangedEventData 是 conversation.changed 的结构化数据。
type ConversationChangedEventData struct {
	ConversationID  string `json:"conversation_id"`
	SnapshotVersion int64  `json:"snapshot_version"`
}

// TaskChangedEventData 是 task.changed 携带的完整任务摘要。
type TaskChangedEventData = TaskSummary

// CompactRequestedEventData 是 compact.requested 的严格数据。
type CompactRequestedEventData struct {
	Trigger FaceCompactTrigger `json:"trigger"`
}

// CompactStartedEventData 是 compact.started 的严格数据。
type CompactStartedEventData struct {
	Trigger        FaceCompactTrigger        `json:"trigger"`
	FromSeq        int                       `json:"from_seq"`
	ToSeq          int                       `json:"to_seq"`
	GenerationMode FaceCompactGenerationMode `json:"generation_mode"`
	SourceDigest   string                    `json:"source_digest"`
	Attempt        int64                     `json:"attempt"`
}

// CompactCompletedEventData 是 compact.completed 的严格数据。
type CompactCompletedEventData struct {
	Trigger               FaceCompactTrigger `json:"trigger"`
	SummaryID             string             `json:"summary_id"`
	FromSeq               int                `json:"from_seq"`
	ToSeq                 int                `json:"to_seq"`
	BeforeEstimatedTokens int64              `json:"before_estimated_tokens"`
	AfterEstimatedTokens  int64              `json:"after_estimated_tokens"`
	SummaryBytes          int                `json:"summary_bytes"`
	SourceDigest          string             `json:"source_digest"`
	DurationMS            int64              `json:"duration_ms"`
	ContextVersion        int64              `json:"context_version"`
	Reused                bool               `json:"reused"`
}

// CompactFailedEventData 是 compact.failed 的严格数据。
type CompactFailedEventData struct {
	Trigger        FaceCompactTrigger `json:"trigger"`
	Reason         FaceErrorCode      `json:"reason"`
	DurationMS     int64              `json:"duration_ms"`
	RetryScheduled bool               `json:"retry_scheduled"`
	FromSeq        *int               `json:"from_seq,omitempty"`
	ToSeq          *int               `json:"to_seq,omitempty"`
	SourceDigest   string             `json:"source_digest,omitempty"`
	PendingAttempt *int64             `json:"pending_attempt,omitempty"`
	RetryNotBefore *int64             `json:"retry_not_before,omitempty"`
}
