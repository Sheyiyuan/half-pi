// Wire DTOs from gateway-core/protocol and facehttp/openapi.go.
import { array, base64, bool, enumOf, finite, json, maybeEmpty, nonempty, nullable, object, openEventType, openFeature, optional, positive, record, str, timestamp, uint, type Infer } from "./schema.js";

export const MAX_CHAT_STREAM_BYTES = 2 ** 21;
export const MAX_CHAT_STREAM_CHUNKS = 2048;
export const MAX_REASONING_BYTES = 128 * 1024;
export const MAX_THINKING_STREAM_BYTES = 512 * 1024;
export const MAX_THINKING_STREAM_CHUNKS = 4096;
export const MAX_CHAT_ARTIFACT_IDS = 16;
export const MIN_FACE_SECRET_VALUE_BYTES = 6;
export const MAX_FACE_SECRET_VALUE_BYTES = 2 ** 20;

export const FaceFeature = {
  Models: 'models.v1',
  ChatUsage: 'chat_usage.v1',
  ChatSteer: 'chat_steer.v1',
  Projects: 'projects.v1',
  Settings: 'settings.v1',
  ChatThinking: 'chat_thinking.v1',
  ChatStream: 'chat_stream.v1',
  ChatStreamResume: 'chat_stream_resume.v1',
  ChatReceipts: 'chat_receipts.v1',
  ChatCorrelation: 'chat_correlation.v1',
  ChatAbortRetention: 'chat_abort_retention.v1',
  RunProgress: 'run_progress.v1',
  MessagePaging: 'message_pagination.v1',
  ContextCompaction: 'context_compaction.v1',
  ToolVisibility: 'tool_visibility.v1',
  HandSelection: 'hand_selection.v1',
  HandSandbox: 'hand_sandbox.v1',
  PathCompletion: 'path_completion.v1',
  SkillReferences: 'skill_refs.v1',
  ToolResultBlocks: 'tool_result_blocks.v1',
  TaskResults: 'task_results.v1',
  HistoryPaging: 'history_pagination.v1',
  Reports: 'reports.v1',
  RuleReports: 'rule_reports.v1',
  ToolOutput: 'tool_output.v1',
  Artifacts: 'artifacts.v1',
  HandsManage: 'hands_manage.v1',
  Secrets: 'secrets.v1',
  Delegations: 'delegations.v1',
  DelegationApprovals: 'delegation_approvals.v1',
  DelegationApprovalState: 'delegation_approval_state.v1',
  Work: 'work.v1',
  WorkControl: 'work_control.v1',
  WorkCancel: 'work_cancel.v1',
  RuleAnalysis: 'rule_analysis.v1',
} as const;
export type FaceFeature = typeof FaceFeature[keyof typeof FaceFeature];

export const FaceCommand = {
  ChatSteer: 'face.chat.steer',
  ArtifactList: 'face.artifact.list',
  ArtifactGet: 'face.artifact.get',
  ArtifactDelete: 'face.artifact.delete',
  HandCredentialList: 'face.hand.credentials.list',
  HandAdd: 'face.hand.add',
  HandRemove: 'face.hand.remove',
  SecretList: 'face.secret.list',
  SecretUpsert: 'face.secret.upsert',
  SecretVerify: 'face.secret.verify',
  SecretDelete: 'face.secret.delete',
} as const;

export const FaceEventType = enumOf('chat.started', 'chat.steered', 'chat.usage', 'chat.tool_called', 'chat.tool_completed', 'chat.completed', 'chat.failed', 'chat.cancelled', 'approval.requested', 'approval.resolved', 'remote_run.changed', 'hand.connected', 'hand.disconnected', 'conversation.changed', 'task.changed', 'compact.requested', 'compact.started', 'compact.completed', 'compact.failed', 'report.changed', 'delegation.changed', 'artifact.ready');
export type FaceEventType = Infer<typeof FaceEventType>;

export const FaceCommandMeta = object({
  request_id: nonempty,
  conversation_id: optional(str),
});
export type FaceCommandMeta = Infer<typeof FaceCommandMeta>;

export const FaceApprovalDecision = enumOf('allow_once', 'deny_once', 'allow_session', 'deny_session');
export type FaceApprovalDecision = Infer<typeof FaceApprovalDecision>;

export const FaceApprovalResolve = object({
  request_id: nonempty,
  approval_id: nonempty,
  decision: FaceApprovalDecision,
  reason: optional(str),
});
export type FaceApprovalResolve = Infer<typeof FaceApprovalResolve>;

export const FaceCapabilitiesGet = object({
  request_id: nonempty,
  accept_features: optional(array(str)),
});
export type FaceCapabilitiesGet = Infer<typeof FaceCapabilitiesGet>;

export const FacePathReference = object({
  token: str,
  hand_id: nonempty,
  path: str,
});
export type FacePathReference = Infer<typeof FacePathReference>;

export const FaceSkillReference = object({
  name: nonempty,
  revision: positive,
  digest: str,
});
export type FaceSkillReference = Infer<typeof FaceSkillReference>;

export const FaceDelegationAuthorization = object({
  hand_id: nonempty,
  task_ids: array(str),
});
export type FaceDelegationAuthorization = Infer<typeof FaceDelegationAuthorization>;

export const FaceChat = object({
  request_id: nonempty,
  conversation_id: nonempty,
  content: str,
  path_references: optional(array(FacePathReference)),
  skill_references: optional(array(FaceSkillReference)),
  artifact_ids: optional(array(str)),
  delegation: optional(FaceDelegationAuthorization),
});
export type FaceChat = Infer<typeof FaceChat>;

export const FaceChatSteer = object({
  request_id: nonempty,
  conversation_id: nonempty,
  target_request_id: optional(nonempty),
  steer_id: nonempty,
  content: str,
});
export type FaceChatSteer = Infer<typeof FaceChatSteer>;

export const FaceChatSteerResult = object({
  conversation_id: nonempty,
  target_request_id: nonempty,
  steer_id: nonempty,
  accepted: bool,
  applied: optional(bool),
});
export type FaceChatSteerResult = Infer<typeof FaceChatSteerResult>;

export const FaceChatSteered = object({
  conversation_id: nonempty,
  request_id: nonempty,
  steer_id: nonempty,
  content: str,
  message_seq: optional(uint),
  applied_at: timestamp,
});
export type FaceChatSteered = Infer<typeof FaceChatSteered>;

export const FaceChatCancel = object({
  request_id: nonempty,
  target_request_id: nonempty,
  conversation_id: nonempty,
  reason: optional(str),
});
export type FaceChatCancel = Infer<typeof FaceChatCancel>;

export const FaceChatReceiptGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  target_request_id: nonempty,
});
export type FaceChatReceiptGet = Infer<typeof FaceChatReceiptGet>;

export const FaceChatStreamGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  target_request_id: nonempty,
});
export type FaceChatStreamGet = Infer<typeof FaceChatStreamGet>;

export const FaceCompactStatusGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
});
export type FaceCompactStatusGet = Infer<typeof FaceCompactStatusGet>;

export const FaceCompactTargetMode = enumOf('default', 'ratio', 'keep_messages', 'rebase');
export type FaceCompactTargetMode = Infer<typeof FaceCompactTargetMode>;

export const FaceCompactTarget = object({
  mode: FaceCompactTargetMode,
  ratio: optional(finite),
  keep_messages: optional(uint),
});
export type FaceCompactTarget = Infer<typeof FaceCompactTarget>;

export const FaceConversationCompact = object({
  request_id: nonempty,
  conversation_id: nonempty,
  target: FaceCompactTarget,
});
export type FaceConversationCompact = Infer<typeof FaceConversationCompact>;

export const FaceReasoningEffort = enumOf('', 'none', 'low', 'medium', 'high', 'xhigh', 'max');
export type FaceReasoningEffort = Infer<typeof FaceReasoningEffort>;
export const FaceReasoningLevel = enumOf('none', 'low', 'medium', 'high', 'xhigh', 'max');
export type FaceReasoningLevel = Infer<typeof FaceReasoningLevel>;

export const FaceProviderAdapter = enumOf('openai', 'deepseek', 'anthropic', 'gemini');
export type FaceProviderAdapter = Infer<typeof FaceProviderAdapter>;

export const FaceModelList = object({ request_id: nonempty });
export type FaceModelList = Infer<typeof FaceModelList>;

export const FaceProviderUpsert = object({
  request_id: nonempty,
  name: str,
  adapter: FaceProviderAdapter,
  base_url: str,
  api_key: optional(str),
  clear_api_key: optional(bool),
});
export type FaceProviderUpsert = Infer<typeof FaceProviderUpsert>;

export const FaceProviderDelete = object({ request_id: nonempty, name: str });
export type FaceProviderDelete = Infer<typeof FaceProviderDelete>;

export const FaceProviderTest = object({ request_id: nonempty, name: str, model_id: optional(str) });
export type FaceProviderTest = Infer<typeof FaceProviderTest>;

export const FaceProviderModels = object({ request_id: nonempty, name: str });
export type FaceProviderModels = Infer<typeof FaceProviderModels>;

const modelFields = {
  id: str, name: str, provider: str,
};
export const FaceModelUpsert = object({
  request_id: nonempty,
  ...modelFields,
  capabilities: optional(array(str)),
  context_window: optional(uint),
  max_tokens: optional(uint),
  temperature: optional(finite),
  supports_reasoning: optional(bool),
  reasoning_levels: optional(array(FaceReasoningLevel)),
  default_reasoning_effort: optional(FaceReasoningEffort),
  context_window_options: optional(array(positive)),
  set_default: optional(bool),
});
export type FaceModelUpsert = Infer<typeof FaceModelUpsert>;

export const FaceModelDelete = object({ request_id: nonempty, id: str });
export type FaceModelDelete = Infer<typeof FaceModelDelete>;

export const FaceModelDefaultSet = object({ request_id: nonempty, model_id: str });
export type FaceModelDefaultSet = Infer<typeof FaceModelDefaultSet>;

export const FaceSecurityMode = enumOf('strict', 'normal', 'review', 'yolo');
export type FaceSecurityMode = Infer<typeof FaceSecurityMode>;

export const FaceConversationSettingsSet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  model_id: optional(str),
  reasoning_effort: optional(FaceReasoningEffort),
  context_window: optional(uint),
  mode: optional(FaceSecurityMode),
  project_id: optional(str),
  active_workspace_dir: optional(str),
});
export type FaceConversationSettingsSet = Infer<typeof FaceConversationSettingsSet>;

export const FaceProviderView = object({
  name: str,
  adapter: enumOf('openai', 'deepseek', 'anthropic', 'gemini', 'scripted'),
  base_url: str,
  api_key_set: bool,
  updated_at: timestamp,
});
export type FaceProviderView = Infer<typeof FaceProviderView>;

export const FaceProviderTestResult = object({
  ok: bool,
  latency_ms: uint,
  message: str,
});
export type FaceProviderTestResult = Infer<typeof FaceProviderTestResult>;

export const FaceModelView = object({
  ...modelFields,
  capabilities: array(str),
  context_window: uint,
  max_tokens: uint,
  temperature: finite,
  supports_reasoning: bool,
  reasoning_levels: array(FaceReasoningLevel),
  default_reasoning_effort: optional(FaceReasoningEffort),
  context_window_options: optional(array(positive)),
  is_default: bool,
});
export type FaceModelView = Infer<typeof FaceModelView>;

export const FaceOfficialProviderPreset = object({
  name: str,
  display_name: str,
  adapter: FaceProviderAdapter,
  base_url: str,
  env_key: str,
  doc_url: optional(str),
});
export type FaceOfficialProviderPreset = Infer<typeof FaceOfficialProviderPreset>;

const modelPresetFields = {
  ...modelFields,
  display_name: str,
  context_window: uint,
  max_tokens: uint,
  context_window_options: optional(array(positive)),
  long_context_threshold: optional(uint),
  supports_reasoning: bool,
  reasoning_levels: optional(array(FaceReasoningLevel)),
  default_reasoning_effort: optional(FaceReasoningEffort),
  doc_url: optional(str),
};

export const FaceOfficialModelPreset = object(modelPresetFields);
export type FaceOfficialModelPreset = Infer<typeof FaceOfficialModelPreset>;

export const FaceDiscoveredModel = object({ ...modelPresetFields, already_configured: optional(bool) });
export type FaceDiscoveredModel = Infer<typeof FaceDiscoveredModel>;

export const FaceProviderModelsResult = object({ provider: str, models: array(FaceDiscoveredModel) });
export type FaceProviderModelsResult = Infer<typeof FaceProviderModelsResult>;

export const FaceOfficialCatalog = object({
  updated_at: nonempty,
  providers: array(FaceOfficialProviderPreset),
  models: array(FaceOfficialModelPreset),
});
export type FaceOfficialCatalog = Infer<typeof FaceOfficialCatalog>;

export const FaceModelListResult = object({
  presets: optional(FaceOfficialCatalog),
  providers: array(FaceProviderView),
  models: array(FaceModelView),
  default_model_id: str,
  can_manage: bool,
});
export type FaceModelListResult = Infer<typeof FaceModelListResult>;

export const FaceConversationSettingsResult = object({
  model_id: str,
  reasoning_effort: FaceReasoningEffort,
  context_window: uint,
  mode: optional(maybeEmpty(FaceSecurityMode)),
  project_id: optional(str),
  active_workspace_dir: optional(str),
});
export type FaceConversationSettingsResult = Infer<typeof FaceConversationSettingsResult>;

export const FaceProjectWorkspace = object({
  hand_id: str,
  work_dir: str,
  label: optional(str),
});
export type FaceProjectWorkspace = Infer<typeof FaceProjectWorkspace>;

const projectFields = {
  name: str,
  description: optional(str),
  default_hand_id: optional(str),
  default_mode: optional(maybeEmpty(FaceSecurityMode)),
  default_model_id: optional(str),
};

export const FaceProject = object({
  id: str,
  ...projectFields,
  workspaces: array(FaceProjectWorkspace),
  created_at: timestamp,
  updated_at: timestamp,
});
export type FaceProject = Infer<typeof FaceProject>;
export type FaceProjectView = FaceProject;

export const FaceProjectList = object({ request_id: nonempty });
export type FaceProjectList = Infer<typeof FaceProjectList>;

export const FaceProjectListResult = object({ projects: array(FaceProject) });
export type FaceProjectListResult = Infer<typeof FaceProjectListResult>;

export const FaceProjectUpsert = object({
  request_id: nonempty,
  id: optional(str),
  ...projectFields,
  workspaces: optional(nullable(array(FaceProjectWorkspace))),
});
export type FaceProjectUpsert = Infer<typeof FaceProjectUpsert>;

export const FaceProjectDelete = object({ request_id: nonempty, id: str });
export type FaceProjectDelete = Infer<typeof FaceProjectDelete>;

export const FaceSettingsGet = object({ request_id: nonempty });
export type FaceSettingsGet = Infer<typeof FaceSettingsGet>;

export const FaceSettingsSet = object({
  request_id: nonempty,
  default_mode: optional(FaceSecurityMode),
  review_model_id: optional(str),
});
export type FaceSettingsSet = Infer<typeof FaceSettingsSet>;

export const FaceSettingsResult = object({
  default_mode: FaceSecurityMode,
  review_model_id: optional(str),
  can_manage: bool,
});
export type FaceSettingsResult = Infer<typeof FaceSettingsResult>;
export type FaceWorkspaceSettingsResult = FaceSettingsResult;

export const FaceConversationCreate = object({
  request_id: nonempty,
  name: optional(str),
  active_hand_id: optional(str),
  project_id: optional(str),
});
export type FaceConversationCreate = Infer<typeof FaceConversationCreate>;

export const FaceConversationList = object({
  request_id: nonempty,
});
export type FaceConversationList = Infer<typeof FaceConversationList>;

export const FaceConversationMessages = object({
  request_id: nonempty,
  conversation_id: nonempty,
  before_seq: optional(uint),
  limit: optional(uint),
});
export type FaceConversationMessages = Infer<typeof FaceConversationMessages>;

export const FaceConversationRename = object({
  request_id: nonempty,
  conversation_id: nonempty,
  name: nonempty,
});
export type FaceConversationRename = Infer<typeof FaceConversationRename>;

export const FaceConversationSnapshot = object({
  request_id: nonempty,
  conversation_id: nonempty,
});
export type FaceConversationSnapshot = Infer<typeof FaceConversationSnapshot>;

export const FaceConversationToolHistory = object({
  request_id: nonempty,
  conversation_id: nonempty,
  cursor: optional(str),
  limit: optional(uint),
});
export type FaceConversationToolHistory = Infer<typeof FaceConversationToolHistory>;

export const FaceDelegationCancel = object({
  request_id: nonempty,
  conversation_id: nonempty,
  delegation_id: str,
});
export type FaceDelegationCancel = Infer<typeof FaceDelegationCancel>;

export const FaceDelegationGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  delegation_id: str,
});
export type FaceDelegationGet = Infer<typeof FaceDelegationGet>;

export const FaceDelegationList = object({
  request_id: nonempty,
  conversation_id: nonempty,
  parent_chat_id: optional(str),
  cursor: optional(str),
  limit: optional(uint),
});
export type FaceDelegationList = Infer<typeof FaceDelegationList>;

export const FaceHandGet = object({
  request_id: nonempty,
  hand_id: nonempty,
});
export type FaceHandGet = Infer<typeof FaceHandGet>;

export const FaceHandList = object({
  request_id: nonempty,
});
export type FaceHandList = Infer<typeof FaceHandList>;

export const FaceHandSelect = object({
  request_id: nonempty,
  conversation_id: nonempty,
  hand_id: nonempty,
});
export type FaceHandSelect = Infer<typeof FaceHandSelect>;

export const FaceHandCredentialList = object({
  request_id: nonempty,
});
export type FaceHandCredentialList = Infer<typeof FaceHandCredentialList>;

export const FaceHandAdd = object({
  request_id: nonempty,
  label: nonempty,
});
export type FaceHandAdd = Infer<typeof FaceHandAdd>;

export const FaceHandRemove = object({
  request_id: nonempty,
  id: optional(uint),
  label: optional(str),
});
export type FaceHandRemove = Infer<typeof FaceHandRemove>;

export const FaceSecretKind = enumOf('env', 'file');
export type FaceSecretKind = Infer<typeof FaceSecretKind>;

export const FaceSecretMeta = object({
  id: nonempty,
  name: nonempty,
  description: str,
  kind: FaceSecretKind,
  version: positive,
  allowed_hands: array(str),
  require_confirm: bool,
  created_at: timestamp,
  updated_at: timestamp,
});
export type FaceSecretMeta = Infer<typeof FaceSecretMeta>;

export const FaceSecretList = object({
  request_id: nonempty,
});
export type FaceSecretList = Infer<typeof FaceSecretList>;

export const FaceSecretListResult = object({
  secrets: array(FaceSecretMeta),
});
export type FaceSecretListResult = Infer<typeof FaceSecretListResult>;

export const FaceSecretUpsert = object({
  request_id: nonempty,
  name: nonempty,
  description: optional(str),
  kind: FaceSecretKind,
  value: optional(str),
  value_base64: optional(str),
  allowed_hands: optional(array(str)),
  require_confirm: optional(bool),
});
export type FaceSecretUpsert = Infer<typeof FaceSecretUpsert>;
export type FaceSecretUpsertInput = Omit<FaceSecretUpsert, 'request_id'>;

export const FaceSecretUpsertResult = object({
  secret: FaceSecretMeta,
});
export type FaceSecretUpsertResult = Infer<typeof FaceSecretUpsertResult>;

export const FaceSecretVerify = object({
  request_id: nonempty,
  name: nonempty,
  candidate: optional(str),
  candidate_base64: optional(str),
});
export type FaceSecretVerify = Infer<typeof FaceSecretVerify>;
export type FaceSecretVerifyInput = Omit<FaceSecretVerify, 'request_id'>;

export const FaceSecretVerifyResult = object({
  name: nonempty,
  matched: bool,
});
export type FaceSecretVerifyResult = Infer<typeof FaceSecretVerifyResult>;

export const FaceSecretDelete = object({
  request_id: nonempty,
  name: nonempty,
});
export type FaceSecretDelete = Infer<typeof FaceSecretDelete>;

export const FaceSecretDeleteResult = object({
  name: nonempty,
  deleted: bool,
});
export type FaceSecretDeleteResult = Infer<typeof FaceSecretDeleteResult>;

export const FacePathComplete = object({
  request_id: nonempty,
  conversation_id: optional(str),
  draft_id: optional(str),
  hand_id: nonempty,
  directory: optional(str),
  prefix: optional(str),
});
export type FacePathComplete = Infer<typeof FacePathComplete>;

export const FaceReportList = object({
  request_id: nonempty,
  conversation_id: nonempty,
  before: optional(str),
  after: optional(str),
  limit: optional(uint),
});
export type FaceReportList = Infer<typeof FaceReportList>;

export const FaceRuleAnalysisSet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  rule_id: str,
  expected_revision: uint,
  enabled: bool,
  expires_at: optional(timestamp),
  allow_result: optional(bool),
});
export type FaceRuleAnalysisSet = Infer<typeof FaceRuleAnalysisSet>;

export const FaceRunCancel = object({
  request_id: nonempty,
  conversation_id: nonempty,
  run_id: nonempty,
  reason: optional(str),
});
export type FaceRunCancel = Infer<typeof FaceRunCancel>;

export const FaceRunGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  run_id: nonempty,
});
export type FaceRunGet = Infer<typeof FaceRunGet>;

export const FaceSkillList = object({
  request_id: nonempty,
  conversation_id: optional(str),
  draft_id: optional(str),
  prefix: optional(str),
});
export type FaceSkillList = Infer<typeof FaceSkillList>;

export const FaceTransientType = enumOf('chat.delta', 'run.progress', 'chat.tool.progress');
export type FaceTransientType = Infer<typeof FaceTransientType>;

export const FaceDetailMode = enumOf('transparent', 'summary');
export type FaceDetailMode = Infer<typeof FaceDetailMode>;

export const FaceSubscribe = object({
  request_id: nonempty,
  conversation_ids: optional(array(str)),
  event_types: optional(array(FaceEventType)),
  transient_types: optional(array(FaceTransientType)),
  detail_mode: optional(FaceDetailMode),
});
export type FaceSubscribe = Infer<typeof FaceSubscribe>;

export const FaceTaskCancel = object({
  request_id: nonempty,
  conversation_id: nonempty,
  task_id: nonempty,
  reason: optional(str),
});
export type FaceTaskCancel = Infer<typeof FaceTaskCancel>;

export const FaceTaskGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  task_id: nonempty,
});
export type FaceTaskGet = Infer<typeof FaceTaskGet>;

export const TaskStatus = enumOf('pending', 'running', 'succeeded', 'failed', 'cancelled', 'timed_out', 'lost');
export type TaskStatus = Infer<typeof TaskStatus>;

export const FaceTaskList = object({
  request_id: nonempty,
  conversation_id: nonempty,
  hand_id: optional(str),
  statuses: optional(array(TaskStatus)),
  cursor: optional(str),
  limit: optional(uint),
});
export type FaceTaskList = Infer<typeof FaceTaskList>;

export const FaceTaskLog = object({
  request_id: nonempty,
  conversation_id: nonempty,
  task_id: nonempty,
  offset: uint,
  limit: uint,
});
export type FaceTaskLog = Infer<typeof FaceTaskLog>;

export const FaceTaskResult = object({
  request_id: nonempty,
  conversation_id: nonempty,
  task_id: nonempty,
});
export type FaceTaskResult = Infer<typeof FaceTaskResult>;

export const FaceToolOutputList = object({
  request_id: nonempty,
  conversation_id: nonempty,
  before_seq: optional(uint),
  limit: optional(uint),
});
export type FaceToolOutputList = Infer<typeof FaceToolOutputList>;

export const FaceToolOutputRead = object({
  request_id: nonempty,
  conversation_id: nonempty,
  output_id: str,
  offset: optional(uint),
  limit: optional(uint),
});
export type FaceToolOutputRead = Infer<typeof FaceToolOutputRead>;

export const FaceArtifactList = object({
  request_id: nonempty,
  conversation_id: nonempty,
  cursor: optional(str),
  limit: optional(uint),
});
export type FaceArtifactList = Infer<typeof FaceArtifactList>;

export const FaceArtifactGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  artifact_id: nonempty,
});
export type FaceArtifactGet = Infer<typeof FaceArtifactGet>;

export const FaceArtifactDelete = FaceArtifactGet;
export type FaceArtifactDelete = FaceArtifactGet;

export const FaceWorkControl = object({
  request_id: nonempty,
  conversation_id: nonempty,
  work_id: nonempty,
  expected_version: uint,
});
export type FaceWorkControl = Infer<typeof FaceWorkControl>;

export const FaceWorkCreate = object({
  request_id: nonempty,
  conversation_id: nonempty,
  failed_task_id: str,
  baseline_task_id: str,
});
export type FaceWorkCreate = Infer<typeof FaceWorkCreate>;

export const FaceWorkGet = object({
  request_id: nonempty,
  conversation_id: nonempty,
  work_id: nonempty,
});
export type FaceWorkGet = Infer<typeof FaceWorkGet>;

export const FaceWorkList = object({
  request_id: nonempty,
  conversation_id: nonempty,
  before: optional(str),
  limit: optional(uint),
});
export type FaceWorkList = Infer<typeof FaceWorkList>;

export const FaceOperation = enumOf('chat', 'chat.cancel', 'chat.steer', 'chat.stream.get', 'chat.receipt.get', 'capabilities.get', 'conversation.list', 'conversation.create', 'conversation.snapshot', 'conversation.rename', 'conversation.messages', 'subscribe', 'approval.resolve', 'run.get', 'run.cancel', 'hand.list', 'hand.get', 'hand.select', 'hand.credentials.list', 'hand.add', 'hand.remove', 'secret.list', 'secret.upsert', 'secret.verify', 'secret.delete', 'path.complete', 'skill.list', 'task.list', 'task.get', 'task.log', 'task.cancel', 'task.result', 'conversation.compact', 'conversation.compact.status', 'conversation.tool_history', 'report.list', 'tool_output.read', 'tool_output.list', 'delegation.list', 'delegation.get', 'delegation.cancel', 'work.create', 'work.get', 'work.takeover', 'work.resume', 'work.cancel', 'work.list', 'rule.analysis.set', 'model.list', 'provider.upsert', 'provider.delete', 'provider.test', 'provider.models', 'model.upsert', 'model.delete', 'model.default.set', 'conversation.settings.set', 'project.list', 'project.upsert', 'project.delete', 'settings.get', 'settings.set', 'artifact.list', 'artifact.get', 'artifact.delete');
export type FaceOperation = Infer<typeof FaceOperation>;

export const FaceAccepted = object({
  request_id: nonempty,
  chat_id: optional(str),
  conversation_id: optional(str),
  operation: FaceOperation,
  snapshot_version: optional(uint),
});
export type FaceAccepted = Infer<typeof FaceAccepted>;

export const FaceResultStatus = enumOf('succeeded', 'failed', 'cancelled', 'timed_out');
export type FaceResultStatus = Infer<typeof FaceResultStatus>;

export const FaceErrorCode = enumOf('invalid_request', 'unauthorized', 'forbidden', 'conversation_not_found', 'conflict', 'request_conflict', 'request_in_progress', 'approval_not_found', 'approval_expired', 'run_not_found', 'hand_not_found', 'task_failed', 'task_cancelled', 'task_timed_out', 'task_lost', 'task_stale', 'task_not_found', 'hand_offline', 'log_unavailable', 'busy', 'rate_limited', 'cancelled', 'timeout', 'internal_error', 'compact_unavailable', 'nothing_to_compact', 'compact_target_unreachable', 'compact_increment_too_large', 'compact_rebase_too_large', 'compact_timeout', 'compact_rate_limited', 'compact_provider_error', 'compact_invalid_response', 'compact_conflict', 'context_limit', 'compact_repair_required', 'compact_integrity_error', 'compact_unsupported_version', 'tool_output_not_found', 'delegation_not_found', 'artifact_not_found');
export type FaceErrorCode = Infer<typeof FaceErrorCode>;

export const FaceResult = object({
  request_id: nonempty,
  chat_id: optional(str),
  conversation_id: optional(str),
  status: FaceResultStatus,
  content: optional(str),
  data: optional(json),
  error_code: optional(FaceErrorCode),
  error: optional(str),
});
export type FaceResult = Infer<typeof FaceResult>;

export const FaceError = object({
  request_id: optional(str),
  conversation_id: optional(str),
  code: FaceErrorCode,
  message: nonempty,
  retryable: bool,
});
export type FaceError = Infer<typeof FaceError>;

export const MessageRole = enumOf('system', 'user', 'assistant', 'tool');
export type MessageRole = Infer<typeof MessageRole>;

export const FaceMessage = object({
  reasoning_content: optional(str),
  id: uint,
  role: MessageRole,
  content: str,
  request_id: optional(str),
  tool_id: optional(str),
  aborted: optional(bool),
  seq: positive,
  created_at: timestamp,
});
export type FaceMessage = Infer<typeof FaceMessage>;

export const ChatSummary = object({
  request_id: nonempty,
  started_at: timestamp,
});
export type ChatSummary = Infer<typeof ChatSummary>;

export const ToolDisplayState = enumOf('show', 'mask', 'hide', 'preview');
export type ToolDisplayState = Infer<typeof ToolDisplayState>;

export const ToolFieldView = object({
  state: ToolDisplayState,
  value: optional(json),
  preview: optional(str),
  bytes: optional(uint),
  truncated: optional(bool),
});
export type ToolFieldView = Infer<typeof ToolFieldView>;

export const ToolArgsView = object({
  projection_version: str,
  fields: record(ToolFieldView),
  bytes: uint,
  truncated: bool,
  warnings: nullable(array(str)),
});
export type ToolArgsView = Infer<typeof ToolArgsView>;

export const DelegationApprovalBinding = object({
  delegation_id: str,
  hand_id: nonempty,
  step: positive,
  policy_version: str,
});
export type DelegationApprovalBinding = Infer<typeof DelegationApprovalBinding>;

export const ApprovalRequest = object({
  approval_id: nonempty,
  conversation_id: nonempty,
  request_id: optional(str),
  run_id: optional(str),
  target_node: optional(str),
  tool: nonempty,
  reason: str,
  args_digest: nonempty,
  args: optional(ToolArgsView),
  projection_version: optional(str),
  scan_warnings: optional(array(str)),
  args_bytes: optional(uint),
  args_truncated: optional(bool),
  expires_at: timestamp,
  delegation: optional(DelegationApprovalBinding),
});
export type ApprovalRequest = Infer<typeof ApprovalRequest>;

export const ApprovalSummary = ApprovalRequest;
export type ApprovalSummary = Infer<typeof ApprovalSummary>;

export const RunStatus = enumOf('created', 'approved', 'sent', 'accepted', 'running', 'succeeded', 'failed', 'rejected', 'cancel_requested', 'cancelled', 'timed_out', 'lost');
export type RunStatus = Infer<typeof RunStatus>;

export const RemoteRunSummary = object({
  run_id: nonempty,
  request_id: nonempty,
  hand_id: nonempty,
  tool: nonempty,
  status: RunStatus,
  duration_ms: uint,
  created_at: timestamp,
  finished_at: optional(timestamp),
});
export type RemoteRunSummary = Infer<typeof RemoteRunSummary>;

export const TaskSummary = object({
  task_id: nonempty,
  conversation_id: nonempty,
  hand_id: nonempty,
  tool: nonempty,
  args_digest: nonempty,
  detail_mode: FaceDetailMode,
  status: TaskStatus,
  created_at: timestamp,
  started_at: optional(timestamp),
  finished_at: optional(timestamp),
  updated_at: timestamp,
  log_bytes: uint,
  truncated: bool,
  stale: bool,
  error_code: optional(FaceErrorCode),
  error: optional(str),
});
export type TaskSummary = Infer<typeof TaskSummary>;

export const ArtifactDirection = enumOf('hand_to_face', 'face_to_hand');
export type ArtifactDirection = Infer<typeof ArtifactDirection>;

export const ArtifactStatus = enumOf('ready', 'expired', 'deleted');
export type ArtifactStatus = Infer<typeof ArtifactStatus>;

export const ArtifactRef = object({
  artifact_id: nonempty,
  conversation_id: nonempty,
  direction: ArtifactDirection,
  filename: nonempty,
  title: optional(str),
  media_type: nonempty,
  size_bytes: uint,
  sha256: str,
  hand_id: optional(str),
  run_id: optional(str),
  previewable: bool,
  created_at: timestamp,
  expires_at: timestamp,
});
export type ArtifactRef = Infer<typeof ArtifactRef>;

export const FaceArtifactListResult = object({
  artifacts: array(ArtifactRef),
  next_cursor: optional(str),
});
export type FaceArtifactListResult = Infer<typeof FaceArtifactListResult>;

export const FaceArtifactGetResult = object({
  artifact: ArtifactRef,
  status: ArtifactStatus,
});
export type FaceArtifactGetResult = Infer<typeof FaceArtifactGetResult>;

export const FaceArtifactDeleteResult = object({
  artifact_id: nonempty,
  status: enumOf('deleted'),
});
export type FaceArtifactDeleteResult = Infer<typeof FaceArtifactDeleteResult>;

export type FaceArtifactReadyEventData = ArtifactRef;

export const ToolResultBlockKind = enumOf('diff', 'file_list', 'artifact');
export type ToolResultBlockKind = Infer<typeof ToolResultBlockKind>;

export const ToolResultBlock = object({
  kind: ToolResultBlockKind,
  title: optional(str),
  content: str,
  bytes: uint,
  truncated: optional(bool),
  warnings: optional(array(str)),
});
export type ToolResultBlock = Infer<typeof ToolResultBlock>;

export const ToolOutputView = object({
  stdout: optional(str),
  stderr: optional(str),
  stdout_bytes: uint,
  stderr_bytes: uint,
  output_bytes: uint,
  digest: str,
  truncated: bool,
  warnings: nullable(array(str)),
  blocks: optional(array(ToolResultBlock)),
});
export type ToolOutputView = Infer<typeof ToolOutputView>;

export const ToolHistoryProjection = object({
  request_id: nonempty,
  ordinal: positive,
  tool: nonempty,
  detail_mode: FaceDetailMode,
  args_digest: nonempty,
  args_bytes: optional(uint),
  args_truncated: optional(bool),
  args: optional(ToolArgsView),
  result: optional(ToolOutputView),
  output_bytes: optional(uint),
  output_digest: optional(str),
  truncated: optional(bool),
  error_category: optional(str),
  success: bool,
  complete: bool,
  projection_version: optional(str),
  scan_warnings: optional(array(str)),
  created_at: timestamp,
  completed_at: optional(timestamp),
});
export type ToolHistoryProjection = Infer<typeof ToolHistoryProjection>;

export const ConversationHistoryWindow = object({
  next_before_seq: optional(uint),
  tool_next_cursor: optional(str),
});
export type ConversationHistoryWindow = Infer<typeof ConversationHistoryWindow>;

export const FaceUsage = object({
  input_tokens: uint,
  cache_read_tokens: uint,
  cache_write_tokens: optional(uint),
  output_tokens: uint,
  context_window: optional(uint),
});
export type FaceUsage = Infer<typeof FaceUsage>;

export const FaceSessionUsage = object({
  last_turn: FaceUsage,
  cumulative: FaceUsage,
  turns: uint,
});
export type FaceSessionUsage = Infer<typeof FaceSessionUsage>;

export const ChatUsageEventData = object({
  request_id: nonempty,
  turn: FaceUsage,
  cumulative: FaceUsage,
  turns: uint,
  context_window: optional(uint),
});
export type ChatUsageEventData = Infer<typeof ChatUsageEventData>;

export const ConversationSnapshot = object({
  project_id: optional(str),
  usage: optional(FaceSessionUsage),
  model_id: optional(str),
  reasoning_effort: optional(FaceReasoningEffort),
  context_window: optional(uint),
  conversation_id: nonempty,
  name: nonempty,
  mode: nonempty,
  active_hand: optional(str),
  messages: array(FaceMessage),
  pending_chats: array(ChatSummary),
  pending_approvals: array(ApprovalSummary),
  active_runs: array(RemoteRunSummary),
  tasks: array(TaskSummary),
  tool_history: optional(array(ToolHistoryProjection)),
  history: optional(ConversationHistoryWindow),
  task_history_limit: uint,
  task_history_truncated: bool,
  snapshot_version: positive,
});
export type ConversationSnapshot = Infer<typeof ConversationSnapshot>;

export const FaceSnapshot = object({
  request_id: nonempty,
  snapshot: ConversationSnapshot,
});
export type FaceSnapshot = Infer<typeof FaceSnapshot>;

export const FaceEventLevel = enumOf('info', 'warn', 'error');
export type FaceEventLevel = Infer<typeof FaceEventLevel>;

export const FaceEvent = object({
  event_seq: positive,
  conversation_id: optional(str),
  request_id: optional(str),
  type: openEventType,
  source: nonempty,
  level: FaceEventLevel,
  message: nonempty,
  data: json,
  timestamp: timestamp,
});
export type FaceEvent = Infer<typeof FaceEvent>;

export const FaceChatDelta = object({
  kind: optional(enumOf('', 'text', 'thinking')),
  conversation_id: nonempty,
  request_id: nonempty,
  response_index: positive,
  seq: positive,
  offset: uint,
  delta: str,
});
export type FaceChatDelta = Infer<typeof FaceChatDelta>;

export const FaceChatStreamEnd = object({
  conversation_id: nonempty,
  request_id: nonempty,
  last_seq: uint,
  response_count: uint,
  complete: bool,
  status: FaceResultStatus,
});
export type FaceChatStreamEnd = Infer<typeof FaceChatStreamEnd>;

export const ProgressKind = enumOf('stdout', 'stderr');
export type ProgressKind = Infer<typeof ProgressKind>;

export const FaceRunProgress = object({
  conversation_id: nonempty,
  request_id: optional(str),
  run_id: nonempty,
  seq: positive,
  kind: ProgressKind,
  data: str,
  gap: bool,
});
export type FaceRunProgress = Infer<typeof FaceRunProgress>;

export const FaceChatToolProgress = object({
  conversation_id: nonempty,
  request_id: nonempty,
  tool: nonempty,
  seq: positive,
  kind: ProgressKind,
  data: str,
  gap: bool,
});
export type FaceChatToolProgress = Infer<typeof FaceChatToolProgress>;

export const ConversationSummary = object({
  project_id: optional(str),
  conversation_id: nonempty,
  name: nonempty,
  mode: nonempty,
  active_hand: optional(str),
  message_count: uint,
  updated_at: timestamp,
});
export type ConversationSummary = Infer<typeof ConversationSummary>;

export const ConversationListResult = object({
  conversations: array(ConversationSummary),
});
export type ConversationListResult = Infer<typeof ConversationListResult>;

export const ConversationCreateResult = object({
  conversation: ConversationSummary,
});
export type ConversationCreateResult = Infer<typeof ConversationCreateResult>;

export const ConversationRenameResult = object({
  conversation: ConversationSummary,
});
export type ConversationRenameResult = Infer<typeof ConversationRenameResult>;

export const FaceScope = enumOf('face:chat', 'face:sessions:read', 'face:sessions:write', 'face:runs:read', 'face:runs:cancel', 'face:runs:output', 'face:approve', 'face:hands:read', 'face:hands:manage', 'face:secrets:manage', 'face:tasks:read', 'face:tasks:cancel', 'face:paths:complete', 'face:skills:use', 'face:rules:manage', 'face:models:manage');
export type FaceScope = Infer<typeof FaceScope>;

export const FaceProfile = enumOf('observer', 'operator');
export type FaceProfile = Infer<typeof FaceProfile>;

export const FaceIdentity = object({
  id: nonempty,
  label: nonempty,
  scopes: array(FaceScope),
  profile: FaceProfile,
});
export type FaceIdentity = Infer<typeof FaceIdentity>;

export const FaceProtocolLimits = object({
  max_chat_content_bytes: uint,
  max_chat_delta_bytes: uint,
  max_chat_stream_bytes: uint,
  max_chat_stream_chunks: uint,
  max_message_list_limit: uint,
  max_tool_args_bytes: uint,
  max_tool_output_bytes: uint,
  max_artifact_bytes: optional(positive),
});
export type FaceProtocolLimits = Infer<typeof FaceProtocolLimits>;

export const FaceCapabilitiesResult = object({
  revision: positive,
  identity: FaceIdentity,
  features: array(openFeature),
  limits: FaceProtocolLimits,
});
export type FaceCapabilitiesResult = Infer<typeof FaceCapabilitiesResult>;

export const ChatStreamResponse = object({
  thinking: optional(str),
  response_index: positive,
  content: str,
  complete: bool,
});
export type ChatStreamResponse = Infer<typeof ChatStreamResponse>;

export const ChatStreamGetResult = object({
  target_request_id: nonempty,
  last_seq: uint,
  responses: array(ChatStreamResponse),
  terminal: bool,
  status: optional(FaceResultStatus),
});
export type ChatStreamGetResult = Infer<typeof ChatStreamGetResult>;

export const FaceChatReceiptState = enumOf('active', 'interrupted', 'history_committed', 'terminal', 'expired', 'unknown');
export type FaceChatReceiptState = Infer<typeof FaceChatReceiptState>;

export const ChatReceiptGetResult = object({
  target_request_id: nonempty,
  chat_id: optional(str),
  state: FaceChatReceiptState,
  history_seq: optional(uint),
  result: optional(FaceResult),
});
export type ChatReceiptGetResult = Infer<typeof ChatReceiptGetResult>;

export const ConversationMessagesResult = object({
  messages: array(FaceMessage),
  next_before_seq: optional(uint),
  has_more: bool,
});
export type ConversationMessagesResult = Infer<typeof ConversationMessagesResult>;

export const ConversationToolHistoryResult = object({
  tool_history: array(ToolHistoryProjection),
  next_cursor: optional(str),
});
export type ConversationToolHistoryResult = Infer<typeof ConversationToolHistoryResult>;

export const FaceReportSubjectKind = enumOf('task', 'approval', 'delegation', 'rule_trigger', 'work');
export type FaceReportSubjectKind = Infer<typeof FaceReportSubjectKind>;

export const FaceReportKind = enumOf('task_terminal', 'approval_action_required', 'delegation_terminal', 'rule_match', 'work_terminal');
export type FaceReportKind = Infer<typeof FaceReportKind>;

export const FaceReportOutcome = enumOf('succeeded', 'failed', 'cancelled', 'timed_out', 'lost', 'start_not_admitted', 'expired', 'interrupted');
export type FaceReportOutcome = Infer<typeof FaceReportOutcome>;

export const FaceReportEvidenceKind = enumOf('task_result', 'task_log', 'task_status', 'chat', 'run');
export type FaceReportEvidenceKind = Infer<typeof FaceReportEvidenceKind>;

export const FaceReportEvidenceRef = object({
  kind: FaceReportEvidenceKind,
  id: nonempty,
});
export type FaceReportEvidenceRef = Infer<typeof FaceReportEvidenceRef>;

export const FaceReport = object({
  report_id: str,
  subject_id: str,
  subject_kind: FaceReportSubjectKind,
  report_kind: FaceReportKind,
  outcome: FaceReportOutcome,
  needs_action: bool,
  evidence: array(FaceReportEvidenceRef),
  created_at: timestamp,
  finished_at: timestamp,
});
export type FaceReport = Infer<typeof FaceReport>;

export const FaceReportListResult = object({
  reports: array(FaceReport),
  older_cursor: optional(str),
  newer_cursor: optional(str),
  has_more: bool,
});
export type FaceReportListResult = Infer<typeof FaceReportListResult>;

export const FaceDelegationOrigin = enumOf('rule_trigger');
export type FaceDelegationOrigin = Infer<typeof FaceDelegationOrigin>;

export const FaceDelegationStatus = enumOf('queued', 'running', 'succeeded', 'failed', 'cancelled', 'interrupted', 'awaiting_approval');
export type FaceDelegationStatus = Infer<typeof FaceDelegationStatus>;

export const FaceDelegation = object({
  delegation_id: str,
  parent_chat_id: optional(str),
  origin: optional(FaceDelegationOrigin),
  trigger_id: optional(str),
  source_report_id: optional(str),
  hand_id: nonempty,
  version: positive,
  status: FaceDelegationStatus,
  reason: optional(str),
  created_at: timestamp,
  started_at: optional(timestamp),
  cancel_requested_at: optional(timestamp),
  finished_at: optional(timestamp),
  report_id: optional(str),
  approval_id: optional(str),
  approval_granted: optional(bool),
  conclusion: optional(str),
  evidence: optional(array(FaceReportEvidenceRef)),
  needs_action: bool,
});
export type FaceDelegation = Infer<typeof FaceDelegation>;

export const FaceDelegationListResult = object({
  delegations: array(FaceDelegation),
  next_cursor: optional(str),
});
export type FaceDelegationListResult = Infer<typeof FaceDelegationListResult>;

export const WorkStatus = enumOf('queued', 'running', 'succeeded', 'failed', 'interrupted', 'cancelled');
export type WorkStatus = Infer<typeof WorkStatus>;

export const WorkControlState = enumOf('stopping', 'paused', 'cancelling');
export type WorkControlState = Infer<typeof WorkControlState>;

export const WorkStepStatus = enumOf('pending', 'queued', 'running', 'succeeded', 'failed', 'interrupted', 'skipped');
export type WorkStepStatus = Infer<typeof WorkStepStatus>;

export const FaceWorkStep = object({
  ordinal: positive,
  hand_id: nonempty,
  task_id: nonempty,
  status: WorkStepStatus,
  attempt_id: optional(str),
  conclusion: optional(str),
  evidence: optional(array(FaceReportEvidenceRef)),
});
export type FaceWorkStep = Infer<typeof FaceWorkStep>;

export const FaceWork = object({
  work_id: nonempty,
  version: positive,
  status: WorkStatus,
  report_id: optional(str),
  control_state: optional(WorkControlState),
  control_allowed: optional(bool),
  cancel_allowed: optional(bool),
  steps: array(FaceWorkStep),
});
export type FaceWork = Infer<typeof FaceWork>;

export const FaceWorkListResult = object({
  works: array(FaceWork),
  next_before: optional(str),
});
export type FaceWorkListResult = Infer<typeof FaceWorkListResult>;

export const FaceRuleAnalysisSetResult = object({
  rule_id: str,
  revision: positive,
  enabled: bool,
  expires_at: optional(timestamp),
  allow_result: optional(bool),
});
export type FaceRuleAnalysisSetResult = Infer<typeof FaceRuleAnalysisSetResult>;

export const ToolInfo = object({
  name: nonempty,
  description: str,
  parameters: nullable(record(json)),
});
export type ToolInfo = Infer<typeof ToolInfo>;

export const SandboxMode = enumOf('auto', 'read-only', 'workspace-write', 'danger-full-access');
export type SandboxMode = Infer<typeof SandboxMode>;

export const SandboxBackend = enumOf('bwrap', 'seatbelt', 'none');
export type SandboxBackend = Infer<typeof SandboxBackend>;

export const SandboxInfo = object({
  mode: SandboxMode,
  backend: SandboxBackend,
  allow_network: bool,
  available: bool,
});
export type SandboxInfo = Infer<typeof SandboxInfo>;

export const HandSummary = object({
  hand_id: nonempty,
  hostname: nonempty,
  os: nonempty,
  arch: nonempty,
  work_dir: optional(str),
  connected: bool,
  tools: optional(array(ToolInfo)),
  sandbox: optional(SandboxInfo),
});
export type HandSummary = Infer<typeof HandSummary>;

export const HandListResult = object({
  hands: array(HandSummary),
});
export type HandListResult = Infer<typeof HandListResult>;

export const HandGetResult = object({
  hand: HandSummary,
});
export type HandGetResult = Infer<typeof HandGetResult>;

export const HandSelectResult = object({
  conversation_id: nonempty,
  active_hand: str,
});
export type HandSelectResult = Infer<typeof HandSelectResult>;

export const FaceHandCredentialSummary = object({
  id: positive,
  label: nonempty,
  created_at: timestamp,
  connected: bool,
});
export type FaceHandCredentialSummary = Infer<typeof FaceHandCredentialSummary>;

export const FaceHandCredentialListResult = object({
  credentials: array(FaceHandCredentialSummary),
  hand_url: optional(str),
});
export type FaceHandCredentialListResult = Infer<typeof FaceHandCredentialListResult>;

export const FaceHandAddResult = object({
  id: positive,
  label: nonempty,
  token: nonempty,
  application_key: nonempty,
  created_at: timestamp,
  hand_url: optional(str),
});
export type FaceHandAddResult = Infer<typeof FaceHandAddResult>;

export const FaceHandRemoveResult = object({
  id: positive,
  label: nonempty,
  disconnected: bool,
});
export type FaceHandRemoveResult = Infer<typeof FaceHandRemoveResult>;

export const PathCandidate = object({
  path: str,
  name: nonempty,
  is_dir: bool,
  size: optional(uint),
});
export type PathCandidate = Infer<typeof PathCandidate>;

export const PathCompleteResult = object({
  hand_id: nonempty,
  directory: str,
  candidates: array(PathCandidate),
  truncated: bool,
});
export type PathCompleteResult = Infer<typeof PathCompleteResult>;

export const SkillSummary = object({
  name: nonempty,
  description: str,
  revision: positive,
  digest: str,
});
export type SkillSummary = Infer<typeof SkillSummary>;

export const SkillListResult = object({
  skills: array(SkillSummary),
});
export type SkillListResult = Infer<typeof SkillListResult>;

export const RunGetResult = object({
  run: RemoteRunSummary,
});
export type RunGetResult = Infer<typeof RunGetResult>;

export const TaskListResult = object({
  tasks: array(TaskSummary),
  next_cursor: optional(str),
});
export type TaskListResult = Infer<typeof TaskListResult>;

export const TaskGetResult = object({
  task: TaskSummary,
});
export type TaskGetResult = Infer<typeof TaskGetResult>;

export const TaskLogResult = object({
  task_id: nonempty,
  offset: uint,
  next_offset: uint,
  data: base64,
  data_bytes: optional(uint),
  digest: optional(str),
  eof: bool,
  truncated: bool,
});
export type TaskLogResult = Infer<typeof TaskLogResult>;

export const ToolOutputStatus = enumOf('available', 'expired', 'unavailable', 'unsupported');
export type ToolOutputStatus = Infer<typeof ToolOutputStatus>;

export const ToolOutputPage = object({
  output_id: str,
  status: ToolOutputStatus,
  offset: uint,
  next_offset: uint,
  data: optional(str),
  total_bytes: uint,
  digest: optional(str),
  eof: bool,
});
export type ToolOutputPage = Infer<typeof ToolOutputPage>;

export const ToolOutputReference = object({
  output_id: str,
  status: ToolOutputStatus,
  message_seq: uint,
  total_bytes: uint,
  digest: optional(str),
});
export type ToolOutputReference = Infer<typeof ToolOutputReference>;

export const FaceToolOutputListResult = object({
  outputs: array(ToolOutputReference),
  next_before_seq: optional(uint),
});
export type FaceToolOutputListResult = Infer<typeof FaceToolOutputListResult>;

export const TaskCancelStatus = enumOf('cancelled', 'already_done', 'unknown_task', 'failed');
export type TaskCancelStatus = Infer<typeof TaskCancelStatus>;

export const FaceTaskCancelResult = object({
  outcome: TaskCancelStatus,
  task: TaskSummary,
});
export type FaceTaskCancelResult = Infer<typeof FaceTaskCancelResult>;

export const TaskResultResult = object({
  task_id: nonempty,
  blocks: array(ToolResultBlock),
});
export type TaskResultResult = Infer<typeof TaskResultResult>;

export const FaceCompactGenerationMode = enumOf('full', 'incremental', 'rebase');
export type FaceCompactGenerationMode = Infer<typeof FaceCompactGenerationMode>;

export const FaceCompactResult = object({
  summary_id: str,
  from_seq: uint,
  to_seq: uint,
  before_estimated_tokens: uint,
  after_estimated_tokens: uint,
  target_tokens: optional(uint),
  target_met: optional(bool),
  requested_keep_messages: optional(uint),
  retained_message_count: optional(uint),
  safety_retained_extra: optional(uint),
  capacity_retained_extra: optional(uint),
  retained_from_seq: uint,
  retained_to_seq: uint,
  generation_mode: FaceCompactGenerationMode,
  context_version: uint,
  reused: bool,
});
export type FaceCompactResult = Infer<typeof FaceCompactResult>;

export const CompactOperationState = enumOf('idle', 'chat_preparing', 'compacting_for_chat', 'chat_running', 'compacting_manual', 'compacting_auto', 'mutating_context');
export type CompactOperationState = Infer<typeof CompactOperationState>;

export const FaceCompactStatus = object({
  enabled: bool,
  automatic: bool,
  operation_state: CompactOperationState,
  summary_id: str,
  covered_from_seq: uint,
  covered_to_seq: uint,
  last_seq: uint,
  message_count: uint,
  context_message_count: uint,
  summary_node_count: uint,
  summary_storage_bytes: uint,
  summary_bytes: uint,
  source_estimated_tokens: uint,
  summary_estimated_tokens: uint,
  compression_ratio: finite,
  generation_mode: maybeEmpty(FaceCompactGenerationMode),
  candidate_generation_mode: maybeEmpty(FaceCompactGenerationMode),
  configured_summary_provider_id: str,
  configured_summary_model_id: str,
  active_summary_provider_id: str,
  active_summary_model_id: str,
  estimated_tokens: uint,
  input_budget: uint,
  reserved_output_tokens: uint,
  high_limit: uint,
  low_target: uint,
  compressible_from_seq: uint,
  compressible_to_seq: uint,
  retained_from_seq: uint,
  retained_to_seq: uint,
  pending: bool,
  pending_attempt: uint,
  pending_not_before: uint,
  summary_input_budget: uint,
  required_summary_input_estimated_tokens: uint,
  context_version: uint,
  projection_version: str,
  policy_version: str,
  profile: str,
  active_projection_version: str,
  active_policy_version: str,
  active_profile: str,
  compact_degraded: bool,
  blocker: maybeEmpty(FaceErrorCode),
  warnings: nullable(array(str)),
});
export type FaceCompactStatus = Infer<typeof FaceCompactStatus>;

export const ChatStartedEventData = object({
  request_id: nonempty,
});
export type ChatStartedEventData = Infer<typeof ChatStartedEventData>;

export const ChatToolCalledEventData = object({
  request_id: nonempty,
  tool: nonempty,
  args_digest: nonempty,
  args: optional(ToolArgsView),
  projection_version: optional(str),
  scan_warnings: optional(array(str)),
  args_bytes: optional(uint),
  args_truncated: optional(bool),
});
export type ChatToolCalledEventData = Infer<typeof ChatToolCalledEventData>;

export const ChatToolCompletedEventData = object({
  request_id: nonempty,
  tool: nonempty,
  success: bool,
  result: optional(ToolOutputView),
  projection_version: optional(str),
  scan_warnings: optional(array(str)),
  output_bytes: optional(uint),
  output_digest: optional(str),
  truncated: optional(bool),
  error_category: optional(str),
});
export type ChatToolCompletedEventData = Infer<typeof ChatToolCompletedEventData>;

export const ChatCompletedEventData = object({
  request_id: nonempty,
});
export type ChatCompletedEventData = Infer<typeof ChatCompletedEventData>;

export const ChatFailedEventData = object({
  request_id: nonempty,
  code: FaceErrorCode,
});
export type ChatFailedEventData = Infer<typeof ChatFailedEventData>;

export const ChatCancelledEventData = object({
  request_id: nonempty,
  reason: optional(str),
});
export type ChatCancelledEventData = Infer<typeof ChatCancelledEventData>;

export const ApprovalRequestedEventData = ApprovalRequest;
export type ApprovalRequestedEventData = Infer<typeof ApprovalRequestedEventData>;

export const ApprovalResolvedEventData = object({
  approval_id: nonempty,
  decision: FaceApprovalDecision,
  actor: nonempty,
  delegation: optional(DelegationApprovalBinding),
});
export type ApprovalResolvedEventData = Infer<typeof ApprovalResolvedEventData>;

export const RemoteRunChangedEventData = object({
  run_id: nonempty,
  hand_id: nonempty,
  tool: nonempty,
  status: RunStatus,
  duration_ms: uint,
});
export type RemoteRunChangedEventData = Infer<typeof RemoteRunChangedEventData>;

export const HandConnectedEventData = object({
  hand_id: nonempty,
  hostname: nonempty,
  os: nonempty,
  arch: nonempty,
});
export type HandConnectedEventData = Infer<typeof HandConnectedEventData>;

export const HandDisconnectedEventData = object({
  hand_id: nonempty,
});
export type HandDisconnectedEventData = Infer<typeof HandDisconnectedEventData>;

export const ConversationChangedEventData = object({
  conversation_id: nonempty,
  snapshot_version: positive,
});
export type ConversationChangedEventData = Infer<typeof ConversationChangedEventData>;

export const FaceReportChangedEventData = object({
  report_id: str,
  subject_kind: FaceReportSubjectKind,
});
export type FaceReportChangedEventData = Infer<typeof FaceReportChangedEventData>;

export const FaceDelegationChangedEventData = object({
  delegation_id: str,
  version: positive,
});
export type FaceDelegationChangedEventData = Infer<typeof FaceDelegationChangedEventData>;

export const TaskChangedEventData = TaskSummary;
export type TaskChangedEventData = Infer<typeof TaskChangedEventData>;

export const FaceCompactTrigger = enumOf('manual', 'automatic');
export type FaceCompactTrigger = Infer<typeof FaceCompactTrigger>;

export const CompactRequestedEventData = object({
  trigger: FaceCompactTrigger,
});
export type CompactRequestedEventData = Infer<typeof CompactRequestedEventData>;

export const CompactStartedEventData = object({
  trigger: FaceCompactTrigger,
  from_seq: uint,
  to_seq: uint,
  generation_mode: FaceCompactGenerationMode,
  source_digest: str,
  attempt: uint,
});
export type CompactStartedEventData = Infer<typeof CompactStartedEventData>;

export const CompactCompletedEventData = object({
  trigger: FaceCompactTrigger,
  summary_id: str,
  from_seq: uint,
  to_seq: uint,
  before_estimated_tokens: uint,
  after_estimated_tokens: uint,
  summary_bytes: uint,
  source_digest: str,
  duration_ms: uint,
  context_version: uint,
  reused: bool,
});
export type CompactCompletedEventData = Infer<typeof CompactCompletedEventData>;

export const CompactFailedEventData = object({
  trigger: FaceCompactTrigger,
  reason: FaceErrorCode,
  duration_ms: uint,
  retry_scheduled: bool,
  from_seq: optional(uint),
  to_seq: optional(uint),
  source_digest: optional(str),
  pending_attempt: optional(uint),
  retry_not_before: optional(uint),
});
export type CompactFailedEventData = Infer<typeof CompactFailedEventData>;

export const commandSchemas = {
  'face.artifact.list': FaceArtifactList,
  'face.artifact.get': FaceArtifactGet,
  'face.artifact.delete': FaceArtifactDelete,
  'face.approval.resolve': FaceApprovalResolve,
  'face.capabilities.get': FaceCapabilitiesGet,
  'face.chat': FaceChat,
  'face.chat.cancel': FaceChatCancel,
  [FaceCommand.ChatSteer]: FaceChatSteer,
  'face.chat.receipt.get': FaceChatReceiptGet,
  'face.chat.stream.get': FaceChatStreamGet,
  'face.conversation.compact': FaceConversationCompact,
  'face.conversation.compact.status': FaceCompactStatusGet,
  'face.conversation.create': FaceConversationCreate,
  'face.conversation.list': FaceConversationList,
  'face.conversation.messages': FaceConversationMessages,
  'face.conversation.rename': FaceConversationRename,
  'face.conversation.settings.set': FaceConversationSettingsSet,
  'face.conversation.snapshot': FaceConversationSnapshot,
  'face.conversation.tool_history': FaceConversationToolHistory,
  'face.delegation.cancel': FaceDelegationCancel,
  'face.delegation.get': FaceDelegationGet,
  'face.delegation.list': FaceDelegationList,
  'face.hand.get': FaceHandGet,
  'face.hand.list': FaceHandList,
  'face.hand.select': FaceHandSelect,
  'face.hand.credentials.list': FaceHandCredentialList,
  'face.hand.add': FaceHandAdd,
  'face.hand.remove': FaceHandRemove,
  'face.secret.list': FaceSecretList,
  'face.secret.upsert': FaceSecretUpsert,
  'face.secret.verify': FaceSecretVerify,
  'face.secret.delete': FaceSecretDelete,
  'face.model.default.set': FaceModelDefaultSet,
  'face.model.delete': FaceModelDelete,
  'face.model.list': FaceModelList,
  'face.model.upsert': FaceModelUpsert,
  'face.path.complete': FacePathComplete,
  'face.project.delete': FaceProjectDelete,
  'face.project.list': FaceProjectList,
  'face.project.upsert': FaceProjectUpsert,
  'face.provider.delete': FaceProviderDelete,
  'face.provider.models': FaceProviderModels,
  'face.provider.test': FaceProviderTest,
  'face.provider.upsert': FaceProviderUpsert,
  'face.report.list': FaceReportList,
  'face.rule.analysis.set': FaceRuleAnalysisSet,
  'face.run.cancel': FaceRunCancel,
  'face.run.get': FaceRunGet,
  'face.settings.get': FaceSettingsGet,
  'face.settings.set': FaceSettingsSet,
  'face.skill.list': FaceSkillList,
  'face.subscribe': FaceSubscribe,
  'face.task.cancel': FaceTaskCancel,
  'face.task.get': FaceTaskGet,
  'face.task.list': FaceTaskList,
  'face.task.log': FaceTaskLog,
  'face.task.result': FaceTaskResult,
  'face.tool_output.list': FaceToolOutputList,
  'face.tool_output.read': FaceToolOutputRead,
  'face.work.cancel': FaceWorkControl,
  'face.work.create': FaceWorkCreate,
  'face.work.get': FaceWorkGet,
  'face.work.list': FaceWorkList,
  'face.work.resume': FaceWorkControl,
  'face.work.takeover': FaceWorkControl,
} as const;

export const serverSchemas = {
  'face.accepted': FaceAccepted,
  'face.chat.delta': FaceChatDelta,
  'face.chat.stream.end': FaceChatStreamEnd,
  'face.chat.tool.progress': FaceChatToolProgress,
  'face.error': FaceError,
  'face.event': FaceEvent,
  'face.result': FaceResult,
  'face.run.progress': FaceRunProgress,
  'face.snapshot': FaceSnapshot,
} as const;

export const resultSchemas = {
  'artifact.list': FaceArtifactListResult,
  'artifact.get': FaceArtifactGetResult,
  'artifact.delete': FaceArtifactDeleteResult,
  'capabilities.get': FaceCapabilitiesResult,
  'chat.receipt.get': ChatReceiptGetResult,
  'chat.stream.get': ChatStreamGetResult,
  'chat.steer': FaceChatSteerResult,
  'conversation.compact': FaceCompactResult,
  'conversation.compact.status': FaceCompactStatus,
  'conversation.create': ConversationCreateResult,
  'conversation.list': ConversationListResult,
  'conversation.messages': ConversationMessagesResult,
  'conversation.rename': ConversationRenameResult,
  'conversation.settings.set': FaceConversationSettingsResult,
  'conversation.tool_history': ConversationToolHistoryResult,
  'delegation.cancel': FaceDelegation,
  'delegation.get': FaceDelegation,
  'delegation.list': FaceDelegationListResult,
  'hand.get': HandGetResult,
  'hand.list': HandListResult,
  'hand.select': HandSelectResult,
  'hand.credentials.list': FaceHandCredentialListResult,
  'hand.add': FaceHandAddResult,
  'hand.remove': FaceHandRemoveResult,
  'secret.list': FaceSecretListResult,
  'secret.upsert': FaceSecretUpsertResult,
  'secret.verify': FaceSecretVerifyResult,
  'secret.delete': FaceSecretDeleteResult,
  'model.default.set': FaceModelView,
  'model.delete': object({}),
  'model.list': FaceModelListResult,
  'model.upsert': FaceModelView,
  'path.complete': PathCompleteResult,
  'project.delete': object({}),
  'project.list': FaceProjectListResult,
  'project.upsert': FaceProject,
  'provider.delete': object({}),
  'provider.models': FaceProviderModelsResult,
  'provider.test': FaceProviderTestResult,
  'provider.upsert': FaceProviderView,
  'report.list': FaceReportListResult,
  'rule.analysis.set': FaceRuleAnalysisSetResult,
  'run.get': RunGetResult,
  'settings.get': FaceSettingsResult,
  'settings.set': FaceSettingsResult,
  'skill.list': SkillListResult,
  'task.cancel': FaceTaskCancelResult,
  'task.get': TaskGetResult,
  'task.list': TaskListResult,
  'task.log': TaskLogResult,
  'task.result': TaskResultResult,
  'tool_output.list': FaceToolOutputListResult,
  'tool_output.read': ToolOutputPage,
  'work.cancel': FaceWork,
  'work.create': FaceWork,
  'work.get': FaceWork,
  'work.list': FaceWorkListResult,
  'work.resume': FaceWork,
  'work.takeover': FaceWork,
} as const;

export const eventDataSchemas = {
  'artifact.ready': ArtifactRef,
  'approval.requested': ApprovalRequestedEventData,
  'approval.resolved': ApprovalResolvedEventData,
  'chat.cancelled': ChatCancelledEventData,
  'chat.completed': ChatCompletedEventData,
  'chat.failed': ChatFailedEventData,
  'chat.started': ChatStartedEventData,
  'chat.tool_called': ChatToolCalledEventData,
  'chat.tool_completed': ChatToolCompletedEventData,
  'chat.usage': ChatUsageEventData,
  'chat.steered': FaceChatSteered,
  'compact.completed': CompactCompletedEventData,
  'compact.failed': CompactFailedEventData,
  'compact.requested': CompactRequestedEventData,
  'compact.started': CompactStartedEventData,
  'conversation.changed': ConversationChangedEventData,
  'delegation.changed': FaceDelegationChangedEventData,
  'hand.connected': HandConnectedEventData,
  'hand.disconnected': HandDisconnectedEventData,
  'remote_run.changed': RemoteRunChangedEventData,
  'report.changed': FaceReportChangedEventData,
  'task.changed': TaskChangedEventData,
} as const;
