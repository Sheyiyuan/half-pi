import { TransportError, type MindTransport, type EventStreamListener, type FaceSession } from "../transport/transport.js";
import type { CommandPayload, CommandType } from "../protocol/validators.js";
import { FaceFeature as F, MAX_CHAT_STREAM_BYTES, MAX_CHAT_STREAM_CHUNKS, MAX_THINKING_STREAM_BYTES,
  MAX_THINKING_STREAM_CHUNKS, type FaceCapabilitiesResult, type FaceScope, type FaceSettingsResult } from "../protocol/wire.js";
import { MIND_ALWAYS_ON_FEATURES } from "../engine/capabilities.js";

export const time = "2026-12-08T01:00:00Z";
export const digest = "sha256:" + "a".repeat(64);
export const conversation = {
  conversation_id: "conv", name: "Build", mode: "normal", message_count: 0, updated_at: time, active_hand: "old",
};
export const snapshots = {
  conversation_id: "conv", name: "Build", mode: "normal", active_hand: "old", messages: [],
  pending_chats: [], pending_approvals: [], active_runs: [], tasks: [], task_history_limit: 50,
  task_history_truncated: false, snapshot_version: 1000,
};
export const approval = {
  approval_id: "approval", conversation_id: "conv", request_id: "chat-id", tool: "exec_command", reason: "Request",
  args_digest: digest, args_bytes: 4, expires_at: time, projection_version: "tool-display.v1",
  args: { projection_version: "tool-display.v1", fields: { command: { state: "show", value: "private detail" } },
    bytes: 4, warnings: [], truncated: false },
};
export const features = [
  F.HistoryPaging, F.ToolVisibility, F.HandSelection, F.ChatReceipts, F.ChatCorrelation, F.TaskResults,
  F.Reports, F.ToolOutput, F.Work, F.WorkControl, F.WorkCancel,
];
export const scopes: FaceScope[] = [
  "face:sessions:read", "face:sessions:write", "face:chat", "face:approve", "face:hands:read",
  "face:runs:read", "face:runs:output", "face:tasks:read", "face:tasks:cancel",
];

export interface Sent {
  type: CommandType;
  payload: { request_id: string; conversation_id?: string; [field: string]: unknown };
}
type Responder = (call: Sent) => void | Promise<void>;

export class MockMindTransport implements MindTransport {
  readonly sent: Sent[] = [];
  readonly streams: { listener: EventStreamListener; closed: boolean }[] = [];
  readonly overrides = new Map<CommandType, Responder>();
  profile: "operator" | "observer" = "operator";
  scopes = [...scopes];
  capFeatures: string[] = [...MIND_ALWAYS_ON_FEATURES, ...features];
  principal = "principal";
  registeredLabel = "operator";
  snapshot: Record<string, unknown> = snapshots;
  workspaceSettings: Omit<FaceSettingsResult, "can_manage"> = { default_mode: "normal" };
  hasCredentials = false;
  openErrors: TransportError[] = [];

  setCredentials() { this.hasCredentials = true; }
  clearCredentials() { this.hasCredentials = false; this.close(); }

  async openEvents(listener: EventStreamListener): Promise<FaceSession> {
    this.streams.push({ listener, closed: false });
    const error = this.openErrors.shift();
    if (error) throw error;
    return { session_id: `session-${this.streams.length}`, client_id: this.registeredLabel, server_id: "mind" };
  }

  close(): void {
    const stream = this.streams.at(-1);
    if (stream) stream.closed = true;
  }

  disconnect(): void { this.streams.at(-1)!.listener.onError(new TransportError("upstream_unavailable")); }

  emit(type: string, payload: unknown, index = this.streams.length - 1): void {
    this.streams[index]!.listener.onEvent(type, JSON.stringify(payload));
  }

  async send<K extends CommandType>(type: K, payload: CommandPayload<K>): Promise<void> {
    const call: Sent = { type, payload: { ...payload } };
    this.sent.push(call);
    const override = this.overrides.get(type);
    if (override) return override(call);
    switch (type) {
      case "face.capabilities.get": this.result(call, this.capabilities()); break;
      case "face.subscribe": this.accept(call); break;
      case "face.conversation.list": this.result(call, { conversations: [conversation] }); break;
      case "face.conversation.create": {
        const { project_id, active_hand_id } = call.payload;
        if (project_id) this.snapshot = { ...this.snapshot, project_id };
        if (active_hand_id) this.snapshot = { ...this.snapshot, active_hand: active_hand_id };
        this.result(call, { conversation: { ...conversation, project_id, active_hand: active_hand_id ?? conversation.active_hand } });
        break;
      }
      case "face.conversation.snapshot":
        this.accept(call, { snapshot_version: 999 });
        this.emit("face.snapshot", { request_id: call.payload.request_id, snapshot: this.snapshot });
        break;
      case "face.conversation.messages": this.result(call, { messages: [], has_more: false }); break;
      case "face.chat": this.accept(call, { chat_id: "chat-id" }); break;
      case "face.hand.list": this.result(call, { hands: [] }); break;
      case "face.project.list": this.result(call, { projects: [] }); break;
      case "face.report.list": this.result(call, { reports: [], has_more: false }); break;
      case "face.settings.get":
      case "face.settings.set":
        if (type === "face.settings.set") {
          const { default_mode, review_model_id } = payload as CommandPayload<"face.settings.set">;
          this.workspaceSettings = {
            default_mode: default_mode ?? this.workspaceSettings.default_mode,
            review_model_id: (review_model_id ?? this.workspaceSettings.review_model_id) || undefined,
          };
        }
        this.result(call, { ...this.workspaceSettings, can_manage: this.scopes.includes("face:models:manage") });
        break;
      default: this.result(call);
    }
  }

  capabilities(): FaceCapabilitiesResult {
    const thinking = this.capFeatures.includes(F.ChatThinking);
    return {
      revision: 4, identity: { id: this.principal, label: this.registeredLabel, profile: this.profile, scopes: this.scopes },
      features: this.capFeatures, limits: {
        max_chat_content_bytes: 262144, max_chat_delta_bytes: 4096, max_chat_stream_bytes: MAX_CHAT_STREAM_BYTES + (thinking ? MAX_THINKING_STREAM_BYTES : 0),
        max_chat_stream_chunks: thinking ? MAX_THINKING_STREAM_CHUNKS : MAX_CHAT_STREAM_CHUNKS, max_message_list_limit: 500, max_tool_args_bytes: 262144, max_tool_output_bytes: 1048576,
      },
    };
  }

  accept(call: Sent, fields: Record<string, unknown> = {}): void {
    this.emit("face.accepted", { request_id: call.payload.request_id, conversation_id: call.payload.conversation_id,
      operation: call.type.slice(5), ...fields });
  }

  result(call: Sent, data?: unknown, fields: Record<string, unknown> = {}): void {
    this.accept(call);
    this.emit("face.result", {
      request_id: call.payload.request_id, conversation_id: call.payload.conversation_id, status: "succeeded", data, ...fields,
    });
  }

  fail(call: Sent, code: string): void {
    this.emit("face.error", {
      request_id: call.payload.request_id, conversation_id: call.payload.conversation_id, code, message: "server detail", retryable: false,
    });
  }

  event(type: string, data: unknown, seq = 1, requestId?: string): void {
    this.emit("face.event", {
      type, event_seq: seq, conversation_id: "conv", request_id: requestId,
      timestamp: time, message: "Domain change", level: "info", source: "mind", data,
    });
  }

  last(type: CommandType): Sent {
    const call = this.sent.filter(call => call.type === type).at(-1);
    if (!call) throw new Error("Missing command " + type);
    return call;
  }
}

export function eventFeed(sessionId = "session", label = "operator") {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const encoder = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({ start: value => { controller = value; } });
  const frame = (type: string, data: string) => controller.enqueue(encoder.encode(`event: ${type}\ndata: ${data}\n\n`));
  frame("registered", JSON.stringify({ session_id: sessionId, client_id: label, server_id: "mind" }));
  return {
    response: new Response(body, { headers: { "Content-Type": "text/event-stream", "Half-Pi-Session-ID": sessionId } }),
    frame,
    end: () => controller.close(),
  };
}
