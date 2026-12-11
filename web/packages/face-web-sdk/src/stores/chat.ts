import type { Engine } from "../engine/sdk.js";
import { validChatArtifactIDs } from "../protocol/artifacts.js";
import { utf8Bytes } from "../protocol/schema.js";
import type { DomainEvent } from "../protocol/validators.js";
import {
  FaceFeature as F, FaceReasoningEffort, type FaceChat, type FaceChatDelta, type FaceChatStreamEnd,
  type FaceChatSteerResult, type FaceErrorCode, type FaceResult, type FaceResultStatus, type FaceSecurityMode,
} from "../protocol/wire.js";
import { FaceCommandError, SDKError, errorCode } from "../transport/transport.js";
import { hasScope, matchesChat, mergeMessages, summaryMessage } from "./reducer.js";
import { emptyDraft, put, type ChatStream, type Draft } from "./state.js";

export type ChatOptions = Pick<FaceChat, "path_references" | "skill_references" | "delegation"> & {
  readonly conversationId?: string;
  readonly artifactIds?: readonly string[];
  readonly activeHandId?: string;
  readonly projectId?: string;
  readonly settings?: {
    model_id?: string;
    reasoning_effort?: string;
    context_window?: number;
    mode?: FaceSecurityMode;
    project_id?: string;
  };
};

type FailureReason = { code?: FaceErrorCode; message?: string };

export class ChatActions {
  private readonly preparing = new Set<string>();
  private readonly deltaBuffers = new Map<string, FaceChatDelta[]>();
  private readonly streamReads = new Map<string, Promise<void>>();
  private readonly historyReads = new Map<string, Promise<void>>();

  constructor(private readonly engine: Engine) {}

  readonly updateDraft = (text: string, conversationId = this.engine.state().selection.id): void => {
    this.updateDraftState(conversationId, draft => ({ ...draft, text }));
  };

  readonly saveScrollAnchor = (anchor: Draft["scrollAnchor"], conversationId = this.engine.state().selection.id): void => {
    this.updateDraftState(conversationId, draft => ({ ...draft, scrollAnchor: anchor && { ...anchor } }));
  };

  readonly send = async (text?: string, options: ChatOptions = {}): Promise<FaceResult> => {
    const state = this.engine.state();
    const selection = options.conversationId === undefined ? state.selection : {
      id: options.conversationId, isDraftNew: state.selection.id === options.conversationId && state.selection.isDraftNew,
    };
    let id = selection.id;
    const content = text ?? state.drafts[id]?.text ?? "";
    if (text !== undefined) this.updateDraft(text, id);
    if (!content.trim() || utf8Bytes(content) > (state.capabilities?.limits.max_chat_content_bytes ?? 256 * 1024)) {
      throw new SDKError("invalid_command");
    }
    if (options.artifactIds !== undefined && (!Array.isArray(options.artifactIds) || !validChatArtifactIDs(options.artifactIds))) {
      throw new SDKError("invalid_command");
    }
    let generation: number;
    try {
      generation = this.engine.ready("face:chat");
      if (options.artifactIds?.length && !this.engine.hasFeature(F.Artifacts)) throw new SDKError("feature_unavailable");
    } catch (error) {
      if (this.engine.state().authenticated) this.engine.notice(errorCode(error), id);
      throw error;
    }
    if (state.timelines[id]?.stream || this.preparing.has(id)) throw new SDKError("operation_pending");

    const requestId = this.engine.id();
    // Freeze the submitted values separately from the next draft the user may type.
    const { path_references, skill_references, delegation, artifactIds, activeHandId, projectId, settings } =
      JSON.parse(JSON.stringify(options)) as ChatOptions;
    this.preparing.add(id);
    try {
      if (selection.isDraftNew) {
        const conversation = await this.engine.domains.createConversation({ activeHandId, projectId });
        this.engine.checkGeneration(generation);
        id = conversation.conversation_id;
        this.preparing.add(id);
        const next = this.engine.state();
        const drafts = put(put(next.drafts, id, next.drafts[selection.id] ?? { text: content }), selection.id, undefined);
        this.engine.patch({
          drafts,
          conversations: [...next.conversations.filter(c => c.conversation_id !== id), conversation],
          selection: next.selection.id === selection.id ? { id, isDraftNew: false } : next.selection,
        });
        await this.engine.subscribeToConversations();
        await this.engine.snapshot(id);
      }
      if (settings && this.engine.hasFeature(F.Models)) {
        const { model_id, reasoning_effort, context_window, mode, project_id } = settings;
        if (model_id !== undefined || reasoning_effort !== undefined || context_window !== undefined ||
          mode !== undefined || project_id !== undefined) {
          this.engine.checkGeneration(generation);
          if (reasoning_effort !== undefined && !FaceReasoningEffort(reasoning_effort)) throw new SDKError("invalid_command");
          await this.engine.models.setConversationSettings(id, { model_id, reasoning_effort, context_window, mode, project_id });
        }
      }
      this.engine.checkGeneration(generation);
      const request: FaceChat = {
        request_id: requestId, conversation_id: id, content, path_references, skill_references, delegation,
        ...(artifactIds?.length ? { artifact_ids: [...artifactIds] } : {}),
      };
      const stream: ChatStream = {
        ...(selection.isDraftNew ? { originDraftId: selection.id } : {}),
        requestId, request, historyBase: this.engine.state().timelines[id]?.messages.at(-1)?.seq ?? 0, phase: "submitting", httpAccepted: false, cancelling: false, responses: [], lastSeq: 0, gap: false,
      };
      this.setStream(id, stream);
      if (this.engine.state().selection.id !== id && hasScope(this.engine.state(), "face:sessions:read")) {
        try {
          await this.engine.subscribeToConversations();
          this.engine.checkGeneration(generation);
        } catch (error) {
          if (this.engine.generation() === generation) this.unconfirmed(id, stream, errorCode(error));
          throw error;
        }
      }
      return await this.submit(request, generation);
    } catch (error) {
      if (this.engine.generation() === generation && !(error instanceof FaceCommandError && error.chatResult)) {
        this.engine.notice(errorCode(error), id);
      }
      throw error;
    } finally {
      if (this.engine.generation() === generation) {
        this.preparing.delete(selection.id);
        this.preparing.delete(id);
      }
    }
  };

  readonly steer = async (text: string, conversationId = this.engine.state().selection.id): Promise<FaceChatSteerResult> => {
    const generation = this.engine.ready("face:chat", F.ChatSteer);
    const state = this.engine.state();
    if (!text.trim() || utf8Bytes(text) > (state.capabilities?.limits.max_chat_content_bytes ?? 256 * 1024)) {
      throw new SDKError("invalid_command");
    }
    const stream = state.timelines[conversationId]?.stream;
    if (!stream) throw new FaceCommandError("conflict");

    const steerId = this.engine.id();
    const result = await this.engine.data("chat.steer", {
      conversation_id: conversationId, target_request_id: stream.chatId ?? stream.requestId,
      steer_id: steerId, content: text,
    });
    if (result.conversation_id !== conversationId || result.steer_id !== steerId) throw new SDKError("invalid_response");
    if (result.accepted && !result.applied && generation === this.engine.generation()) {
      this.changeStream(conversationId, stream.requestId, value => {
        if (value.appliedSteers?.some(steer => steer.steerId === steerId) ||
          value.pendingSteers?.some(steer => steer.steerId === steerId)) return value;
        return { ...value, pendingSteers: [...(value.pendingSteers ?? []), { steerId, content: text }] };
      });
    }
    return result;
  };

  readonly cancel = async (conversationId = this.engine.state().selection.id) => {
    const generation = this.engine.ready("face:chat");
    const stream = this.engine.state().timelines[conversationId]?.stream;
    if (!stream) throw new SDKError("invalid_command");
    if (stream.cancelling || stream.phase === "submitting") throw new SDKError("operation_pending");
    this.changeStream(conversationId, stream.requestId, value => ({ ...value, cancelling: true }));
    try {
      return await this.engine.command("chat.cancel", {
        conversation_id: conversationId, target_request_id: stream.chatId ?? stream.requestId,
      });
    } catch (error) {
      if (generation === this.engine.generation()) {
        if (!["request_in_progress", "command_timeout"].includes(errorCode(error))) {
          this.changeStream(conversationId, stream.requestId, value => ({ ...value, cancelling: false }));
        }
        this.engine.notice(errorCode(error), conversationId);
      }
      throw error;
    }
  };

  onConnectionChanged(): void {
    this.preparing.clear();
    this.deltaBuffers.clear();
    this.streamReads.clear();
    this.historyReads.clear();
  }

  delta(delta: FaceChatDelta): void {
    const id = delta.conversation_id;
    const stream = this.engine.state().timelines[id]?.stream;
    if (!stream) return;
    if (this.streamReads.has(id) || (stream.request && !stream.chatId && !matchesChat(stream, delta.request_id))) {
      this.bufferDelta(delta);
      return;
    }
    if (!matchesChat(stream, delta.request_id)) return;
    this.engine.dispatch({ type: "delta", delta });
    const updated = this.engine.state().timelines[id]?.stream;
    if (updated?.gap && this.engine.hasFeature(F.ChatStreamResume) && this.engine.state().mindStatus === "ready") {
      this.bufferDelta(delta);
      void this.resumeStream(id, updated, this.engine.generation()).catch(() => {});
    }
  }

  streamEnd(end: FaceChatStreamEnd): void {
    const stream = this.engine.state().timelines[end.conversation_id]?.stream;
    if (stream && matchesChat(stream, end.request_id)) {
      this.terminal(end.conversation_id, stream, end.status, this.engine.generation());
    }
  }

  onEvent(event: DomainEvent): void {
    if (!event.conversation_id) return;
    const id = event.conversation_id;
    const stream = this.engine.state().timelines[id]?.stream;
    switch (event.type) {
      case "chat.started":
        if (!stream && this.engine.state().selection.id === id) this.setStream(id, {
          requestId: event.data.request_id, phase: "streaming", httpAccepted: false, cancelling: false,
          historyBase: this.engine.state().timelines[id]?.messages.at(-1)?.seq ?? 0,
          responses: [], lastSeq: 0, gap: false,
        });
        break;
      case "chat.failed": {
        const { code, request_id: requestId } = event.data;
        if (stream && matchesChat(stream, requestId)) {
          this.terminal(id, stream, code === "timeout" ? "timed_out" : "failed", this.engine.generation(), { code });
        } else {
          this.updateFailureReason(id, requestId, { code });
        }
        break;
      }
      case "chat.completed":
      case "chat.cancelled":
        if (stream && matchesChat(stream, event.data.request_id)) {
          this.terminal(id, stream, event.type === "chat.completed" ? "succeeded" : "cancelled", this.engine.generation());
        }
        break;
    }
  }

  async recover(generation: number): Promise<void> {
    for (const [id, timeline] of Object.entries(this.engine.state().timelines)) {
      this.engine.checkGeneration(generation);
      const stream = timeline?.stream;
      const request = stream?.request;
      if (!stream) continue;
      if (!request) {
        if (timeline.pendingChats.some(c => matchesChat(stream, c.request_id)) && this.engine.hasFeature(F.ChatStreamResume)) {
          await this.resumeStream(id, stream, generation).catch(error => {
            this.engine.checkGeneration(generation);
            this.engine.notice(errorCode(error), id);
          });
        } else {
          this.setStream(id, undefined);
        }
        continue;
      }
      if (!this.engine.hasFeature(F.ChatReceipts) || !hasScope(this.engine.state(), "face:chat")) {
        this.unconfirmed(id, stream, "chat_receipts_unavailable");
        continue;
      }
      const receipt = await this.engine.data("chat.receipt.get", {
        conversation_id: id, target_request_id: request.request_id,
      });
      this.engine.checkGeneration(generation);
      if (receipt.target_request_id !== request.request_id || (receipt.result && receipt.result.conversation_id !== id)) {
        throw new SDKError("invalid_response");
      }
      if (this.engine.state().timelines[id]?.stream?.requestId !== stream.requestId) continue;
      switch (receipt.state) {
        case "active": {
          const recovered: ChatStream = {
            ...stream, phase: "streaming", chatId: this.engine.hasFeature(F.ChatCorrelation) ? receipt.chat_id : undefined,
            httpAccepted: true, responses: [], lastSeq: 0, gap: false, cancelling: stream.cancelling,
          };
          this.setStream(id, recovered);
          if (this.engine.hasFeature(F.ChatStreamResume) && hasScope(this.engine.state(), "face:sessions:read")) {
            await this.resumeStream(id, recovered, generation).catch(error => {
              this.engine.checkGeneration(generation);
              this.engine.notice(errorCode(error), id);
            });
          }
          this.engine.checkGeneration(generation);
          if (this.engine.state().timelines[id]?.stream?.requestId === recovered.requestId) {
            // An active receipt authorizes attaching a waiter to the original immutable request.
            void this.submit(request, generation).catch(() => {});
          }
          break;
        }
        case "history_committed":
        case "terminal":
          if (hasScope(this.engine.state(), "face:sessions:read")) await this.refreshHistory(id, generation, stream.historyBase, receipt.history_seq);
          if (this.engine.state().timelines[id]?.stream?.requestId === stream.requestId) {
            const abortedCheckpoint = receipt.state === "history_committed" &&
              this.engine.state().timelines[id]?.messages.some(message => message.seq === receipt.history_seq && message.aborted);
            if (abortedCheckpoint) this.unconfirmed(id, stream, "chat_receipt_interrupted");
            else this.finish(id, stream, receipt.result?.status ?? "succeeded", {
              code: receipt.result?.error_code, message: receipt.result?.error,
            });
          }
          break;
        case "interrupted":
          if (hasScope(this.engine.state(), "face:sessions:read")) {
            await this.refreshHistory(id, generation, stream.historyBase);
          }
          if (this.engine.state().timelines[id]?.stream?.requestId === stream.requestId) {
            this.unconfirmed(id, stream, "chat_receipt_interrupted");
          }
          break;
        default:
          this.unconfirmed(id, stream, "chat_receipt_" + receipt.state);
      }
    }
    const selection = this.engine.state().selection;
    const idle = this.engine.state().timelines[selection.id];
    const remote = idle?.pendingChats[0];
    if (idle && !idle.stream && remote && this.engine.hasFeature(F.ChatStreamResume) &&
      !this.engine.state().notice?.code.startsWith("chat_receipt")) {
      const stream: ChatStream = {
        requestId: remote.request_id, phase: "streaming", responses: [], httpAccepted: false, cancelling: false, lastSeq: 0, gap: false,
      };
      this.setStream(selection.id, stream);
      await this.resumeStream(selection.id, stream, generation).catch(error => {
        this.engine.checkGeneration(generation);
        this.setStream(selection.id, undefined);
        this.engine.notice(errorCode(error), selection.id);
      });
    }
  }

  private async submit(request: FaceChat, generation: number): Promise<FaceResult> {
    const { conversation_id: id, request_id: requestId } = request;
    try {
      const result = await this.engine.command("chat", request, {
        timeoutMs: this.engine.chatTimeout,
        onHTTPAccepted: () => this.changeStream(id, requestId, s => ({ ...s, httpAccepted: true })),
        onAccepted: accepted => {
          this.changeStream(id, requestId, s => ({
            ...s, phase: "streaming", chatId: this.engine.hasFeature(F.ChatCorrelation) ? accepted.chat_id ?? s.chatId : undefined,
          }));
          if (!this.streamReads.has(id)) this.flushDeltas(id);
        },
      });
      if (!("status" in result)) throw new SDKError("invalid_response");
      const stream = this.engine.state().timelines[id]?.stream;
      if (stream?.requestId === requestId) this.terminal(id, stream, result.status, generation);
      return result;
    } catch (error) {
      if (this.engine.generation() !== generation) throw error;
      const stream = this.engine.state().timelines[id]?.stream;
      const result = error instanceof FaceCommandError ? error.chatResult : undefined;
      if (result) {
        const reason = { code: result.error_code, message: result.error };
        if (stream?.requestId === requestId) this.terminal(id, stream, result.status, generation, reason);
        else this.updateFailureReason(id, requestId, reason);
      } else if (stream?.requestId === requestId) {
        const code = errorCode(error);
        if (["command_timeout", "request_in_progress", "upstream_unavailable"].includes(code)) {
          this.engine.notice("chat_outcome_unconfirmed", id);
          this.engine.recoverConnection();
        } else {
          this.unconfirmed(id, stream, code);
        }
      }
      throw error;
    }
  }

  private terminal(id: string, stream: ChatStream, status: FaceResultStatus, generation: number, reason?: FailureReason): void {
    this.finish(id, stream, status, reason);
    if (hasScope(this.engine.state(), "face:sessions:read")) {
      void this.refreshHistory(id, generation, stream.historyBase).catch(error => {
        if (generation === this.engine.generation()) this.engine.notice(errorCode(error), id);
      });
    }
  }

  private finish(id: string, stream: ChatStream, status: FaceResultStatus, reason?: FailureReason): void {
    const content = stream.request?.content;
    const draft = this.engine.state().drafts[id];
    if (draft && draft.text === content) this.updateDraft("", id);
    this.engine.dispatch({
      type: "timeline", id, update: t => t.stream?.requestId === stream.requestId ? {
        ...t, stream: undefined, lastChatStatus: status,
        lastChatFailure: status === "failed" || status === "timed_out"
          ? { requestId: stream.requestId, chatId: stream.chatId, ...reason } : undefined,
        pendingChats: t.pendingChats.filter(c => !matchesChat(stream, c.request_id)),
      } : t,
    });
    this.deltaBuffers.delete(id);
  }

  // The stream can end before the terminal event and the initiating Face's result arrive.
  private updateFailureReason(id: string, requestId: string, reason: FailureReason): void {
    this.engine.dispatch({ type: "timeline", id, update: t => {
      if (t.stream) return t;
      const failure = t.lastChatFailure;
      if (t.pendingChats[0]?.request_id === requestId) return { ...t,
        lastChatStatus: reason.code === "timeout" ? "timed_out" : "failed",
        lastChatFailure: { requestId, ...reason },
        pendingChats: t.pendingChats.filter(chat => chat.request_id !== requestId),
      };
      if (!failure || (requestId !== failure.requestId && requestId !== failure.chatId)) return t;
      return { ...t, lastChatFailure: { ...failure,
        code: reason.message ? reason.code ?? failure.code : failure.code ?? reason.code,
        message: reason.message ?? failure.message,
      } };
    } });
  }

  private unconfirmed(id: string, stream: ChatStream, code: string): void {
    const text = stream.request?.content;
    this.engine.dispatch({
      type: "timeline", id, update: t => t.stream?.requestId === stream.requestId ? { ...t, stream: undefined } : t,
    });
    if (text) this.updateDraftState(id, draft => !draft.text
      ? { ...draft, text } : draft.text === text ? draft : { ...draft, recoveryText: text });
    this.deltaBuffers.delete(id);
    this.engine.notice(code, id);
  }

  private resumeStream(id: string, stream: ChatStream, generation: number): Promise<void> {
    const existing = this.streamReads.get(id);
    if (existing) return existing;
    const target = stream.chatId ?? stream.requestId;
    const promise = this.engine.data("chat.stream.get", { conversation_id: id, target_request_id: target }).then(result => {
      this.engine.checkGeneration(generation);
      if (result.target_request_id !== target) throw new SDKError("invalid_response");
      if (result.terminal && result.status) {
        this.terminal(id, stream, result.status, generation);
        return;
      }
      this.changeStream(id, stream.requestId, value => {
        const timing: NonNullable<ChatStream["thinkingTiming"]> = {};
        for (const response of result.responses) {
          const previous = value.thinkingTiming?.[response.response_index];
          if (!previous || !response.thinking) continue;
          timing[response.response_index] = previous.endedAt === undefined && (response.complete || response.content)
            ? { ...previous, endedAt: Date.now() } : previous;
        }
        return {
          ...value, responses: result.responses, lastSeq: result.last_seq, gap: false,
          thinkingTiming: Object.keys(timing).length ? timing : undefined,
        };
      });
    }).finally(() => {
      if (this.streamReads.get(id) === promise) {
        this.streamReads.delete(id);
        if (generation === this.engine.generation()) this.flushDeltas(id);
      }
    });
    this.streamReads.set(id, promise);
    return promise;
  }

  private bufferDelta(delta: FaceChatDelta): void {
    const values = this.deltaBuffers.get(delta.conversation_id) ?? [];
    if (values.length < 256) values.push(delta);
    this.deltaBuffers.set(delta.conversation_id, values);
  }

  private flushDeltas(id: string): void {
    const values = this.deltaBuffers.get(id) ?? [];
    this.deltaBuffers.delete(id);
    for (const delta of values) this.engine.dispatch({ type: "delta", delta });
  }

  private refreshHistory(id: string, generation: number, base?: number, committedSeq?: number): Promise<void> {
    const existing = this.historyReads.get(id);
    if (existing) return existing;
    const promise = this.readHistory(id, generation, base, committedSeq).finally(() => {
      if (this.historyReads.get(id) === promise) this.historyReads.delete(id);
    });
    this.historyReads.set(id, promise);
    return promise;
  }

  private async readHistory(id: string, generation: number, base?: number, committedSeq?: number): Promise<void> {
    const last = base ?? this.engine.state().timelines[id]?.messages.at(-1)?.seq ?? 0;
    const floor = last ? Math.min(last + 1, committedSeq ?? Infinity) : committedSeq;
    let before: number | undefined;
    for (;;) {
      const page = await this.engine.data("conversation.messages", { conversation_id: id, before_seq: before });
      this.engine.checkGeneration(generation);
      this.engine.dispatch({
        type: "timeline", id, update: t => ({
          ...t, messages: mergeMessages(t.messages, this.engine.state().detailMode === "summary" ? page.messages.map(summaryMessage) : page.messages),
          messageBefore: page.messages[0] && (!t.messages[0] || page.messages[0].seq <= t.messages[0].seq)
            ? page.next_before_seq : t.messageBefore,
        }),
      });
      const next = page.next_before_seq;
      if (!next || floor === undefined || next <= floor || (before !== undefined && next >= before)) return;
      before = next;
    }
  }

  private updateDraftState(id: string, fn: (draft: Draft) => Draft): void {
    const drafts = this.engine.state().drafts;
    this.engine.patch({ drafts: put(drafts, id, fn(drafts[id] ?? emptyDraft())) });
  }

  private setStream(id: string, stream: ChatStream | undefined): void {
    this.engine.dispatch({ type: "timeline", id, update: t => stream && t.stream?.requestId !== stream.requestId
      ? { ...t, stream, lastChatStatus: undefined, lastChatFailure: undefined } : { ...t, stream } });
  }

  private changeStream(id: string, requestId: string, fn: (stream: ChatStream) => ChatStream): void {
    this.engine.dispatch({
      type: "timeline", id, update: t => t.stream?.requestId === requestId ? { ...t, stream: fn(t.stream) } : t,
    });
  }
}
