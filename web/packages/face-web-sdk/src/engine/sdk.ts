import { ExtensionRegistry, type FaceSDKExtension } from "../extensions/registry.js";
import { utf8Bytes } from "../protocol/schema.js";
import {
  isDomainEvent, serverMessageTypes, validateServerMessage,
  type CommandPayload, type CommandType, type Operation, type ResultData,
  type ResultOperation, type ServerMessage,
} from "../protocol/validators.js";
import { FaceFeature as F, type FaceCapabilitiesResult, type FaceEvent, type FaceScope, type FaceSnapshot } from "../protocol/wire.js";
import { ChatActions } from "../stores/chat.js";
import { ArtifactsActions } from "../stores/artifacts.js";
import { DomainActions, ModelsActions, ProjectsActions, SettingsActions } from "../stores/actions.js";
import { canReadArtifacts, hasScope, projectToolOutput, reduce, scrubProjection, type Action } from "../stores/reducer.js";
import { dict, freezeState, initialState, updateDict, type Diagnostic, type FaceSDKState, type State } from "../stores/state.js";
import { CommandChannel, type CommandHooks } from "../transport/commands.js";
import { DirectMindTransport } from "../transport/direct.js";
import { TransportError, SDKError, errorCode, type MindTransport, type ConnectCredentials } from "../transport/transport.js";
import { requestedFeatures } from "./capabilities.js";
import { reconcile } from "./reconciler.js";
import { SessionConnection } from "./session.js";
import type { BroadcastChannelFactory } from "./tabs.js";

export interface FaceWebSDKOptions {
  readonly transport?: MindTransport;
  readonly fetch?: typeof fetch;
  /** @deprecated Face streams are independent of other browser tabs. */
  readonly broadcastChannelFactory?: BroadcastChannelFactory;
  /** @deprecated The SDK no longer probes other tabs. */
  readonly tabProbeTimeoutMs?: number;
  readonly randomId?: () => string;
  readonly commandTimeoutMs?: number;
  readonly chatTimeoutMs?: number;
  readonly reconnectMinMs?: number;
  readonly reconnectMaxMs?: number;
}

type Input<O extends Operation> = Omit<CommandPayload<`face.${O}`>, "request_id"> & { request_id?: string };
interface BufferedEvent {
  event: FaceEvent;
  deliver: () => void;
}
interface SnapshotBoundary {
  after: number;
  version: number;
}

export class Engine {
  private current: State;
  private readonly listeners = new Set<() => void>();
  private readonly connection: SessionConnection;
  private readonly commands: CommandChannel;
  private readonly extensions: ExtensionRegistry;
  private readonly makeID: () => string;
  private readonly seenTypes = new Set<string>(serverMessageTypes);
  private readonly snapshots = new Map<string, Promise<FaceSnapshot["snapshot"]>>();
  private readonly snapshotEvents = new Map<string, BufferedEvent[]>();
  private readonly boundaries = new Map<string, SnapshotBoundary>();
  private buffered?: BufferedEvent[];
  private lastEventSeq = 0;
  private disposed = false;
  private reconcileRequest?: { generation: number; promise: Promise<void> };
  private renegotiate = false;

  readonly chats: ChatActions;
  readonly domains: DomainActions;
  readonly models: ModelsActions;
  readonly projects: ProjectsActions;
  readonly settings: SettingsActions;
  readonly artifacts: ArtifactsActions;
  readonly chatTimeout: number;

  constructor(options: FaceWebSDKOptions) {
    this.makeID = options.randomId ?? randomId;
    this.chatTimeout = options.chatTimeoutMs ?? 30 * 60 * 1000;
    const tabId = this.id();
    if (!/^[A-Za-z0-9_-]{1,128}$/.test(tabId)) throw new TypeError("Invalid random tab identifier");
    this.current = freezeState(initialState(tabId, this.id()));
    const transport = options.transport ?? new DirectMindTransport({ fetch: options.fetch });
    this.connection = new SessionConnection(transport, {
      state: () => this.current, patch: patch => this.patch(patch), advance: () => this.advance(),
      reset: reason => this.reset(reason), event: (type, raw) => this.receive(type, raw),
      reconcile: generation => this.reconcile(generation),
    }, {
      backoffMin: options.reconnectMinMs ?? 1000, backoffMax: options.reconnectMaxMs ?? 15000,
    });
    this.commands = new CommandChannel(transport, () => this.current.connectionGeneration,
      error => this.connection.handleError(error), options.commandTimeoutMs ?? 15000);
    this.extensions = new ExtensionRegistry(
      { getState: () => this.getState(), hasFeature: feature => this.hasFeature(feature) },
      () => this.diagnostic("unknown", "extension_error", 0),
    );
    this.chats = new ChatActions(this);
    this.domains = new DomainActions(this);
    this.models = new ModelsActions(this);
    this.projects = new ProjectsActions(this);
    this.settings = new SettingsActions(this);
    this.artifacts = new ArtifactsActions(this, transport, () => this.connection.invalidate("unauthorized"));
  }

  readonly getState = (): FaceSDKState => this.current;
  readonly subscribe = (listener: () => void): (() => void) => {
    if (this.disposed) return () => {};
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };
  readonly connect = (credentials: ConnectCredentials) => this.connection.connect(credentials);
  readonly disconnect = () => this.connection.disconnect();
  readonly claimActiveTab = async (): Promise<void> => {};
  readonly dispose = (): void => {
    if (this.disposed) return;
    this.disposed = true;
    this.connection.dispose();
    this.listeners.clear();
  };
  readonly registerExtension = (extension: FaceSDKExtension): (() => void) => {
    if (this.disposed) throw new SDKError("disposed");
    if (requestedFeatures([...this.extensions.features(), ...extension.requestedFeatures]).length > 64) {
      throw new TypeError("Too many requested Face features");
    }
    const unregister = this.extensions.register(extension);
    this.renegotiateIfConnected();
    return unregister;
  };

  recoverConnection(): void { this.connection.retryReconciliation(); }

  state(): State { return this.current; }
  id(): string { return this.makeID(); }
  generation(): number { return this.current.connectionGeneration; }
  hasFeature(feature: string): boolean { return this.current.capabilities?.features.includes(feature) === true; }
  extensionFeatures(): string[] { return requestedFeatures(this.extensions.features()); }

  dispatch(action: Action): void { this.commit(reduce(this.current, action)); }
  patch(patch: Partial<State>): void { this.dispatch({ type: "patch", patch }); }
  notice(code: string, conversationId?: string): void { this.patch({ notice: { code, conversationId } }); }

  ready(scope?: FaceScope, feature?: string): number {
    if (this.disposed) throw new SDKError("disposed");
    if (!this.current.authenticated) throw new TransportError("unauthorized");
    if (this.current.mindStatus !== "ready") throw new SDKError("not_ready");
    if (scope && !hasScope(this.current, scope)) throw new SDKError("not_permitted");
    if (feature && !this.hasFeature(feature)) throw new SDKError("feature_unavailable");
    return this.generation();
  }

  checkGeneration(generation: number): void {
    if (generation !== this.generation() || this.disposed) throw new SDKError("disconnected");
  }

  async command<O extends Operation>(operation: O, input: Input<O>, hooks?: CommandHooks) {
    if (this.disposed || !this.current.authenticated || this.current.browserStatus !== "connected") throw new SDKError("disconnected");
    const generation = this.generation();
    const type = `face.${operation}` as const;
    const payload = { ...input, request_id: input.request_id ?? this.id() } as CommandPayload<typeof type>;
    try {
      const reply = await this.commands.send(type, payload, hooks);
      this.checkGeneration(generation);
      return reply;
    } catch (error) {
      if (this.generation() === generation && errorCode(error) === "unauthorized") this.connection.invalidate("unauthorized");
      throw error;
    }
  }

  async data<O extends ResultOperation>(operation: O, input: Input<O>, hooks?: CommandHooks): Promise<ResultData<O>> {
    const result = await this.command(operation, input, hooks);
    if (!("data" in result)) throw new SDKError("invalid_response");
    return result.data as ResultData<O>;
  }

  applyCapabilities(capabilities: FaceCapabilitiesResult): boolean {
    if (!this.connection.bindPrincipal(capabilities.identity.id, capabilities.identity.label)) return false;
    const old = this.current.capabilities;
    const summaryOnly = capabilities.identity.profile !== "operator" || !capabilities.features.includes(F.ToolVisibility);
    const narrowed = !!old && (old.identity.scopes.some(s => !capabilities.identity.scopes.includes(s)) ||
      old.features.some(f => !capabilities.features.includes(f)) || (this.current.detailMode === "transparent" && summaryOnly));
    // Commit the scrubbed view before notifying any extension of its new permissions.
    this.commit(reduce(this.current, { type: "capabilities", capabilities, summaryOnly }),
      narrowed ? () => this.extensions.reset() : undefined);
    if (this.current.authenticated && this.current.capabilities === capabilities) this.extensions.capabilities(capabilities);
    return true;
  }

  async subscribeToConversations(selected = this.current.selection): Promise<void> {
    const ids = new Set<string>();
    if (!selected.isDraftNew) ids.add(selected.id);
    for (const [id, timeline] of Object.entries(this.current.timelines)) {
      if (timeline?.stream?.request) ids.add(id);
    }
    for (const id of this.domains.watchedConversations()) ids.add(id);
    await this.command("subscribe", {
      conversation_ids: [...ids],
      detail_mode: this.current.detailMode,
      transient_types: [
        ...(this.hasFeature(F.ChatStream) ? ["chat.delta" as const] : []),
        ...(this.hasFeature(F.RunProgress) && this.current.detailMode === "transparent" && hasScope(this.current, "face:runs:output")
          ? ["run.progress" as const] : []),
        ...(this.hasFeature(F.ToolVisibility) && this.current.detailMode === "transparent" && hasScope(this.current, "face:chat")
          ? ["chat.tool.progress" as const] : []),
      ],
    });
    if (ids.size && this.current.approvalConversationIds.some(id => !ids.has(id))) {
      this.patch({ approvalConversationIds: this.current.approvalConversationIds.filter(id => ids.has(id)) });
    }
  }

  snapshot(id: string): Promise<FaceSnapshot["snapshot"]> {
    const existing = this.snapshots.get(id);
    if (existing) return existing;
    const generation = this.generation();
    let after = this.lastEventSeq;
    const events: BufferedEvent[] = [];
    this.snapshotEvents.set(id, events);
    const promise = this.command("conversation.snapshot", { conversation_id: id }, {
      onAccepted: () => { after = this.lastEventSeq; },
    }).then(reply => {
      this.checkGeneration(generation);
      if (!("snapshot" in reply)) throw new SDKError("invalid_response");
      const snapshot = reply.snapshot;
      this.dispatch({ type: "snapshot", snapshot });
      if (this.buffered) this.boundaries.set(id, { after, version: snapshot.snapshot_version });
      return snapshot;
    }).finally(() => {
      if (this.snapshots.get(id) === promise) this.snapshots.delete(id);
      if (this.snapshotEvents.get(id) !== events) return;
      this.snapshotEvents.delete(id);
      for (const entry of events) this.replay(entry, after, this.current.timelines[id]?.snapshotVersion ?? 0);
    });
    this.snapshots.set(id, promise);
    return promise;
  }

  beginBuffer(): void {
    this.buffered = [];
    this.boundaries.clear();
  }

  flushBuffer(generation: number): void {
    this.checkGeneration(generation);
    const events = this.buffered ?? [];
    this.buffered = undefined;
    for (const entry of events) {
      this.checkGeneration(generation);
      const boundary = this.boundaries.get(entry.event.conversation_id ?? "");
      this.replay(entry, boundary?.after ?? 0, boundary?.version ?? 0);
    }
    this.boundaries.clear();
  }

  private replay(entry: BufferedEvent, after: number, snapshotVersion: number): void {
    const { event } = entry;
    // The Go gateway's snapshot_version is global. event_seq is per upstream stream.
    if (isDomainEvent(event) && event.type === "conversation.changed" && event.data.snapshot_version <= snapshotVersion) return;
    const projected = event.type === "approval.requested" || event.type === "remote_run.changed" ||
      event.type === "task.changed" || event.type === "chat.tool_called" || event.type === "chat.tool_completed";
    if (!projected || event.event_seq > after) entry.deliver();
  }

  private reconcile(generation: number): Promise<void> {
    if (this.reconcileRequest?.generation === generation) return this.reconcileRequest.promise;
    const promise = reconcile(this, generation).catch(error => {
      if (this.generation() === generation && this.current.authenticated) {
        this.flushBuffer(generation);
        this.notice(errorCode(error));
      }
      throw error;
    }).finally(() => {
      if (this.reconcileRequest?.promise !== promise) return;
      this.reconcileRequest = undefined;
      if (this.renegotiate) this.renegotiateIfConnected();
    });
    this.reconcileRequest = { generation, promise };
    return promise;
  }

  private renegotiateIfConnected(): void {
    if (this.current.mindStatus !== "ready" || this.reconcileRequest) {
      this.renegotiate = !!this.reconcileRequest;
      return;
    }
    this.renegotiate = false;
    const generation = this.advance();
    void this.reconcile(generation).catch(() => {
      if (generation === this.generation()) this.connection.retryReconciliation();
    });
  }

  private clearConnection(error?: Error): void {
    this.commands.reset(error);
    this.buffered = undefined;
    this.boundaries.clear();
    this.snapshots.clear();
    this.snapshotEvents.clear();
    this.lastEventSeq = 0;
    this.chats.onConnectionChanged();
    this.domains.connectionChanged();
    this.artifacts.onConnectionChanged(error);
  }

  private advance(): number {
    this.clearConnection();
    const generation = this.generation() + 1;
    this.patch({
      connectionGeneration: generation, mindStatus: "reconnecting", handSelections: dict(), modelCatalog: undefined,
      projects: [], workspaceSettings: undefined,
      approvals: updateDict(this.current.approvals, a => a.submitting ? { ...a, submitting: false } : a),
      work: updateDict(this.current.work, w => ({
        ...w, submitting: false, phase: w.detail.control_state === "stopping" ? "pausing" :
          w.detail.control_state === "cancelling" ? "cancelling" : undefined,
      })),
    });
    return generation;
  }

  private reset(reason?: string): void {
    this.clearConnection(reason === "unauthorized" ? new TransportError(reason, 401) : undefined);
    this.domains.reset();
    this.renegotiate = false;
    const state = initialState(this.current.tabId, this.id(), this.generation() + 1);
    if (reason) state.notice = { code: reason };
    this.commit(state, () => this.extensions.reset());
  }

  private receive(type: string, raw: string): void {
    const bytes = utf8Bytes(raw);
    if (bytes > 7 * 1024 * 1024) {
      this.diagnostic(type, "payload_too_large", bytes);
      return;
    }
    let value: unknown;
    try {
      value = JSON.parse(raw);
    } catch {
      this.diagnostic(type, "invalid_json", bytes);
      return;
    }
    // Extension validators receive immutable JSON and can only opt in to event types they understand.
    freezeState(value);
    if (!validateServerMessage(type, value, (kind, payload) => this.extensions.validate(kind, payload))) {
      this.diagnostic(type, "invalid_payload", bytes);
      return;
    }
    const message = { type, payload: value } as ServerMessage;
    if (this.current.browserStatus !== "connected" || this.current.mindStatus === "reconnecting") return;
    if (!this.commands.receive(message)) {
      this.diagnostic(type, "invalid_correlation", bytes);
      return;
    }
    switch (message.type) {
      case "face.event": this.event(message.payload); break;
      case "face.chat.delta":
        if (this.current.mindStatus !== "negotiating") this.chats.delta(message.payload);
        break;
      case "face.chat.stream.end":
        if (this.current.mindStatus !== "negotiating") this.chats.streamEnd(message.payload);
        break;
      case "face.run.progress":
        if (this.current.mindStatus === "ready") this.dispatch({ type: "run_progress", progress: message.payload });
        break;
      case "face.chat.tool.progress":
        if (this.current.mindStatus === "ready") this.dispatch({ type: "tool_progress", progress: message.payload });
        break;
      case "face.error":
        if (message.payload.code === "unauthorized") this.connection.invalidate("unauthorized");
        break;
      default: break;
    }
  }

  private event(event: FaceEvent): void {
    if (event.event_seq <= this.lastEventSeq) return;
    this.lastEventSeq = event.event_seq;
    const deliver = () => {
      if (isDomainEvent(event)) {
        if (event.type === "artifact.ready" && !canReadArtifacts(this.current)) return;
        this.dispatch({ type: "event", event });
        this.chats.onEvent(event);
        this.domains.onEvent(event);
      }
      if (isDomainEvent(event) && (event.type === "chat.tool_called" || event.type === "chat.tool_completed")) {
        const projected = { ...event, data: projectToolOutput(this.current, event.data, event.conversation_id!) };
        this.extensions.event(freezeState(projected));
      } else if (this.current.detailMode === "summary" && isDomainEvent(event) && event.type === "approval.requested") {
        const projected = { ...event, data: scrubProjection(event.data) };
        this.extensions.event(freezeState(projected));
      } else {
        this.extensions.event(event);
      }
    };
    const entry = { event, deliver };
    const buffer = this.buffered ?? this.snapshotEvents.get(event.conversation_id ?? "");
    if (!buffer) deliver();
    else if (buffer.length < 1024) buffer.push(entry);
    else this.connection.retryReconciliation();
  }

  private diagnostic(type: string, code: Diagnostic["code"], bytes: number): void {
    this.dispatch({ type: "diagnostic", value: { type: this.seenTypes.has(type) ? type as Diagnostic["type"] : "unknown", code, bytes } });
  }

  private commit(next: State, beforeNotify?: () => void): void {
    if (next === this.current) return;
    this.current = freezeState(next);
    beforeNotify?.();
    for (const listener of [...this.listeners]) {
      try { listener(); } catch { /* A subscriber cannot interrupt command correlation. */ }
    }
  }
}

function randomId(): string {
  return globalThis.crypto.randomUUID();
}
