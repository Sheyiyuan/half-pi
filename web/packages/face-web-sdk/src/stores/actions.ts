import type { Engine } from "../engine/sdk.js";
import type { DomainEvent } from "../protocol/validators.js";
import {
  FaceFeature as F, type FaceConversationSettingsSet, type FaceHandAddResult, type FaceHandCredentialListResult,
  type FaceHandRemoveResult, type FaceModelUpsert, type FaceProviderUpsert,
  type FaceProjectUpsert, type FaceReportList, type FaceSecretDeleteResult, type FaceSecretListResult,
  type FaceSecretUpsertInput, type FaceSecretUpsertResult, type FaceSecretVerifyInput, type FaceSecretVerifyResult,
  type FaceSecurityMode, type FaceSettingsResult,
  type FaceTaskList, type FaceWork, type WorkControlState,
} from "../protocol/wire.js";
import { SDKError, errorCode } from "../transport/transport.js";
import { hasScope, mergeMessages, mergeToolHistory, projectToolHistory, summaryMessage, visibleToolBlocks } from "./reducer.js";
import { dict, indexBy, put, updateDict, type State, type WorkView } from "./state.js";

interface Watch {
  conversationId: string;
  timer?: ReturnType<typeof setTimeout>;
  stop(): void;
}

export interface WorkWatchOptions {
  readonly conversationId?: string;
  readonly intervalMs?: number;
  readonly maxPolls?: number;
}
type TaskQuery = Omit<FaceTaskList, "request_id" | "conversation_id">;
type ReportQuery = Pick<FaceReportList, "before" | "after" | "limit">;
type WorkOperation = "work.takeover" | "work.resume" | "work.cancel";
type ConversationCreateOptions = { name?: string; activeHandId?: string; projectId?: string };

function phase(control?: WorkControlState): WorkView["phase"] {
  return control === "stopping" ? "pausing" : control === "cancelling" ? "cancelling" : undefined;
}

export class DomainActions {
  private readonly watches = new Map<string, Watch>();
  private readonly reportReads = new Map<string, Promise<void>>();
  private selectionRequest = 0;

  constructor(private readonly engine: Engine) {}

  readonly conversations = {
    list: async () => {
      this.engine.ready("face:sessions:read");
      return this.listConversations();
    },
    create: async (options: ConversationCreateOptions = {}) => {
      const generation = this.engine.generation();
      const conversation = await this.createConversation(options);
      this.engine.checkGeneration(generation);
      this.upsertConversation(conversation);
      return conversation;
    },
    select: async (id: string) => {
      const generation = this.engine.ready("face:sessions:read");
      const prior = this.engine.state().selection;
      const attempt = ++this.selectionRequest;
      const selection = { id, isDraftNew: false };
      this.engine.patch({ selection });
      try {
        await this.engine.subscribeToConversations(selection);
        const snapshot = await this.engine.snapshot(id);
        this.engine.checkGeneration(generation);
        if (attempt === this.selectionRequest && this.engine.hasFeature(F.Reports)) {
          void this.catchUpReports(id).catch(() => {});
        }
        return snapshot;
      } catch (error) {
        if (generation === this.engine.generation() && attempt === this.selectionRequest) {
          this.engine.patch({ selection: prior });
          this.engine.notice(errorCode(error), id);
          void this.engine.subscribeToConversations(prior).catch(() => {});
        }
        throw error;
      }
    },
    startNewDraft: (): string => {
      const id = this.engine.id();
      this.selectionRequest++;
      const selection = { id, isDraftNew: true };
      this.engine.patch({ selection, drafts: put(this.engine.state().drafts, id, { text: "" }) });
      if (this.engine.state().mindStatus === "ready" && hasScope(this.engine.state(), "face:sessions:read")) {
        void this.engine.subscribeToConversations(selection).catch(() => {});
      }
      return id;
    },
    rename: async (id: string, name: string) => {
      this.engine.ready("face:sessions:write");
      const { conversation } = await this.engine.data("conversation.rename", { conversation_id: id, name });
      if (conversation.conversation_id !== id) throw new SDKError("invalid_response");
      this.upsertConversation(this.visibleConversation(conversation));
      return conversation;
    },
    loadOlderMessages: async (id = this.selectedId(), limit?: number) => {
      this.engine.ready("face:sessions:read", F.MessagePaging);
      const before = this.engine.state().timelines[id]?.messageBefore;
      if (!before) return undefined;
      const page = await this.engine.data("conversation.messages", { conversation_id: id, before_seq: before, limit });
      if (page.messages.some(m => m.seq >= before)) throw new SDKError("invalid_response");
      this.engine.dispatch({ type: "timeline", id, update: t => ({
        ...t, messages: mergeMessages(t.messages, this.engine.state().detailMode === "summary" ? page.messages.map(summaryMessage) : page.messages),
        messageBefore: t.messageBefore === before ? page.next_before_seq : t.messageBefore,
      }) });
      return page;
    },
    loadOlderToolHistory: async (id = this.selectedId(), limit?: number) => {
      this.engine.ready("face:sessions:read", F.HistoryPaging);
      const cursor = this.engine.state().timelines[id]?.toolCursor;
      if (!cursor) return undefined;
      const page = await this.engine.data("conversation.tool_history", { conversation_id: id, cursor, limit });
      this.engine.dispatch({ type: "timeline", id, update: t => ({
        ...t, toolHistory: mergeToolHistory(t.toolHistory, page.tool_history.map(tool => projectToolHistory(this.engine.state(), tool, id))),
        toolCursor: t.toolCursor === cursor ? page.next_cursor : t.toolCursor,
      }) });
      return page;
    },
    compact: async (id: string, target: import("../protocol/wire.js").FaceCompactTarget) => {
      this.engine.ready("face:sessions:write", F.ContextCompaction);
      return this.engine.data("conversation.compact", { conversation_id: id, target });
    },
    compactStatus: async (id = this.selectedId()) => {
      this.engine.ready("face:sessions:read", F.ContextCompaction);
      return this.engine.data("conversation.compact.status", { conversation_id: id });
    },
  };

  readonly approvals = {
    resolve: async (id: string, decision: "allow_once" | "deny_once") => {
      const generation = this.engine.ready("face:approve");
      if (decision !== "allow_once" && decision !== "deny_once") throw new SDKError("invalid_command");
      const card = this.engine.state().approvals[id];
      if (!card?.request || card.resolution) throw new SDKError("invalid_command");
      if (card.submitting) throw new SDKError("operation_pending");
      this.engine.patch({ approvals: put(this.engine.state().approvals, id, { ...card, submitting: true }) });
      try {
        const reply = await this.engine.command("approval.resolve", { approval_id: id, decision });
        if (!this.engine.state().approvals[id]?.resolution) {
          await this.engine.snapshot(card.conversationId);
        }
        return reply;
      } catch (error) {
        if (generation === this.engine.generation()) {
          if (["approval_not_found", "approval_expired", "request_conflict", "command_timeout", "forbidden"].includes(errorCode(error))) {
            await this.engine.snapshot(card.conversationId).catch(() => {});
          }
          if (generation === this.engine.generation()) this.engine.notice(errorCode(error), card.conversationId);
        }
        throw error;
      } finally {
        if (generation === this.engine.generation()) {
          const state = this.engine.state();
          const current = state.approvals[id];
          if (current?.submitting) this.engine.patch({ approvals: put(state.approvals, id, { ...current, submitting: false }) });
        }
      }
    },
  };

  readonly hands = {
    list: async () => {
      this.engine.ready("face:hands:read");
      return this.listHands();
    },
    get: async (id: string) => {
      this.engine.ready("face:hands:read");
      const { hand } = await this.engine.data("hand.get", { hand_id: id });
      if (hand.hand_id !== id) throw new SDKError("invalid_response");
      this.engine.patch({ hands: put(this.engine.state().hands, id, hand) });
      return hand;
    },
    select: async (conversationId: string, handId: string) => {
      const generation = this.engine.ready("face:hands:read", F.HandSelection);
      if (!hasScope(this.engine.state(), "face:sessions:write")) throw new SDKError("not_permitted");
      if (this.engine.state().handSelections[conversationId]) throw new SDKError("operation_pending");
      if (!handId) throw new SDKError("invalid_command");
      this.engine.patch({ handSelections: put(this.engine.state().handSelections, conversationId, handId) });
      try {
        const result = await this.engine.data("hand.select", { conversation_id: conversationId, hand_id: handId });
        if (result.conversation_id !== conversationId || result.active_hand !== handId) throw new SDKError("invalid_response");
        this.engine.patch({ conversations: this.engine.state().conversations.map(c => c.conversation_id === conversationId ? {
          ...c, active_hand: result.active_hand,
        } : c) });
        return result;
      } catch (error) {
        if (generation === this.engine.generation()) this.engine.notice(errorCode(error), conversationId);
        throw error;
      } finally {
        if (generation === this.engine.generation()) {
          this.engine.patch({ handSelections: put(this.engine.state().handSelections, conversationId, undefined) });
        }
      }
    },
    completePath: async (input: Omit<import("../protocol/wire.js").FacePathComplete, "request_id">) => {
      this.engine.ready("face:paths:complete", F.PathCompletion);
      return this.engine.data("path.complete", input);
    },
    listCredentials: async (): Promise<FaceHandCredentialListResult> => {
      this.engine.ready("face:hands:manage", F.HandsManage);
      return this.engine.data("hand.credentials.list", {});
    },
    add: async (label: string): Promise<FaceHandAddResult> => {
      this.engine.ready("face:hands:manage", F.HandsManage);
      return this.engine.data("hand.add", { label });
    },
    remove: async (target: { id?: number; label?: string }): Promise<FaceHandRemoveResult> => {
      const generation = this.engine.ready("face:hands:manage", F.HandsManage);
      const payload = {
        ...(target.id !== undefined && { id: target.id }),
        ...(target.label !== undefined && { label: target.label }),
      };
      const result = await this.engine.data("hand.remove", payload);
      this.engine.checkGeneration(generation);
      if (result.disconnected && this.engine.state().hands[result.label]) {
        this.engine.patch({ hands: put(this.engine.state().hands, result.label, undefined) });
      }
      return result;
    },
  };

  readonly secrets = {
    list: async (): Promise<FaceSecretListResult> => {
      this.engine.ready("face:secrets:manage", F.Secrets);
      return this.engine.data("secret.list", {});
    },
    upsert: async (input: FaceSecretUpsertInput): Promise<FaceSecretUpsertResult> => {
      this.engine.ready("face:secrets:manage", F.Secrets);
      const payload: FaceSecretUpsertInput = {
        name: input.name,
        kind: input.kind,
        ...(input.description !== undefined && { description: input.description }),
        ...(input.value !== undefined && { value: input.value }),
        ...(input.value_base64 !== undefined && { value_base64: input.value_base64 }),
        ...(input.allowed_hands !== undefined && { allowed_hands: [...input.allowed_hands] }),
        ...(input.require_confirm !== undefined && { require_confirm: input.require_confirm }),
      };
      const result = await this.engine.data("secret.upsert", payload);
      if (result.secret.name !== input.name) throw new SDKError("invalid_response");
      return result;
    },
    verify: async (input: FaceSecretVerifyInput): Promise<FaceSecretVerifyResult> => {
      this.engine.ready("face:secrets:manage", F.Secrets);
      const payload: FaceSecretVerifyInput = {
        name: input.name,
        ...(input.candidate !== undefined && { candidate: input.candidate }),
        ...(input.candidate_base64 !== undefined && { candidate_base64: input.candidate_base64 }),
      };
      const result = await this.engine.data("secret.verify", payload);
      if (result.name !== input.name) throw new SDKError("invalid_response");
      return result;
    },
    delete: async (name: string): Promise<FaceSecretDeleteResult> => {
      this.engine.ready("face:secrets:manage", F.Secrets);
      const result = await this.engine.data("secret.delete", { name });
      if (result.name !== name) throw new SDKError("invalid_response");
      return result;
    },
  };

  readonly executions = {
    getRun: async (conversationId: string, runId: string) => {
      this.engine.ready("face:runs:read");
      const { run } = await this.engine.data("run.get", { conversation_id: conversationId, run_id: runId });
      if (run.run_id !== runId) throw new SDKError("invalid_response");
      const old = this.engine.state().runs[runId];
      this.engine.patch({ runs: put(this.engine.state().runs, runId, {
        conversationId, summary: run, progress: old?.progress ?? [], gap: old?.gap ?? false,
      }) });
      return run;
    },
    cancelRun: async (conversationId: string, runId: string, reason?: string) => {
      this.engine.ready("face:runs:cancel");
      return this.engine.command("run.cancel", { conversation_id: conversationId, run_id: runId, reason });
    },
    listTasks: async (conversationId: string, query: TaskQuery = {}) => {
      this.engine.ready("face:tasks:read");
      const page = await this.engine.data("task.list", { ...query, conversation_id: conversationId });
      if (page.tasks.some(task => task.conversation_id !== conversationId)) throw new SDKError("invalid_response");
      this.engine.patch({ tasks: Object.assign(dict(), this.engine.state().tasks, indexBy(page.tasks, t => t.task_id)) });
      return page;
    },
    getTask: async (conversationId: string, taskId: string) => {
      this.engine.ready("face:tasks:read");
      const { task } = await this.engine.data("task.get", { conversation_id: conversationId, task_id: taskId });
      if (task.task_id !== taskId || task.conversation_id !== conversationId) throw new SDKError("invalid_response");
      this.engine.patch({ tasks: put(this.engine.state().tasks, taskId, task) });
      return task;
    },
    readTaskLog: async (conversationId: string, taskId: string, offset = 0, limit = 16384) => {
      this.engine.ready("face:tasks:read");
      const page = await this.engine.data("task.log", { conversation_id: conversationId, task_id: taskId, offset, limit });
      if (page.task_id !== taskId || page.offset !== offset) throw new SDKError("invalid_response");
      const logs = this.engine.state().taskLogs;
      const visible = this.engine.state().detailMode === "transparent" ? page : { ...page, data: "" };
      this.engine.patch({ taskLogs: put(logs, taskId, put(logs[taskId] ?? dict(), String(offset), visible)) });
      return visible;
    },
    cancelTask: async (conversationId: string, taskId: string, reason?: string) => {
      this.engine.ready("face:tasks:cancel");
      if (!hasScope(this.engine.state(), "face:tasks:read")) throw new SDKError("not_permitted");
      const result = await this.engine.data("task.cancel", { conversation_id: conversationId, task_id: taskId, reason });
      if (result.task.task_id !== taskId || result.task.conversation_id !== conversationId) throw new SDKError("invalid_response");
      this.engine.patch({ tasks: put(this.engine.state().tasks, taskId, result.task) });
      return result;
    },
    getTaskResult: async (conversationId: string, taskId: string) => {
      this.engine.ready("face:tasks:read", F.TaskResults);
      if (this.engine.state().detailMode !== "transparent") throw new SDKError("not_permitted");
      const result = await this.engine.data("task.result", { conversation_id: conversationId, task_id: taskId });
      if (result.task_id !== taskId) throw new SDKError("invalid_response");
      const state = this.engine.state();
      const blocks = visibleToolBlocks(state, result.blocks, conversationId);
      this.engine.patch({ taskResults: put(state.taskResults, taskId, blocks) });
      return { ...result, blocks };
    },
    listToolOutputs: async (conversationId: string, beforeSeq?: number, limit?: number) => {
      this.engine.ready("face:runs:output", F.ToolOutput);
      if (this.engine.state().detailMode !== "transparent") throw new SDKError("not_permitted");
      const page = await this.engine.data("tool_output.list", { conversation_id: conversationId, before_seq: beforeSeq, limit });
      const output = this.engine.state().toolOutputs;
      const items = beforeSeq ? output[conversationId] ?? [] : [];
      this.engine.patch({ toolOutputs: put(output, conversationId,
        [...new Map([...items, ...page.outputs].map(o => [o.output_id, o])).values()]) });
      return page;
    },
    readToolOutput: async (conversationId: string, outputId: string, offset = 0, limit?: number) => {
      this.engine.ready("face:runs:output", F.ToolOutput);
      if (this.engine.state().detailMode !== "transparent") throw new SDKError("not_permitted");
      const page = await this.engine.data("tool_output.read", { conversation_id: conversationId, output_id: outputId, offset, limit });
      if (page.output_id !== outputId || (page.status === "available" && page.offset !== offset)) throw new SDKError("invalid_response");
      const pages = this.engine.state().toolOutputPages;
      this.engine.patch({ toolOutputPages: put(pages, outputId,
        put(page.status === "available" ? pages[outputId] ?? dict() : dict(), String(page.offset), page)) });
      return page;
    },
  };

  readonly work = {
    list: async (conversationId: string, before?: string, limit?: number) => {
      this.engine.ready("face:tasks:read", F.WorkControl);
      const page = await this.engine.data("work.list", { conversation_id: conversationId, before, limit });
      for (const item of page.works) this.storeWork(conversationId, item, true);
      return page;
    },
    get: async (conversationId: string, workId: string) => {
      this.engine.ready("face:tasks:read", F.Work);
      return this.getWork(conversationId, workId);
    },
    create: async (conversationId: string, failedTaskId: string, baselineTaskId: string) => {
      this.engine.ready("face:chat", F.Work);
      if (failedTaskId === baselineTaskId) throw new SDKError("invalid_command");
      const result = await this.engine.data("work.create", {
        conversation_id: conversationId, failed_task_id: failedTaskId, baseline_task_id: baselineTaskId,
      });
      this.storeWork(conversationId, result);
      return result;
    },
    takeover: (conversationId: string, workId: string, expectedVersion?: number) =>
      this.controlWork("work.takeover", conversationId, workId, expectedVersion),
    resume: (conversationId: string, workId: string, expectedVersion?: number) =>
      this.controlWork("work.resume", conversationId, workId, expectedVersion),
    cancel: (conversationId: string, workId: string, expectedVersion?: number) =>
      this.controlWork("work.cancel", conversationId, workId, expectedVersion),
    watchWork: (workId: string, options: WorkWatchOptions = {}): (() => void) => this.watchWork(workId, options),
  };

  readonly reports = {
    list: async (conversationId: string, query: ReportQuery = {}) => {
      this.engine.ready("face:sessions:read", F.Reports);
      return this.reportPage(conversationId, query);
    },
    loadMore: async (conversationId = this.selectedId(), limit?: number) => {
      this.engine.ready("face:sessions:read", F.Reports);
      const before = this.engine.state().reports[conversationId]?.olderCursor;
      return before ? this.reportPage(conversationId, { before, limit }) : Promise.resolve(undefined);
    },
  };

  async createConversation({ name, activeHandId, projectId }: ConversationCreateOptions) {
    this.engine.ready("face:sessions:write");
    if (activeHandId) this.engine.ready("face:hands:read", F.HandSelection);
    const { conversation } = await this.engine.data("conversation.create", {
      name, active_hand_id: activeHandId,
      ...(this.engine.hasFeature(F.Projects) && projectId !== undefined && { project_id: projectId }),
    });
    if (activeHandId && conversation.active_hand !== activeHandId) throw new SDKError("invalid_response");
    return this.visibleConversation(conversation);
  }

  async listConversations() {
    const { conversations } = await this.engine.data("conversation.list", {});
    const visible = conversations.map(conversation => this.visibleConversation(conversation));
    this.engine.patch({ conversations: visible });
    return visible;
  }

  async listHands() {
    const { hands } = await this.engine.data("hand.list", {});
    this.engine.patch({ hands: indexBy(hands, hand => hand.hand_id) });
    return hands;
  }

  onEvent(event: DomainEvent): void {
    if (event.type === "report.changed" && event.conversation_id && this.canReadReports()) {
      void this.catchUpReports(event.conversation_id).catch(() => {});
    }
    if (event.type === "conversation.changed" && event.conversation_id &&
        this.engine.state().mindStatus === "ready" && hasScope(this.engine.state(), "face:sessions:read")) {
      const id = event.conversation_id;
      if (id === this.engine.state().selection.id &&
          (this.engine.state().timelines[id]?.snapshotVersion ?? 0) < event.data.snapshot_version) {
        void this.engine.snapshot(id).catch(() => {});
      }
      if (!this.engine.state().conversations.some(c => c.conversation_id === id)) {
        void this.listConversations().catch(() => {});
      }
    }
  }

  canReadReports(): boolean {
    const state = this.engine.state();
    return this.engine.hasFeature(F.Reports) && hasScope(state, "face:sessions:read") &&
      (hasScope(state, "face:tasks:read") || hasScope(state, "face:approve"));
  }

  catchUpReports(conversationId: string): Promise<void> {
    if (!this.canReadReports()) return Promise.resolve();
    const existing = this.reportReads.get(conversationId);
    if (existing) return existing;
    const generation = this.engine.generation();
    const promise = this.readNewReports(conversationId, generation).finally(() => {
      if (this.reportReads.get(conversationId) === promise) this.reportReads.delete(conversationId);
    });
    this.reportReads.set(conversationId, promise);
    return promise;
  }

  watchedConversations(): string[] {
    return [...new Set([...this.watches.values()].map(w => w.conversationId))];
  }

  async refreshWatchedWork(generation: number): Promise<void> {
    if (!this.engine.hasFeature(F.Work) || !hasScope(this.engine.state(), "face:tasks:read")) return;
    for (const [id, watch] of this.watches) {
      this.engine.checkGeneration(generation);
      await this.getWork(watch.conversationId, id).catch(error => {
        this.engine.checkGeneration(generation);
        this.engine.notice(errorCode(error), watch.conversationId);
      });
    }
  }

  connectionChanged(): void { this.reportReads.clear(); }

  reset(): void {
    this.connectionChanged();
    for (const watch of this.watches.values()) watch.stop();
  }

  private async reportPage(conversationId: string, query: ReportQuery) {
    if (query.before && query.after) throw new SDKError("invalid_command");
    const page = await this.engine.data("report.list", { ...query, conversation_id: conversationId });
    this.engine.dispatch({
      type: "reports", id: conversationId, page, direction: query.before ? "older" : query.after ? "newer" : "initial",
    });
    return page;
  }

  private async readNewReports(conversationId: string, generation: number): Promise<void> {
    let after = this.engine.state().reports[conversationId]?.newerCursor;
    const visited = new Set<string>();
    for (;;) {
      const page = await this.reportPage(conversationId, { after });
      this.engine.checkGeneration(generation);
      if (!after || !page.has_more || !page.newer_cursor || page.newer_cursor === after || visited.has(page.newer_cursor)) return;
      visited.add(after);
      after = page.newer_cursor;
    }
  }

  private async getWork(conversationId: string, workId: string) {
    const detail = await this.engine.data("work.get", { conversation_id: conversationId, work_id: workId });
    if (detail.work_id !== workId) throw new SDKError("invalid_response");
    this.storeWork(conversationId, detail);
    return detail;
  }

  private storeWork(conversationId: string, detail: FaceWork, summary = false): void {
    const state = this.engine.state();
    const work = state.work;
    if (state.detailMode === "summary" || !hasScope(state, "face:chat")) {
      detail = {
        ...detail, steps: detail.steps.map(({ conclusion: _text, evidence: _evidence, ...step }) => step),
      };
    }
    const prior = work[detail.work_id];
    if (prior && (prior.detail.version > detail.version || (summary && prior.detail.version === detail.version))) return;
    this.engine.patch({ work: put(work, detail.work_id, {
      conversationId, detail, phase: phase(detail.control_state), submitting: prior?.submitting,
    }) });
  }

  private async controlWork(operation: WorkOperation, conversationId: string, workId: string, expectedVersion?: number) {
    const generation = this.engine.ready("face:chat", operation === "work.cancel" ? F.WorkCancel : F.WorkControl);
    let view = this.engine.state().work[workId];
    if (!view) {
      await this.getWork(conversationId, workId);
      this.engine.checkGeneration(generation);
      view = this.engine.state().work[workId];
    }
    if (!view || view.conversationId !== conversationId) throw new SDKError("invalid_command");
    if (view.submitting) throw new SDKError("operation_pending");
    const version = expectedVersion ?? view.detail.version;
    this.engine.patch({ work: put(this.engine.state().work, workId, {
      ...view, submitting: true, phase: operation === "work.takeover" ? "pausing" :
        operation === "work.cancel" ? "cancelling" : view.phase,
    }) });
    try {
      const result = await this.engine.data(operation, { conversation_id: conversationId, work_id: workId, expected_version: version });
      if (result.work_id !== workId) throw new SDKError("invalid_response");
      this.storeWork(conversationId, result);
      return result;
    } catch (error) {
      if (generation === this.engine.generation()) {
        if (errorCode(error) === "request_conflict") await this.getWork(conversationId, workId).catch(() => {});
        if (generation === this.engine.generation()) this.engine.notice(errorCode(error), conversationId);
      }
      throw error;
    } finally {
      if (generation === this.engine.generation()) {
        const current = this.engine.state().work[workId];
        if (current) this.engine.patch({ work: put(this.engine.state().work, workId, {
          ...current, submitting: false, phase: phase(current.detail.control_state),
        }) });
      }
    }
  }

  private watchWork(id: string, options: WorkWatchOptions): () => void {
    const conversationId = options.conversationId ?? this.engine.state().work[id]?.conversationId ?? this.selectedId();
    this.watches.get(id)?.stop();
    const interval = Math.min(30000, Math.max(250, Number.isFinite(options.intervalMs) ? options.intervalMs! : 2000));
    let left = Math.min(120, Math.max(1, Number.isFinite(options.maxPolls) ? options.maxPolls! : 60));
    const watch: Watch = {
      conversationId,
      stop: () => {
        if (watch.timer !== undefined) clearTimeout(watch.timer);
        if (this.watches.get(id) === watch) this.watches.delete(id);
      },
    };
    const poll = async () => {
      if (this.watches.get(id) !== watch) return;
      if (this.engine.state().mindStatus === "ready") {
        try {
          this.engine.ready("face:tasks:read", F.Work);
          const detail = await this.getWork(conversationId, id);
          if (detail.report_id) watch.stop();
        } catch (error) {
          if (["not_permitted", "feature_unavailable", "forbidden", "unauthorized"].includes(errorCode(error))) watch.stop();
        }
      }
      if (this.watches.get(id) !== watch || --left <= 0) watch.stop();
      else watch.timer = setTimeout(() => void poll(), interval);
    };
    this.watches.set(id, watch);
    watch.timer = setTimeout(() => void poll(), interval);
    return watch.stop;
  }

  private selectedId(): string {
    const selection = this.engine.state().selection;
    if (selection.isDraftNew) throw new SDKError("invalid_command");
    return selection.id;
  }

  private visibleConversation(conversation: State["conversations"][number]): State["conversations"][number] {
    const { active_hand, project_id, ...summary } = conversation;
    const state = this.engine.state();
    return {
      ...summary,
      ...(active_hand !== undefined && hasScope(state, "face:hands:read") && { active_hand }),
      ...(project_id !== undefined && this.engine.hasFeature(F.Projects) &&
        hasScope(state, "face:sessions:read") && { project_id }),
    };
  }

  private upsertConversation(conversation: State["conversations"][number]): void {
    const old = this.engine.state().conversations;
    this.engine.patch({ conversations: old.some(c => c.conversation_id === conversation.conversation_id)
      ? old.map(c => c.conversation_id === conversation.conversation_id ? conversation : c)
      : [...old, conversation] });
  }
}

type ConversationSettings = Omit<FaceConversationSettingsSet, "request_id" | "conversation_id">;

export class ModelsActions {
  private catalogRequest = 0;
  private appliedCatalogRequest = 0;

  constructor(private readonly engine: Engine) {}

  canRead(): boolean {
    const state = this.engine.state();
    return hasScope(state, "face:chat") || hasScope(state, "face:sessions:read");
  }

  readonly refresh = async () => {
    this.engine.ready(undefined, F.Models);
    if (!this.canRead()) throw new SDKError("not_permitted");
    return this.loadCatalog();
  };

  async loadCatalog() {
    const request = ++this.catalogRequest;
    const generation = this.engine.generation();
    const catalog = await this.engine.data("model.list", {});
    this.engine.checkGeneration(generation);
    if (request > this.appliedCatalogRequest) {
      this.appliedCatalogRequest = request;
      this.engine.patch({ modelCatalog: catalog });
    }
    return catalog;
  }

  readonly upsertProvider = (input: Omit<FaceProviderUpsert, "request_id">) =>
    this.mutate(() => this.engine.data("provider.upsert", input));

  readonly deleteProvider = async (name: string): Promise<void> => {
    await this.mutate(() => this.engine.data("provider.delete", { name }));
  };

  readonly testProvider = async (name: string, modelId?: string) => {
    this.engine.ready("face:models:manage", F.Models);
    return this.engine.data("provider.test", { name, model_id: modelId });
  };

  readonly discoverProviderModels = async (name: string) => {
    this.engine.ready("face:models:manage", F.Models);
    return this.engine.data("provider.models", { name });
  };

  readonly upsertModel = (input: Omit<FaceModelUpsert, "request_id">) =>
    this.mutate(() => this.engine.data("model.upsert", input));

  readonly deleteModel = async (id: string): Promise<void> => {
    await this.mutate(() => this.engine.data("model.delete", { id }));
  };

  readonly setDefaultModel = (modelId: string) =>
    this.mutate(() => this.engine.data("model.default.set", { model_id: modelId }));

  readonly setConversationSettings = async (conversationId: string, settings: ConversationSettings) => {
    const generation = this.engine.ready("face:sessions:write", F.Models);
    const projectUpdated = settings.project_id !== undefined;
    if (projectUpdated && !this.engine.hasFeature(F.Projects)) throw new SDKError("feature_unavailable");
    if (!hasScope(this.engine.state(), "face:chat")) throw new SDKError("not_permitted");
    const result = await this.engine.data("conversation.settings.set", { ...settings, conversation_id: conversationId });
    this.engine.checkGeneration(generation);
    this.engine.dispatch({ type: "conversation_settings", id: conversationId, settings: result, projectUpdated });
    return result;
  };

  private async mutate<T>(action: () => Promise<T>): Promise<T> {
    const generation = this.engine.ready("face:models:manage", F.Models);
    const result = await action();
    this.engine.checkGeneration(generation);
    if (this.canRead()) await this.loadCatalog();
    return result;
  }
}

export class ProjectsActions {
  private listRequest = 0;
  private appliedListRequest = 0;

  constructor(private readonly engine: Engine) {}

  readonly refresh = async () => {
    this.engine.ready("face:sessions:read", F.Projects);
    return this.loadProjects();
  };

  async loadProjects() {
    const request = ++this.listRequest;
    const generation = this.engine.generation();
    const { projects } = await this.engine.data("project.list", {});
    this.engine.checkGeneration(generation);
    if (request > this.appliedListRequest) {
      this.appliedListRequest = request;
      this.engine.patch({ projects });
    }
    return projects;
  }

  readonly upsert = async (input: Omit<FaceProjectUpsert, "request_id">) => {
    const generation = this.engine.ready("face:sessions:write", F.Projects);
    const project = await this.engine.data("project.upsert", input);
    this.engine.checkGeneration(generation);
    if (input.id && project.id !== input.id) throw new SDKError("invalid_response");
    if (hasScope(this.engine.state(), "face:sessions:read")) await this.loadProjects();
    return project;
  };

  readonly delete = async (id: string): Promise<void> => {
    const generation = this.engine.ready("face:sessions:write", F.Projects);
    await this.engine.data("project.delete", { id });
    this.engine.checkGeneration(generation);
    this.appliedListRequest = this.listRequest;
    const state = this.engine.state();
    this.engine.patch({
      projects: state.projects.filter(p => p.id !== id),
      conversations: state.conversations.map(c => c.project_id === id ? { ...c, project_id: undefined } : c),
      conversationSettings: updateDict(state.conversationSettings, settings => {
        if (settings.project_id !== id) return settings;
        const { project_id: _project, ...rest } = settings;
        return rest;
      }),
    });
    this.engine.checkGeneration(generation);
    if (hasScope(this.engine.state(), "face:sessions:read")) await this.loadProjects();
  };
}

export type FaceSettingsUpdate = { default_mode?: FaceSecurityMode; review_model_id?: string };

export class SettingsActions {
  private request = 0;
  private appliedRequest = 0;

  constructor(private readonly engine: Engine) {}

  canRead(): boolean {
    const state = this.engine.state();
    return hasScope(state, "face:chat") || hasScope(state, "face:sessions:read");
  }

  readonly refresh = async () => {
    this.engine.ready(undefined, F.Settings);
    if (!this.canRead()) throw new SDKError("not_permitted");
    return this.loadSettings();
  };

  async loadSettings() {
    return this.save(this.engine.data("settings.get", {}));
  }

  readonly update = async (patch: FaceSecurityMode | FaceSettingsUpdate) => {
    this.engine.ready("face:models:manage", F.Settings);
    const body: FaceSettingsUpdate = typeof patch === "string" ? { default_mode: patch } : patch;
    return this.save(this.engine.data("settings.set", body));
  };

  private async save(reply: Promise<FaceSettingsResult>) {
    const request = ++this.request;
    const generation = this.engine.generation();
    const settings = await reply;
    this.engine.checkGeneration(generation);
    if (request > this.appliedRequest) {
      this.appliedRequest = request;
      this.engine.patch({ workspaceSettings: settings });
    }
    return settings;
  }
}
