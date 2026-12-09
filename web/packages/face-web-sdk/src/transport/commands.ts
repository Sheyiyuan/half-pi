import type { FaceAccepted, FaceResult, FaceSnapshot } from "../protocol/wire.js";
import {
  isResultOperation, validateCommand, validateResultData,
  type CommandPayload, type CommandType, type ServerMessage,
} from "../protocol/validators.js";
import { FaceCommandError, SDKError, type MindTransport } from "./transport.js";

type Reply = FaceAccepted | FaceResult | FaceSnapshot;
export interface CommandHooks {
  onHTTPAccepted?(): void;
  onAccepted?(accepted: FaceAccepted): void;
  timeoutMs?: number;
}
interface Pending {
  readonly operation: string;
  readonly conversation?: string;
  readonly generation: number;
  readonly hooks: CommandHooks;
  readonly requestedFeatures?: string[];
  readonly controller: AbortController;
  readonly timer: ReturnType<typeof setTimeout>;
  readonly resolve: (value: Reply) => void;
  readonly reject: (error: unknown) => void;
  posted: boolean;
  accepted?: FaceAccepted;
  reply?: Reply;
}

export class CommandChannel {
  private readonly pending = new Map<string, Pending>();

  constructor(
    private readonly transport: MindTransport,
    private readonly generation: () => number,
    private readonly onError: (error: unknown) => void,
    private readonly timeoutMs: number,
  ) {}

  send<K extends CommandType>(type: K, payload: CommandPayload<K>, hooks: CommandHooks = {}): Promise<Reply> {
    if (!validateCommand(type, payload)) return Promise.reject(new SDKError("invalid_command"));
    const id = payload.request_id;
    if (this.pending.has(id)) return Promise.reject(new SDKError("duplicate_request"));
    return new Promise((resolve, reject) => {
      const entry: Pending = {
        operation: type.slice(5),
        conversation: "conversation_id" in payload && typeof payload.conversation_id === "string" ? payload.conversation_id : undefined,
        requestedFeatures: "accept_features" in payload && Array.isArray(payload.accept_features)
          ? [...payload.accept_features] : undefined,
        generation: this.generation(), hooks, resolve, reject, posted: false, controller: new AbortController(),
        timer: setTimeout(() => this.fail(id, new SDKError("command_timeout")), hooks.timeoutMs ?? this.timeoutMs),
      };
      this.pending.set(id, entry);
      void Promise.resolve().then(() => {
        if (!this.current(id, entry)) throw new SDKError("disconnected");
        return this.transport.send(type, payload, entry.controller.signal);
      }).then(() => {
        if (!this.current(id, entry)) return;
        entry.posted = true;
        entry.hooks.onHTTPAccepted?.();
        this.finish(id, entry);
      }).catch(error => {
        if (!this.current(id, entry)) return;
        this.fail(id, error);
        this.onError(error);
      });
    });
  }

  // Returns false for an ill-formed correlated reply. Late/unowned replies are ignored.
  receive(message: ServerMessage): boolean {
    if (message.type !== "face.accepted" && message.type !== "face.result" &&
      message.type !== "face.error" && message.type !== "face.snapshot") return true;
    const id = message.payload.request_id;
    if (!id) return true;
    const pending = this.pending.get(id);
    if (!pending || pending.generation !== this.generation()) return true;
    const conversation = message.type === "face.snapshot"
      ? message.payload.snapshot.conversation_id : message.payload.conversation_id;
    if (pending.conversation && conversation !== pending.conversation &&
      (message.type !== "face.error" || conversation !== undefined)) return false;

    switch (message.type) {
      case "face.accepted":
        if (message.payload.operation !== pending.operation) return false;
        if (!pending.accepted) {
          pending.accepted = message.payload;
          pending.hooks.onAccepted?.(message.payload);
        }
        if (pending.operation === "subscribe") pending.reply = message.payload;
        break;
      case "face.snapshot":
        if (!pending.accepted || pending.operation !== "conversation.snapshot") return false;
        pending.reply = message.payload;
        break;
      case "face.result": {
        const result = message.payload;
        // The Chat registry can return a saved terminal response without a second acceptance.
        if (!pending.accepted && pending.operation !== "chat" && pending.operation !== "chat.cancel") return false;
        if (result.chat_id && pending.operation !== "chat") return false;
        if (pending.accepted?.chat_id && result.chat_id !== pending.accepted.chat_id) return false;
        if (result.status === "succeeded") {
          if (pending.operation === "subscribe" || pending.operation === "conversation.snapshot") return false;
          if (isResultOperation(pending.operation)
            ? !validateResultData(pending.operation, result.data, pending.requestedFeatures)
            : result.data !== undefined) return false;
        } else if (result.data !== undefined) {
          return false;
        }
        pending.reply = result;
        break;
      }
      case "face.error":
        this.fail(id, new FaceCommandError(message.payload.code, message.payload.retryable));
        return true;
    }
    this.finish(id, pending);
    return true;
  }

  reset(error: Error = new SDKError("disconnected")): void {
    for (const id of this.pending.keys()) this.fail(id, error);
  }

  private current(id: string, entry: Pending): boolean {
    return this.pending.get(id) === entry && entry.generation === this.generation();
  }

  private finish(id: string, entry: Pending): void {
    if (!entry.posted || !entry.reply || !this.current(id, entry)) return;
    clearTimeout(entry.timer);
    this.pending.delete(id);
    const reply = entry.reply;
    // Mind can replay a terminal result directly for an existing request ID.
    if ("status" in reply && reply.status !== "succeeded") {
      entry.reject(new FaceCommandError(reply.error_code!, false, entry.operation === "chat" ? reply : undefined));
    } else {
      entry.resolve(reply);
    }
  }

  private fail(id: string, error: unknown): void {
    const entry = this.pending.get(id);
    if (!entry) return;
    clearTimeout(entry.timer);
    this.pending.delete(id);
    entry.controller.abort();
    entry.reject(error);
  }
}
