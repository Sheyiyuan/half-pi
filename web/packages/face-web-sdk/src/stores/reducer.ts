import { utf8Bytes } from "../protocol/schema.js";
import { parseArtifactRef } from "../protocol/artifacts.js";
import {
  FaceFeature, MAX_CHAT_STREAM_BYTES, MAX_REASONING_BYTES, MAX_THINKING_STREAM_BYTES,
  type ConversationSnapshot, type FaceCapabilitiesResult, type FaceChatDelta, type FaceChatToolProgress,
  type FaceConversationSettingsResult, type FaceRunProgress, type FaceScope, type FaceUsage,
  type FaceReportListResult, type FaceMessage, type ToolHistoryProjection, type ToolOutputView, type ToolResultBlock,
} from "../protocol/wire.js";
import type { DomainEvent } from "../protocol/validators.js";
import {
  dict, emptyTimeline, put, updateDict,
  type ApprovalCard, type ArtifactView, type ChatStream, type Diagnostic, type LiveTool, type ReportFeed, type State, type Timeline,
} from "./state.js";

function lastIndex<T>(items: T[], predicate: (item: T) => boolean): number {
  for (let i = items.length - 1; i >= 0; i--) if (predicate(items[i]!)) return i;
  return -1;
}

const MAX_TOOL_PROGRESS = 64;
const MAX_RUN_PROGRESS = 256;

export type Action =
  | { type: "patch"; patch: Partial<State> }
  | { type: "capabilities"; capabilities: FaceCapabilitiesResult; summaryOnly: boolean }
  | { type: "timeline"; id: string; update: (value: Timeline) => Timeline }
  | { type: "snapshot"; snapshot: ConversationSnapshot }
  | { type: "conversation_settings"; id: string; settings: FaceConversationSettingsResult; projectUpdated: boolean }
  | { type: "event"; event: DomainEvent }
  | { type: "delta"; delta: FaceChatDelta }
  | { type: "run_progress"; progress: FaceRunProgress }
  | { type: "tool_progress"; progress: FaceChatToolProgress }
  | { type: "reports"; id: string; page: FaceReportListResult; direction: "older" | "newer" | "initial" }
  | { type: "artifacts"; entries: readonly (readonly [string, ArtifactView])[] }
  | { type: "diagnostic"; value: Omit<Diagnostic, "count"> };

export function hasScope(state: State, scope: FaceScope): boolean {
  return state.capabilities?.identity.scopes.includes(scope) === true;
}

export function canReadArtifacts(state: State): boolean {
  return hasScope(state, "face:sessions:read") && state.capabilities?.features.includes(FaceFeature.Artifacts) === true;
}

export function canUploadArtifacts(state: State): boolean {
  return hasScope(state, "face:chat") && hasScope(state, "face:sessions:write") &&
    state.capabilities?.features.includes(FaceFeature.Artifacts) === true;
}

function updateArtifacts(state: State, entries: readonly (readonly [string, ArtifactView])[]): State {
  if ((!canReadArtifacts(state) && !canUploadArtifacts(state)) || !entries.length) return state;
  const artifacts = Object.assign(dict<ArtifactView>(), state.artifacts);
  for (const [id, entry] of entries) {
    const prior = artifacts[id];
    if (prior && prior.conversationId !== entry.conversationId) continue;
    const status = prior?.status === "deleted" || (prior?.status === "expired" && entry.status === "ready")
      ? prior.status : entry.status;
    artifacts[id] = { ...prior, ...entry, status };
  }
  return { ...state, artifacts };
}

export function scrubProjection<T extends { args?: unknown; result?: unknown; projection_version?: string }>(v: T): T {
  const { args: _args, result: _result, projection_version: _version, ...summary } = v;
  return summary as T;
}

export function visibleToolBlocks(state: State, blocks: ToolResultBlock[], conversationId: string): ToolResultBlock[] {
  const artifacts = canReadArtifacts(state);
  return blocks.filter(block => block.kind === "artifact"
    ? artifacts && parseArtifactRef(block.content)?.conversation_id === conversationId : state.detailMode !== "summary");
}

export function projectToolOutput<T extends { args?: unknown; result?: ToolOutputView; projection_version?: string }>(
  state: State, value: T, conversationId: string,
): T {
  const summaryOnly = state.detailMode === "summary";
  const output = value.result;
  const blocks = output?.blocks && visibleToolBlocks(state, output.blocks, conversationId);
  if (summaryOnly) {
    const summary = scrubProjection(value);
    if (!output || !blocks?.length) return summary;
    const { stdout: _stdout, stderr: _stderr, ...metadata } = output;
    return { ...summary, projection_version: value.projection_version, result: { ...metadata, blocks } };
  }
  if (!output || blocks?.length === output.blocks?.length) return value;
  if (!blocks?.length && !output.stdout && !output.stderr) {
    return { ...value, projection_version: value.args ? value.projection_version : undefined, result: undefined };
  }
  return { ...value, result: { ...output, blocks } };
}

export function timelineUpdate(state: State, id: string, update: (value: Timeline) => Timeline): State {
  const current = state.timelines[id] ?? emptyTimeline();
  const next = update(current);
  return next === current ? state : { ...state, timelines: put(state.timelines, id, next) };
}

export function mergeMessages(a: FaceMessage[], b: FaceMessage[]): FaceMessage[] {
  return [...new Map([...a, ...b].map(m => [m.seq, m])).values()].sort((x, y) => x.seq - y.seq);
}
export function mergeToolHistory(a: ToolHistoryProjection[], b: ToolHistoryProjection[]): ToolHistoryProjection[] {
  return [...new Map([...a, ...b].map(item => [JSON.stringify([item.request_id, item.ordinal]), item])).values()]
    .sort((x, y) => Date.parse(x.created_at) - Date.parse(y.created_at) || x.ordinal - y.ordinal);
}

function applyCapabilities(state: State, capabilities: FaceCapabilitiesResult, summaryOnly: boolean): State {
  const next: State = { ...state, capabilities, detailMode: summaryOnly ? "summary" : "transparent" };
  const canReadSessions = hasScope(next, "face:sessions:read");
  const canChat = hasScope(next, "face:chat");
  const hasProjects = capabilities.features.includes(FaceFeature.Projects);
  if (!capabilities.features.includes(FaceFeature.Models) || (!canChat && !canReadSessions)) next.modelCatalog = undefined;
  if (!capabilities.features.includes(FaceFeature.Settings) || (!canChat && !canReadSessions)) next.workspaceSettings = undefined;
  if (!hasProjects || !canReadSessions) next.projects = [];
  if (!canReadSessions) {
    next.conversationSettings = dict();
    next.conversations = [];
    next.timelines = dict();
    next.selection = { ...next.selection, isDraftNew: true };
    next.reports = dict();
    next.work = dict();
  } else if (!hasProjects) {
    next.conversations = next.conversations.map(({ project_id: _project, ...conversation }) => conversation);
    next.conversationSettings = updateDict(next.conversationSettings, ({ project_id: _project, ...settings }) => settings);
  }
  if (!capabilities.features.includes(FaceFeature.ChatUsage)) {
    next.timelines = updateDict(next.timelines, ({ usage: _usage, ...timeline }) => timeline);
  }
  if (!canChat) {
    next.timelines = updateDict(next.timelines, timeline => ({ ...timeline, stream: undefined }));
  } else if (!capabilities.features.includes(FaceFeature.ChatSteer)) {
    next.timelines = updateDict(next.timelines, timeline => {
      if (!timeline.stream?.pendingSteers) return timeline;
      return { ...timeline, stream: { ...timeline.stream, pendingSteers: undefined } };
    });
  }
  if (!hasScope(next, "face:approve")) {
    next.approvals = dict();
    next.approvalConversationIds = [];
  }
  if (!hasScope(next, "face:hands:read")) {
    next.hands = dict();
    next.handSelections = dict();
    next.conversations = next.conversations.map(({ active_hand: _hand, ...summary }) => summary);
  }
  if (!hasScope(next, "face:runs:read")) next.runs = dict();
  if (summaryOnly || !hasScope(next, "face:chat")) {
    next.work = updateDict(next.work, work => ({ ...work, detail: {
      ...work.detail, steps: work.detail.steps.map(({ conclusion: _text, evidence: _evidence, ...step }) => step),
    } }));
  }
  if (!hasScope(next, "face:tasks:read")) {
    next.tasks = dict();
    next.work = dict();
    next.taskLogs = dict();
    next.taskResults = dict();
  }
  if (summaryOnly || !hasScope(next, "face:runs:output")) {
    next.toolOutputs = dict();
    next.toolOutputPages = dict();
    next.taskLogs = dict();
    next.taskResults = dict();
    next.runs = updateDict(next.runs, r => ({ ...r, progress: [], gap: false }));
    next.reports = dropEvidence(next.reports);
  }
  if (!hasScope(next, "face:approve") || !hasScope(next, "face:tasks:read") || !hasScope(next, "face:chat")) {
    next.reports = dropEvidence(next.reports);
  }
  const oldScopes = state.capabilities?.identity.scopes ?? [];
  if (!capabilities.features.includes("reports.v1") ||
    (oldScopes.includes("face:approve") && !hasScope(next, "face:approve")) ||
    (oldScopes.includes("face:tasks:read") && !hasScope(next, "face:tasks:read")) ||
    state.capabilities?.features.some(f => ["delegations.v1", "rule_reports.v1", "work.v1"].includes(f) &&
      !capabilities.features.includes(f))) next.reports = dict();
  if (!capabilities.features.includes("work.v1")) next.work = dict();
  if (!capabilities.features.includes("tool_output.v1")) {
    next.toolOutputs = dict();
    next.toolOutputPages = dict();
  }
  const artifacts = canReadArtifacts(next);
  if (!artifacts && !canUploadArtifacts(next)) {
    next.artifacts = dict();
  }
  if (!artifacts) {
    next.taskResults = updateDict(next.taskResults, blocks => blocks.filter(block => block.kind !== "artifact"));
  }
  if (summaryOnly || !artifacts) {
    next.timelines = updateDict(next.timelines, (t, id) => ({
      ...t,
      messages: summaryOnly ? t.messages.map(summaryMessage) : t.messages,
      toolHistory: t.toolHistory.map(tool => projectToolHistory(next, tool, id)),
      liveTools: t.liveTools.map(t => ({
        ...t,
        called: summaryOnly && t.called ? scrubProjection(t.called) : t.called,
        completed: t.completed && projectToolOutput(next, t.completed, id),
        ...(summaryOnly && { progress: [], gap: false }),
      })),
    }));
  }
  if (summaryOnly) {
    next.approvals = updateDict(next.approvals, a => ({ ...a, request: a.request && scrubProjection(a.request) }));
  }
  return next;
}

function dropEvidence(source: State["reports"]): State["reports"] {
  return updateDict(source, feed => ({ ...feed, items: feed.items.map(report => ({ ...report, evidence: [] })) }));
}
export const summaryMessage = (m: FaceMessage): FaceMessage =>
  m.role === "tool" ? { ...m, content: "Tool result recorded. See tool history for available details." } : m;
export function projectToolHistory(state: State, tool: ToolHistoryProjection, id: string): ToolHistoryProjection {
  const projected = projectToolOutput(state, tool, id);
  return state.detailMode === "summary" ? { ...projected, detail_mode: "summary" } : projected;
}

function applySnapshot(state: State, s: ConversationSnapshot): State {
  const id = s.conversation_id;
  const old = state.timelines[id] ?? emptyTimeline();
  const canReadSessions = hasScope(state, "face:sessions:read");
  const projects = state.capabilities?.features.includes(FaceFeature.Projects);
  const projectId = projects && canReadSessions ? s.project_id || undefined : undefined;
  const latestUsage = old.usage && (!s.usage || old.usage.turns > s.usage.turns) ? old.usage : s.usage;
  const usage = canReadSessions && state.capabilities?.features.includes(FaceFeature.ChatUsage) ? latestUsage : undefined;
  const summaryOnly = state.detailMode === "summary";
  const approvals = updateDict(state.approvals, a => a.conversationId === id && !a.resolution ? undefined : a);
  if (hasScope(state, "face:approve")) {
    for (const approval of s.pending_approvals) {
      const card = state.approvals[approval.approval_id];
      if (card?.resolution) continue;
      approvals[approval.approval_id] = {
        request: summaryOnly ? scrubProjection(approval) : approval, conversationId: id, submitting: card?.submitting ?? false,
      };
    }
  }
  const runs = updateDict(state.runs, r => r.conversationId === id && r.summary && !r.summary.finished_at ? undefined : r);
  if (hasScope(state, "face:runs:read")) {
    for (const run of s.active_runs) {
      const prior = state.runs[run.run_id];
      runs[run.run_id] = { conversationId: id, summary: run, progress: prior?.progress ?? [], gap: prior?.gap ?? false };
    }
  }
  const tasks = Object.assign(dict<State["tasks"][string]>(), state.tasks);
  for (const task of s.tasks) {
    const old = tasks[task.task_id];
    if (hasScope(state, "face:tasks:read") && (!old || Date.parse(task.updated_at) >= Date.parse(old.updated_at))) {
      tasks[task.task_id] = task;
    }
  }
  const conversations = state.conversations.map(c => c.conversation_id === id ? {
    ...c, name: s.name, mode: s.mode, active_hand: hasScope(state, "face:hands:read") ? s.active_hand : undefined,
    ...(projects && { project_id: projectId }),
  } : c);
  const messages = summaryOnly ? s.messages.map(summaryMessage) : s.messages;
  const tools = (s.tool_history ?? []).map(tool => projectToolHistory(state, tool, id));
  return {
    ...state, conversations, approvals, runs, tasks,
    conversationSettings: canReadSessions ? put(state.conversationSettings, id, {
      model_id: s.model_id ?? "", reasoning_effort: s.reasoning_effort ?? "", context_window: s.context_window ?? 0,
      ...(projectId && { project_id: projectId }),
    }) : state.conversationSettings,
    approvalConversationIds: hasScope(state, "face:approve")
      ? [...new Set([...state.approvalConversationIds, id])] : [],
    timelines: put(state.timelines, id, {
      ...old, messages: mergeMessages(old.messages, messages),
      messageBefore: old.messages[0] && old.messages[0].seq < (messages[0]?.seq ?? Infinity)
        ? old.messageBefore : s.history?.next_before_seq ?? (messages[0]?.seq === 1 ? undefined : messages[0]?.seq),
      toolHistory: mergeToolHistory(old.toolHistory, tools),
      toolCursor: old.toolHistory.length > tools.length ? old.toolCursor : s.history?.tool_next_cursor,
      pendingChats: s.pending_chats, snapshotVersion: s.snapshot_version,
      usage,
    }),
  };
}

function applyToolEvent(state: State, event: Extract<DomainEvent, { type: "chat.tool_called" | "chat.tool_completed" }>): State {
  return timelineUpdate(state, event.conversation_id!, timeline => {
    const data = projectToolOutput(state, event.data, event.conversation_id!);
    const tools = [...timeline.liveTools];
    const latest = lastIndex(tools, t => t.requestId === data.request_id && t.tool === data.tool && !t.completed);
    if (event.type === "chat.tool_called") {
      tools.push({ requestId: data.request_id, tool: data.tool, called: data as LiveTool["called"], progress: [], gap: false });
    } else if (latest >= 0) {
      tools[latest] = { ...tools[latest]!, completed: data as LiveTool["completed"] };
    } else {
      tools.push({ requestId: data.request_id, tool: data.tool, completed: data as LiveTool["completed"], progress: [], gap: true });
    }
    return { ...timeline, liveTools: tools.slice(-128) };
  });
}

function applyEvent(state: State, event: DomainEvent): State {
  const id = event.conversation_id!;
  switch (event.type) {
    case "artifact.ready":
      return updateArtifacts(state, [[event.data.artifact_id, { artifact: event.data, announced: true, conversationId: id, status: "ready" }]]);
    case "approval.requested": {
      if (!hasScope(state, "face:approve") || state.approvals[event.data.approval_id]?.resolution) return state;
      const card = state.approvals[event.data.approval_id];
      const request = state.detailMode === "summary" ? scrubProjection(event.data) : event.data;
      const next: ApprovalCard = { conversationId: id, request, submitting: card?.submitting ?? false };
      return { ...state, approvals: put(state.approvals, event.data.approval_id, next) };
    }
    case "approval.resolved": {
      if (!hasScope(state, "face:approve")) return state;
      const card = state.approvals[event.data.approval_id];
      return { ...state, approvals: put(state.approvals, event.data.approval_id, {
        ...card, conversationId: id, submitting: false, resolution: event.data,
      }) };
    }
    case "hand.connected":
      return !hasScope(state, "face:hands:read") ? state : {
        ...state, hands: put(state.hands, event.data.hand_id, { ...event.data, connected: true }),
      };
    case "hand.disconnected":
      return { ...state, hands: put(state.hands, event.data.hand_id, undefined) };
    case "task.changed":
      return !hasScope(state, "face:tasks:read") ? state : { ...state, tasks: put(state.tasks, event.data.task_id, event.data) };
    case "remote_run.changed": {
      if (!hasScope(state, "face:runs:read")) return state;
      const run = state.runs[event.data.run_id];
      return { ...state, runs: put(state.runs, event.data.run_id, {
        ...run, conversationId: id, change: event.data, progress: run?.progress ?? [], gap: run?.gap ?? false,
      }) };
    }
    case "chat.tool_called":
    case "chat.tool_completed": return hasScope(state, "face:chat") ? applyToolEvent(state, event) : state;
    case "chat.steered": {
      if (!hasScope(state, "face:chat") || !state.capabilities?.features.includes(FaceFeature.ChatSteer)) return state;
      return timelineUpdate(state, id, timeline => {
        const { data } = event;
        const current = timeline.stream;
        const matching = current && matchesChat(current, data.request_id);
        if (matching && current.appliedSteers?.some(steer => steer.steerId === data.steer_id)) return timeline;
        const seq = data.message_seq || (timeline.messages.at(-1)?.seq ?? 0) + 1;
        // A buffered event can arrive after the authoritative history page.
        const messages = timeline.messages.some(message => message.seq === seq) ? timeline.messages :
          mergeMessages(timeline.messages, [{
            id: seq, role: "user", content: data.content, request_id: data.request_id,
            seq, created_at: data.applied_at,
          }]);
        const stream = matching ? {
          ...current,
          pendingSteers: current.pendingSteers?.filter(steer => steer.steerId !== data.steer_id),
          appliedSteers: [...(current.appliedSteers ?? []), {
            steerId: data.steer_id, messageSeq: seq, responseIndex: current.responses.at(-1)?.response_index ?? 0,
          }],
        } : current;
        return { ...timeline, messages, stream };
      });
    }
    case "chat.usage": {
      if (!state.capabilities?.features.includes(FaceFeature.ChatUsage) || !hasScope(state, "face:sessions:read")) return state;
      const { turn, cumulative, turns, context_window } = event.data;
      const withContext = (usage: FaceUsage) => usage.context_window === undefined && context_window !== undefined
        ? { ...usage, context_window } : usage;
      return timelineUpdate(state, id, timeline => (timeline.usage?.turns ?? 0) > turns ? timeline : {
        ...timeline, usage: { last_turn: withContext(turn), cumulative: withContext(cumulative), turns },
      });
    }
    default: return state;
  }
}

export function matchesChat(stream: ChatStream, id: string): boolean {
  return id === stream.requestId || id === stream.chatId;
}

function mergeDelta(current: string, bytes: number, delta: FaceChatDelta): string | undefined {
  if (delta.offset > bytes) return undefined;
  if (delta.offset === bytes) return delta.delta;

  // A resumed snapshot can already include some or all of this delta.
  let start = 0;
  let prefixBytes = 0;
  for (const char of current) {
    if (prefixBytes >= delta.offset) break;
    prefixBytes += utf8Bytes(char);
    start += char.length;
  }
  if (prefixBytes !== delta.offset) return undefined;
  const overlap = Math.min(current.length - start, delta.delta.length);
  if (!current.startsWith(delta.delta.slice(0, overlap), start)) return undefined;
  return delta.delta.slice(overlap);
}

function applyDelta(state: State, delta: FaceChatDelta): State {
  return timelineUpdate(state, delta.conversation_id, timeline => {
    const stream = timeline.stream;
    if (!stream || !matchesChat(stream, delta.request_id) || stream.status || delta.seq <= stream.lastSeq) return timeline;
    const gap = () => ({ ...timeline, stream: { ...stream, gap: true } });
    const i = delta.response_index - 1;
    if (i > stream.responses.length || delta.seq !== stream.lastSeq + 1) return gap();

    const channel = delta.kind === "thinking" ? "thinking" : "content";
    const prior = stream.responses[i];
    const current = prior?.[channel] ?? "";
    const bytes = utf8Bytes(current);
    const addition = mergeDelta(current, bytes, delta);
    if (addition === undefined) return gap();
    const added = utf8Bytes(addition);
    const thinking = channel === "thinking";
    const total = stream.responses.reduce((n, response) => n + utf8Bytes(response[channel] ?? ""), 0);
    if (total + added > (thinking ? MAX_THINKING_STREAM_BYTES : MAX_CHAT_STREAM_BYTES) ||
      (thinking && bytes + added > MAX_REASONING_BYTES)) return gap();

    const responses = [...stream.responses];
    let thinkingTiming = stream.thinkingTiming;
    function endThinking(index: number) {
      const timing = thinkingTiming?.[index];
      if (timing && timing.endedAt === undefined) {
        thinkingTiming = { ...thinkingTiming, [index]: { ...timing, endedAt: Date.now() } };
      }
    }
    if (i > 0 && responses[i - 1] && !responses[i - 1]!.complete) {
      responses[i - 1] = { ...responses[i - 1]!, complete: true };
      endThinking(i);
    }
    const index = delta.response_index;
    if (thinking && !thinkingTiming?.[index]) {
      thinkingTiming = { ...thinkingTiming, [index]: { startedAt: Date.now() } };
    } else if (!thinking) {
      endThinking(index);
    }
    responses[i] = { response_index: index, content: "", complete: false, ...prior, [channel]: current + addition };
    return { ...timeline, stream: { ...stream, phase: "streaming", responses, lastSeq: delta.seq, thinkingTiming } };
  });
}

function applyRunProgress(state: State, p: FaceRunProgress): State {
  if (state.detailMode !== "transparent" || !hasScope(state, "face:runs:output")) return state;
  const run = state.runs[p.run_id] ?? { conversationId: p.conversation_id, progress: [], gap: false };
  const last = run.progress.at(-1)?.seq ?? 0;
  if (p.seq <= last) return state;
  return { ...state, runs: put(state.runs, p.run_id, {
    ...run, gap: run.gap || p.gap || p.seq !== last + 1 || run.progress.length >= MAX_RUN_PROGRESS,
    progress: [...run.progress, p].slice(-MAX_RUN_PROGRESS),
  }) };
}

function applyToolProgress(state: State, p: FaceChatToolProgress): State {
  if (state.detailMode !== "transparent") return state;
  return timelineUpdate(state, p.conversation_id, timeline => {
    const tools = [...timeline.liveTools];
    const i = lastIndex(tools, t => !t.completed && t.requestId === p.request_id && t.tool === p.tool);
    if (i < 0) return timeline;
    const tool = tools[i]!;
    const last = tool.progress.at(-1)?.seq ?? 0;
    if (p.seq <= last) return timeline;
    tools[i] = {
      ...tool, gap: tool.gap || p.gap || p.seq !== last + 1 || tool.progress.length >= MAX_TOOL_PROGRESS,
      progress: [...tool.progress, p].slice(-MAX_TOOL_PROGRESS),
    };
    return { ...timeline, liveTools: tools };
  });
}

function reportFeed(old: ReportFeed | undefined, page: FaceReportListResult, direction: "older" | "newer" | "initial"): ReportFeed {
  const existing = old?.items ?? [];
  const ordered = direction === "older" ? [...page.reports, ...existing] : [...existing, ...page.reports];
  return {
    items: [...new Map(ordered.map(r => [r.report_id, r])).values()],
    olderCursor: direction === "newer" ? old?.olderCursor : page.older_cursor,
    newerCursor: direction === "older" ? old?.newerCursor : page.newer_cursor ?? old?.newerCursor,
  };
}

export function reduce(state: State, action: Action): State {
  switch (action.type) {
    case "patch": return { ...state, ...action.patch };
    case "capabilities": return applyCapabilities(state, action.capabilities, action.summaryOnly);
    case "timeline": return timelineUpdate(state, action.id, action.update);
    case "snapshot": return applySnapshot(state, action.snapshot);
    case "conversation_settings": {
      if (!hasScope(state, "face:sessions:read")) return state;
      const { id, settings: { project_id, active_workspace_dir, ...settings }, projectUpdated } = action;
      const projects = state.capabilities?.features.includes(FaceFeature.Projects);
      return {
        ...state,
        conversationSettings: put(state.conversationSettings, id, {
          ...settings,
          ...(projects && project_id && { project_id }),
          ...(active_workspace_dir && { active_workspace_dir }),
        }),
        conversations: state.conversations.map(c => c.conversation_id === id ? {
          ...c,
          ...(settings.mode && { mode: settings.mode }),
          ...(projects && (projectUpdated || project_id !== undefined) && { project_id: project_id || undefined }),
        } : c),
      };
    }
    case "event": return applyEvent(state, action.event);
    case "delta": return applyDelta(state, action.delta);
    case "run_progress": return applyRunProgress(state, action.progress);
    case "tool_progress": return applyToolProgress(state, action.progress);
    case "reports": return { ...state, reports: put(state.reports, action.id, reportFeed(state.reports[action.id], action.page, action.direction)) };
    case "artifacts": return updateArtifacts(state, action.entries);
    case "diagnostic": {
      const v = action.value;
      const old = state.diagnostics.find(d => d.type === v.type && d.code === v.code);
      return { ...state, diagnostics: [
        ...state.diagnostics.filter(d => d !== old), { ...v, count: (old?.count ?? 0) + 1 },
      ] };
    }
  }
}
