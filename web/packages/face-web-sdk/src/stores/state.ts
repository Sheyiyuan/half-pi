import type {
  ApprovalRequest, ApprovalResolvedEventData, ArtifactRef, ArtifactStatus, ChatStreamResponse, ConversationSummary, ConversationSnapshot,
  FaceCapabilitiesResult, FaceConversationSettingsResult, FaceModelListResult, FaceChat, FaceChatToolProgress, FaceMessage, FaceReport, FaceErrorCode, FaceResultStatus,
  FaceProject, FaceRunProgress, FaceSessionUsage, FaceSettingsResult, FaceWork, HandSummary,
  RemoteRunChangedEventData, RemoteRunSummary, TaskLogResult,
  TaskSummary, ToolHistoryProjection, ToolOutputPage, ToolOutputReference, ToolResultBlock,
} from "../protocol/wire.js";
import type { DomainEvent, ServerMessageType } from "../protocol/validators.js";

export type DeepReadonly<T, Depth extends 1[] = []> = Depth["length"] extends 12
  ? Readonly<T>
  : T extends object ? { readonly [K in keyof T]: DeepReadonly<T[K], [...Depth, 1]> } : T;
export type FaceSDKState = DeepReadonly<State>;

export interface Notice {
  readonly code: string;
  readonly conversationId?: string;
}
export interface Diagnostic {
  type: ServerMessageType | "unknown" | "http";
  code: "invalid_json" | "invalid_payload" | "invalid_correlation" | "payload_too_large" | "extension_error";
  bytes: number;
  count: number;
}

export interface Draft {
  text: string;
  recoveryText?: string;
  scrollAnchor?: { messageSeq: number; offset: number };
}
export interface ChatStream {
  requestId: string;
  chatId?: string;
  phase: "submitting" | "streaming";
  httpAccepted: boolean;
  cancelling: boolean;
  responses: ChatStreamResponse[];
  thinkingTiming?: Record<number, { startedAt: number; endedAt?: number }>;
  lastSeq: number;
  gap: boolean;
  status?: FaceResultStatus;
  request?: FaceChat;
  originDraftId?: string;
  historyBase?: number;
  pendingSteers?: readonly { steerId: string; content: string }[];
  appliedSteers?: readonly { steerId: string; messageSeq: number; responseIndex: number }[];
}
export interface LiveTool {
  requestId: string;
  tool: string;
  called?: Extract<DomainEvent, { type: "chat.tool_called" }>["data"];
  completed?: Extract<DomainEvent, { type: "chat.tool_completed" }>["data"];
  progress: FaceChatToolProgress[];
  gap: boolean;
}
export interface ApprovalCard {
  request?: ApprovalRequest;
  conversationId: string;
  submitting: boolean;
  resolution?: ApprovalResolvedEventData;
}
export interface RunView {
  conversationId: string;
  summary?: RemoteRunSummary;
  change?: RemoteRunChangedEventData;
  progress: FaceRunProgress[];
  gap: boolean;
}
export interface Timeline {
  messages: FaceMessage[];
  messageBefore?: number;
  toolHistory: ToolHistoryProjection[];
  toolCursor?: string;
  liveTools: LiveTool[];
  stream?: ChatStream;
  lastChatStatus?: FaceResultStatus;
  lastChatFailure?: { requestId: string; chatId?: string; code?: FaceErrorCode; message?: string };
  pendingChats: ConversationSnapshot["pending_chats"];
  snapshotVersion: number;
  usage?: FaceSessionUsage;
}
export interface ReportFeed {
  items: FaceReport[];
  olderCursor?: string;
  newerCursor?: string;
}
export interface WorkView {
  conversationId: string;
  detail: FaceWork;
  phase?: "pausing" | "cancelling";
  submitting?: boolean;
}

export interface ArtifactView {
  artifact?: ArtifactRef;
  announced?: true;
  conversationId: string;
  status: ArtifactStatus;
}

type Dict<T> = Record<string, T | undefined>;
export interface State {
  authenticated: boolean;
  label?: string;
  serverUrl?: string;
  browserStatus: "disconnected" | "connecting" | "connected" | "reconnecting";
  mindStatus: "disconnected" | "negotiating" | "reconciling" | "ready" | "reconnecting";
  /** @deprecated Use browserStatus and mindStatus to track the connection. */
  tabStatus: "inactive" | "active";
  tabId: string;
  connectionGeneration: number;
  upstreamGeneration: number;
  /** @deprecated Tab leases are no longer used. Always zero. */
  leaseEpoch: number;
  lastSyncedAt?: number;
  capabilities?: FaceCapabilitiesResult;
  modelCatalog?: FaceModelListResult;
  projects: FaceProject[];
  workspaceSettings?: FaceSettingsResult;
  conversationSettings: Dict<FaceConversationSettingsResult>;
  detailMode: "summary" | "transparent";
  selection: { id: string; isDraftNew: boolean };
  conversations: ConversationSummary[];
  timelines: Dict<Timeline>;
  drafts: Dict<Draft>;
  approvals: Dict<ApprovalCard>;
  approvalConversationIds: string[];
  hands: Dict<HandSummary>;
  handSelections: Dict<string>;
  runs: Dict<RunView>;
  tasks: Dict<TaskSummary>;
  taskLogs: Dict<Dict<TaskLogResult>>;
  taskResults: Dict<ToolResultBlock[]>;
  toolOutputs: Dict<ToolOutputReference[]>;
  toolOutputPages: Dict<Dict<ToolOutputPage>>;
  artifacts: Dict<ArtifactView>;
  work: Dict<WorkView>;
  reports: Dict<ReportFeed>;
  notice?: Notice;
  diagnostics: Diagnostic[];
}

export const dict = <T>(): Dict<T> => Object.create(null) as Dict<T>;
export const emptyTimeline = (): Timeline => ({
  messages: [], toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 0,
});
export const emptyDraft = (): Draft => ({ text: "" });

export function put<T>(source: Dict<T>, key: string, value: T | undefined): Dict<T> {
  const next = Object.assign(dict<T>(), source);
  if (value === undefined) delete next[key];
  else next[key] = value;
  return next;
}

export function indexBy<T>(items: readonly T[], key: (item: T) => string): Dict<T> {
  const next = dict<T>();
  for (const item of items) next[key(item)] = item;
  return next;
}

export function updateDict<T>(source: Dict<T>, fn: (value: T, key: string) => T | undefined): Dict<T> {
  const next = dict<T>();
  for (const [key, value] of Object.entries(source)) {
    if (value === undefined) continue;
    const mapped = fn(value, key);
    if (mapped !== undefined) next[key] = mapped;
  }
  return next;
}

export function initialState(tabId: string, draftId: string, connectionGeneration = 0): State {
  return {
    authenticated: false, browserStatus: "disconnected", mindStatus: "disconnected", tabStatus: "inactive",
    tabId, connectionGeneration, upstreamGeneration: 0, leaseEpoch: 0, detailMode: "summary",
    selection: { id: draftId, isDraftNew: true }, conversations: [], projects: [], workspaceSettings: undefined,
    timelines: dict(), drafts: dict(), conversationSettings: dict(), approvals: dict(), approvalConversationIds: [],
    hands: dict(), handSelections: dict(), runs: dict(), tasks: dict(), taskLogs: dict(), taskResults: dict(),
    toolOutputs: dict(), toolOutputPages: dict(), artifacts: dict(), work: dict(), reports: dict(), diagnostics: [],
  };
}

export function freezeState<T>(value: T): T {
  const pending: unknown[] = [value];
  while (pending.length) {
    const item = pending.pop();
    if (!item || typeof item !== "object" || Object.isFrozen(item)) continue;
    Object.freeze(item);
    for (const child of Object.values(item)) {
      if (child && typeof child === "object" && !Object.isFrozen(child)) pending.push(child);
    }
  }
  return value;
}
