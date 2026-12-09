import { Engine, type FaceWebSDKOptions } from "./engine/sdk.js";
import type { FaceSDKExtension } from "./extensions/registry.js";
import type { ChatActions } from "./stores/chat.js";
import type { DomainActions, ModelsActions as EngineModelsActions, ProjectsActions, SettingsActions } from "./stores/actions.js";
import type { FaceSDKState } from "./stores/state.js";
import type { ConnectCredentials } from "./transport/transport.js";
import type { SessionInfo } from "./engine/session.js";

export type * from "./protocol/wire.js";
export type { CommandType, CommandPayload, Operation, ResultOperation, ResultData, DomainEvent, DomainEventType, ServerMessageType, ServerMessage, ServerPayload } from "./protocol/validators.js";
export { FaceCommand, FaceFeature, FaceSecurityMode } from "./protocol/wire.js";
export { commandPath, validateCommand, validateResultData, validateServerMessage, serverMessageTypes } from "./protocol/validators.js";
export { sanitizeControlChars } from "./protocol/schema.js";
export { DirectMindTransport } from "./transport/direct.js";
export type { DirectMindTransportOptions } from "./transport/direct.js";
export { TransportError, FaceCommandError, SDKError } from "./transport/transport.js";
export type { ConnectCredentials, MindTransport, EventStreamListener, TransportErrorCode } from "./transport/transport.js";
export type { BroadcastChannelFactory, TabChannel } from "./engine/tabs.js";
export type { ExtensionRuntimeContext, FaceCapabilities, FaceSDKExtension } from "./extensions/registry.js";
export type { FaceSDKState, ChatStream, Draft, Notice, Diagnostic } from "./stores/state.js";
export type { FaceSettingsUpdate, WorkWatchOptions } from "./stores/actions.js";
export type { ChatOptions } from "./stores/chat.js";
export type { FaceWebSDKOptions, SessionInfo };
export { MIND_ALWAYS_ON_FEATURES, WEB_OPT_IN_FEATURES } from "./engine/capabilities.js";

export type ConversationActions = DomainActions["conversations"];
export type ApprovalActions = DomainActions["approvals"];
export type HandActions = DomainActions["hands"];
export type ExecutionActions = DomainActions["executions"];
export type WorkActions = DomainActions["work"];
export type ModelsActions = Pick<EngineModelsActions, "refresh" | "upsertProvider" | "deleteProvider" |
  "testProvider" | "discoverProviderModels" | "upsertModel" | "deleteModel" | "setDefaultModel" | "setConversationSettings">;
export type ProjectActions = Pick<ProjectsActions, "refresh" | "upsert" | "delete">;
export type WorkspaceSettingsActions = Pick<SettingsActions, "refresh" | "update">;
export type ReportActions = DomainActions["reports"];
export type { ChatActions } from "./stores/chat.js";

export interface FaceWebSDK {
  connect(credentials: ConnectCredentials): Promise<SessionInfo>;
  disconnect(): Promise<void>;
  claimActiveTab(): Promise<void>;
  dispose(): void;
  getState(): FaceSDKState;
  subscribe(listener: () => void): () => void;
  registerExtension(extension: FaceSDKExtension): () => void;
  readonly conversations: ConversationActions;
  readonly chat: Pick<ChatActions, "send" | "steer" | "cancel" | "updateDraft" | "saveScrollAnchor">;
  readonly approvals: ApprovalActions;
  readonly hands: HandActions;
  readonly executions: ExecutionActions;
  readonly work: WorkActions;
  readonly reports: ReportActions;
  readonly models: ModelsActions;
  readonly projects: ProjectActions;
  readonly settings: WorkspaceSettingsActions;
}

export function createFaceWebSDK(options: FaceWebSDKOptions = {}): FaceWebSDK {
  const engine = new Engine(options);
  const { domains, chats } = engine;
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
    chat: { send: chats.send, steer: chats.steer, cancel: chats.cancel, updateDraft: chats.updateDraft, saveScrollAnchor: chats.saveScrollAnchor },
    approvals: domains.approvals, hands: domains.hands, executions: domains.executions, work: domains.work, reports: domains.reports,
  };
}
