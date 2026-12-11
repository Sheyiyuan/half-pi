import { Engine, type FaceWebSDKOptions } from "./engine/sdk.js";
import type { FaceSDKExtension } from "./extensions/registry.js";
import type { ChatActions } from "./stores/chat.js";
import type { DomainActions, ModelsActions as EngineModelsActions, ProjectsActions, SettingsActions } from "./stores/actions.js";
import type { FaceSDKState } from "./stores/state.js";
import type { ArtifactsActions as EngineArtifactsActions, ArtifactUploadFile } from "./stores/artifacts.js";
import type { ConnectCredentials } from "./transport/transport.js";
import type { SessionInfo } from "./engine/session.js";

export type * from "./protocol/wire.js";
export type { CommandType, CommandPayload, Operation, ResultOperation, ResultData, DomainEvent, DomainEventType, ServerMessageType, ServerMessage, ServerPayload } from "./protocol/validators.js";
export {
  FaceCommand, FaceFeature, FaceSecretKind, FaceSecurityMode,
  MAX_CHAT_ARTIFACT_IDS, MAX_FACE_SECRET_VALUE_BYTES, MIN_FACE_SECRET_VALUE_BYTES,
} from "./protocol/wire.js";
export { commandPath, validateCommand, validateResultData, validateServerMessage, serverMessageTypes } from "./protocol/validators.js";
export { sanitizeControlChars } from "./protocol/schema.js";
export { isArtifactPreviewMediaType, parseArtifactRef, validArtifactFilename, validChatArtifactIDs } from "./protocol/artifacts.js";
export { DirectMindTransport } from "./transport/direct.js";
export type { DirectMindTransportOptions } from "./transport/direct.js";
export { TransportError, FaceCommandError, SDKError } from "./transport/transport.js";
export type {
  ArtifactBlob,
  ArtifactTransferOptions,
  ArtifactTransferProgress,
  ArtifactTransferProgressCallback,
  ConnectCredentials,
  FaceSession,
  MindTransport,
  EventStreamListener,
  TransportErrorCode,
} from "./transport/transport.js";
export type { BroadcastChannelFactory, TabChannel } from "./engine/tabs.js";
export type { ExtensionRuntimeContext, FaceCapabilities, FaceSDKExtension } from "./extensions/registry.js";
export type { ArtifactView, FaceSDKState, ChatStream, Draft, Notice, Diagnostic } from "./stores/state.js";
export type { FaceSettingsUpdate, WorkWatchOptions } from "./stores/actions.js";
export type { ChatOptions } from "./stores/chat.js";
export type { ArtifactUploadFile, FaceWebSDKOptions, SessionInfo };
export { MIND_ALWAYS_ON_FEATURES, WEB_OPT_IN_FEATURES } from "./engine/capabilities.js";

export type ConversationActions = DomainActions["conversations"];
export type ApprovalActions = DomainActions["approvals"];
export type HandActions = DomainActions["hands"];
export type SecretActions = DomainActions["secrets"];
export type ExecutionActions = DomainActions["executions"];
export type WorkActions = DomainActions["work"];
export type ModelsActions = Pick<EngineModelsActions, "refresh" | "upsertProvider" | "deleteProvider" |
  "testProvider" | "discoverProviderModels" | "upsertModel" | "deleteModel" | "setDefaultModel" | "setConversationSettings">;
export type ProjectActions = Pick<ProjectsActions, "refresh" | "upsert" | "delete">;
export type WorkspaceSettingsActions = Pick<SettingsActions, "refresh" | "update">;
export type ReportActions = DomainActions["reports"];
export type ArtifactsActions = Pick<EngineArtifactsActions, "list" | "get" | "delete" | "fetchBlob" | "download" | "upload">;
export type { ChatActions } from "./stores/chat.js";

export interface FaceWebSDK {
  connect(credentials: ConnectCredentials): Promise<SessionInfo>;
  disconnect(): Promise<void>;
  /** @deprecated Each tab is already independent. This method resolves immediately. */
  claimActiveTab(): Promise<void>;
  dispose(): void;
  getState(): FaceSDKState;
  subscribe(listener: () => void): () => void;
  registerExtension(extension: FaceSDKExtension): () => void;
  readonly conversations: ConversationActions;
  readonly chat: Pick<ChatActions, "send" | "steer" | "cancel" | "updateDraft" | "saveScrollAnchor">;
  readonly approvals: ApprovalActions;
  readonly hands: HandActions;
  readonly secrets: SecretActions;
  readonly executions: ExecutionActions;
  readonly work: WorkActions;
  readonly reports: ReportActions;
  readonly models: ModelsActions;
  readonly projects: ProjectActions;
  readonly settings: WorkspaceSettingsActions;
  readonly artifacts: ArtifactsActions;
}

export function createFaceWebSDK(options: FaceWebSDKOptions = {}): FaceWebSDK {
  const engine = new Engine(options);
  const { artifacts, domains, chats } = engine;
  return {
    connect: engine.connect, disconnect: engine.disconnect, claimActiveTab: engine.claimActiveTab,
    dispose: engine.dispose, getState: engine.getState, subscribe: engine.subscribe, registerExtension: engine.registerExtension,
    conversations: domains.conversations,
    models: {
      refresh: engine.models.refresh, upsertProvider: engine.models.upsertProvider, deleteProvider: engine.models.deleteProvider,
      testProvider: engine.models.testProvider, discoverProviderModels: engine.models.discoverProviderModels,
      upsertModel: engine.models.upsertModel, deleteModel: engine.models.deleteModel,
      setDefaultModel: engine.models.setDefaultModel, setConversationSettings: engine.models.setConversationSettings,
    },
    projects: { refresh: engine.projects.refresh, upsert: engine.projects.upsert, delete: engine.projects.delete },
    settings: { refresh: engine.settings.refresh, update: engine.settings.update },
    artifacts: {
      list: artifacts.list, get: artifacts.get, delete: artifacts.delete,
      fetchBlob: artifacts.fetchBlob, download: artifacts.download, upload: artifacts.upload,
    },
    chat: { send: chats.send, steer: chats.steer, cancel: chats.cancel, updateDraft: chats.updateDraft, saveScrollAnchor: chats.saveScrollAnchor },
    approvals: domains.approvals, hands: domains.hands, secrets: domains.secrets,
    executions: domains.executions, work: domains.work, reports: domains.reports,
  };
}
