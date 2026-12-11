import type { ApprovalRequest, ArtifactRef, FaceSDKState } from "@half-pi/face-web-sdk";
import { resultArtifacts } from "../tools/ResultBlocks";
import { classifyToolOutcome } from "../tools/toolOutcome";

export type Timeline = NonNullable<FaceSDKState["timelines"][string]>;
type Message = Timeline["messages"][number];
type Tool = Timeline["toolHistory"][number];
type LiveTool = Timeline["liveTools"][number];
type ChatStream = NonNullable<Timeline["stream"]>;

type Row = { key: string };
type CommittedRow = Row & (
  | { kind: "message"; message: Message; attachments?: readonly ArtifactRef[] }
  | { kind: "tool"; tool: Tool; messageSeq?: number }
);
type LiveToolRow = Row & { kind: "liveTool"; tool: LiveTool };
type LeafRow = CommittedRow | LiveToolRow | Row & (
  | { kind: "prompt"; content: string; requestId?: string; attachments?: readonly ArtifactRef[] }
  | { kind: "response"; response: ChatStream["responses"][number]; timing?: { startedAt?: number; endedAt?: number } }
  | { kind: "approval"; id: string; first: boolean }
  | { kind: "artifact"; artifact: ArtifactRef }
  | { kind: "status" | "failure"; text: string }
);

export type ProcessStep =
  | { key: string; kind: "thinking"; content: string; streaming: boolean; startedAt?: number; endedAt?: number; messageSeq?: number }
  | { key: string; kind: "tool"; tool: Tool; messageSeq?: number }
  | { key: string; kind: "liveTool"; tool: LiveTool }
  | { key: string; kind: "narration"; content: string; messageSeq?: number };

export type ProcessRow = Row & {
  kind: "process";
  steps: readonly ProcessStep[];
  toolCount: number;
  failedToolCount: number;
  rejectedToolCount?: number;
  complete: boolean;
  messageSeqs: readonly number[];
};

export type TimelineRow = LeafRow | ProcessRow;

export interface TimelineGroupingOptions {
  readonly conversationId?: string;
  readonly showArtifacts?: boolean;
  readonly uploadedArtifacts?: readonly ArtifactRef[];
}

export function committedHistory(messages: Timeline["messages"] = [], tools: Timeline["toolHistory"] = []) {
  // Start counting tool ordinals only after the issuing user message and stop at history gaps.
  const toolSeqs = new Map<string, number[]>();
  let lastSeq: number | undefined;
  let chat: string | undefined;
  for (const message of messages) {
    if (lastSeq !== undefined && message.seq !== lastSeq + 1) chat = undefined;
    lastSeq = message.seq;
    if (message.role === "user" && message.request_id !== chat) {
      chat = message.request_id;
      if (chat) {
        // A steer can also appear as a user message in the same Chat.
        if (toolSeqs.has(chat)) chat = undefined;
        else toolSeqs.set(chat, []);
      }
    }
    if (message.role === "tool" && chat && message.request_id === chat) toolSeqs.get(chat)?.push(message.seq);
  }

  const rows: CommittedRow[] = [];
  const messageOffsets = new Map<number, number>();
  let cursor = 0;
  function appendTools(until: number) {
    while (tools[cursor] && Date.parse(tools[cursor]!.created_at) <= until) {
      const tool = tools[cursor++]!;
      rows.push({ kind: "tool", key: JSON.stringify(["tool", tool.request_id, tool.ordinal]), tool,
        messageSeq: toolSeqs.get(tool.request_id)?.[tool.ordinal - 1] });
    }
  }
  for (const message of messages) {
    messageOffsets.set(message.seq, rows.length);
    appendTools(Date.parse(message.created_at));
    if (message.role === "user" || (message.role === "assistant" &&
      (message.aborted || message.content.trim() !== "" || Boolean(message.reasoning_content?.trim())))) {
      rows.push({ kind: "message", key: `message:${message.seq}`, message });
    }
  }
  appendTools(Infinity);
  return { messages, rows, messageOffsets };
}

export function uncommittedToolRows(toolHistory: Timeline["toolHistory"] = [], liveTools: Timeline["liveTools"] = []): LiveToolRow[] {
  const committed = new Map<string, number>();
  for (const tool of toolHistory) {
    const key = JSON.stringify([tool.request_id, tool.tool]);
    committed.set(key, (committed.get(key) ?? 0) + 1);
  }
  return liveTools.flatMap((tool, index) => {
    const key = JSON.stringify([tool.requestId, tool.tool]);
    const remaining = committed.get(key) ?? 0;
    if (remaining > 0) {
      committed.set(key, remaining - 1);
      return [];
    }
    return [{ kind: "liveTool", key: `live:${key}:${index}`, tool }];
  });
}

function buildLeafRows(history: ReturnType<typeof committedHistory>, stream: ChatStream | undefined,
  liveTools: LiveToolRow[], artifacts: ArtifactRef[], approvals: readonly Pick<ApprovalRequest, "approval_id">[],
  failure: string | false | undefined, uploadedArtifacts: readonly ArtifactRef[] = []): LeafRow[] {
  const { messages, messageOffsets } = history;
  const pending = stream?.request;
  const sameRequest = (message: Message) => Boolean(message.request_id &&
    (message.request_id === stream?.requestId || message.request_id === stream?.chatId));
  const initialUserMessage = pending ? messages.find(message => message.role === "user" && sameRequest(message) &&
    !stream.appliedSteers?.some(steer => steer.messageSeq === message.seq) &&
    (stream.historyBase === undefined ? message.content === pending.content : message.seq <= stream.historyBase + 1)) : undefined;
  const initialUserCommitted = Boolean(initialUserMessage);
  const uploadsById = new Map(uploadedArtifacts.map(artifact => [artifact.artifact_id, artifact]));
  const claimedUploads = new Set<string>();
  const streamUploads = (pending?.artifact_ids ?? []).flatMap(artifactId => {
    const ref = uploadsById.get(artifactId);
    if (!ref) return [];
    claimedUploads.add(artifactId);
    return [ref];
  });
  const committedResponses = stream ? messages.filter(message => message.role === "assistant" && sameRequest(message)).length : 0;
  const liveResponses = stream?.responses.filter(response => response.response_index > committedResponses) ?? [];
  const responseRows = (responses: ChatStream["responses"]): LeafRow[] => responses.flatMap(response =>
    response.thinking || response.content
      ? [{ kind: "response" as const, key: `response:${stream?.requestId}:${response.response_index}`,
        response, timing: stream?.thinkingTiming?.[response.response_index] }]
      : []);

  const insertedRows = new Map<number, LeafRow[]>();
  function insertAt(offset: number, rows: LeafRow[]) {
    const current = insertedRows.get(offset);
    if (current) current.push(...rows);
    else insertedRows.set(offset, rows);
  }

  const end = history.rows.length;
  if (pending && !initialUserCommitted) {
    const firstTurnMessage = messages.find(sameRequest);
    insertAt((firstTurnMessage && messageOffsets.get(firstTurnMessage.seq)) ?? end,
      [{
        kind: "prompt", key: `prompt:${stream?.requestId}`, content: pending.content, requestId: stream?.requestId,
        ...(streamUploads.length ? { attachments: streamUploads } : {}),
      }]);
  }
  let responseCursor = 0;
  const steers = stream?.appliedSteers ?? [];
  for (const [index, steer] of steers.entries()) {
    const start = responseCursor;
    while (liveResponses[responseCursor] && liveResponses[responseCursor]!.response_index <= steer.responseIndex) {
      responseCursor++;
    }
    insertAt(messageOffsets.get(steer.messageSeq) ?? end, [
      ...responseRows(liveResponses.slice(start, responseCursor)), ...(index === 0 ? liveTools : []),
    ]);
  }
  const rows: LeafRow[] = insertedRows.size ? [] : history.rows.slice();
  if (insertedRows.size) {
    history.rows.forEach((row, index) => {
      const inserted = insertedRows.get(index);
      if (inserted) rows.push(...inserted);
      rows.push(row);
    });
    rows.push(...(insertedRows.get(end) ?? []));
  }
  if (uploadedArtifacts.length > 0) {
    const remaining = uploadedArtifacts
      .filter(artifact => !claimedUploads.has(artifact.artifact_id))
      .sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at));
    let uploadCursor = 0;
    for (let index = 0; index < rows.length; index++) {
      const row = rows[index]!;
      if (row.kind !== "message" || row.message.role !== "user") continue;
      const direct = initialUserMessage?.seq === row.message.seq ? streamUploads : [];
      const matched: ArtifactRef[] = [...direct];
      const msgTime = Date.parse(row.message.created_at);
      while (remaining[uploadCursor] && Date.parse(remaining[uploadCursor]!.created_at) <= msgTime) {
        matched.push(remaining[uploadCursor++]!);
      }
      if (matched.length > 0) {
        rows[index] = { ...row, attachments: matched };
      }
    }
  }
  if (!steers.length) rows.push(...liveTools);
  rows.push(...responseRows(liveResponses.slice(responseCursor)));
  for (const artifact of artifacts) rows.push({ kind: "artifact", key: `artifact:${artifact.artifact_id}`, artifact });
  if (stream && !committedResponses && !liveResponses.some(response => response.thinking || response.content)) {
    rows.push({ kind: "status", key: "waiting", text: "正在等待回复…" });
  }
  if (stream?.gap) rows.push({ kind: "status", key: "gap", text: "正在补齐回复片段…" });
  for (const [index, approval] of approvals.entries()) {
    rows.push({ kind: "approval", key: `approval:${approval.approval_id}`, id: approval.approval_id, first: index === 0 });
  }
  if (failure) rows.push({ kind: "failure", key: "failure", text: failure });
  return rows;
}

type TurnBodyRow = Extract<LeafRow, { kind: "message" | "tool" | "liveTool" | "response" }>;

function isUserLeaf(row: LeafRow): row is Extract<LeafRow, { kind: "prompt" }> | (Extract<LeafRow, { kind: "message" }> & { message: Message & { role: "user" } }) {
  return row.kind === "prompt" || (row.kind === "message" && row.message.role === "user");
}

function userTurnIdentity(row: LeafRow): { anchorKey: string; requestId?: string } {
  if (row.kind === "prompt") return { anchorKey: row.key, requestId: row.requestId };
  if (row.kind === "message") return { anchorKey: row.key, requestId: row.message.request_id };
  return { anchorKey: row.key };
}

export function timelineRows(
  history: ReturnType<typeof committedHistory>, stream: ChatStream | undefined,
  liveTools: LiveToolRow[], artifacts: ArtifactRef[], approvals: readonly Pick<ApprovalRequest, "approval_id">[],
  failure: string | false | undefined, options: TimelineGroupingOptions = {},
): TimelineRow[] {
  const leafRows = buildLeafRows(history, stream, liveTools, artifacts, approvals, failure, options.uploadedArtifacts);
  const { conversationId, showArtifacts = Boolean(conversationId) } = options;
  const output: TimelineRow[] = [];
  const requestOrdinals = new Map<string, number>();
  let segment: LeafRow[] = [];
  let currentAnchor: { anchorKey: string; requestId?: string } | undefined;

  function flushSegment(isFinalSegment: boolean) {
    if (!segment.length) return;
    const isActiveTurn = Boolean(stream) && isFinalSegment;
    const turnItems: TurnBodyRow[] = [];
    const standaloneArtifacts: Extract<LeafRow, { kind: "artifact" }>[] = [];
    const outsideTail: Extract<LeafRow, { kind: "approval" | "status" | "failure" }>[] = [];

    for (const item of segment) {
      if (item.kind === "tool" || item.kind === "liveTool" || item.kind === "response" || item.kind === "message") {
        turnItems.push(item);
      } else if (item.kind === "artifact") {
        standaloneArtifacts.push(item);
      } else if (item.kind === "approval" || item.kind === "status" || item.kind === "failure") {
        outsideTail.push(item);
      }
    }

    const toolCount = turnItems.filter(item => item.kind === "tool" || item.kind === "liveTool").length;
    // Plain Q&A (zero tools and at most one assistant reply, optionally with its single thinking block) stays unwrapped.
    if (toolCount === 0 && turnItems.length <= 1) {
      output.push(...turnItems, ...standaloneArtifacts, ...outsideTail);
      segment = [];
      return;
    }

    const hasRunningTool = turnItems.some(item =>
      (item.kind === "tool" && !item.tool.complete) || (item.kind === "liveTool" && !item.tool.completed));
    // A stopped tool batch stores its assistant message before the paired tool results.
    const last = turnItems.find(item => item.kind === "message" && item.message.aborted) ?? turnItems.at(-1);
    let preFinalItems = turnItems;
    let finalThinkingStep: ProcessStep | undefined;
    let finalReplyRow: TurnBodyRow | undefined;

    if (last?.kind === "message" && last.message.role === "assistant" &&
      (last.message.aborted || (!hasRunningTool && last.message.content.trim() !== ""))) {
      preFinalItems = turnItems.filter(item => item !== last);
      if (last.message.reasoning_content?.trim()) {
        finalThinkingStep = {
          key: `${last.key}:thinking`, kind: "thinking",
          content: last.message.reasoning_content, streaming: false, messageSeq: last.message.seq,
        };
      }
      finalReplyRow = last.message.reasoning_content
        ? { kind: "message", key: last.key, message: { ...last.message, reasoning_content: undefined } }
        : last;
    } else if (!hasRunningTool && last?.kind === "response" && last.response.content.trim() !== "") {
      preFinalItems = turnItems.slice(0, -1);
      if (last.response.thinking) {
        finalThinkingStep = {
          key: `${last.key}:thinking`, kind: "thinking",
          content: last.response.thinking, streaming: false,
          startedAt: last.timing?.startedAt, endedAt: last.timing?.endedAt,
        };
      }
      finalReplyRow = last.response.thinking
        ? { kind: "response", key: last.key, response: { ...last.response, thinking: undefined } }
        : last;
    }

    const steps: ProcessStep[] = [];
    const messageSeqs: number[] = [];
    const seenArtifacts = new Set<string>();
    const surfacedArtifacts: ArtifactRef[] = [];
    let failedToolCount = 0;
    let rejectedToolCount = 0;
    let inferredRequestId = currentAnchor?.requestId;

    function recordArtifact(ref: ArtifactRef) {
      if (seenArtifacts.has(ref.artifact_id)) return;
      seenArtifacts.add(ref.artifact_id);
      surfacedArtifacts.push(ref);
    }

    for (const item of preFinalItems) {
      switch (item.kind) {
        case "tool": {
          inferredRequestId ??= item.tool.request_id;
          if (item.messageSeq !== undefined) messageSeqs.push(item.messageSeq);
          const outcome = classifyToolOutcome({
            complete: item.tool.complete,
            success: item.tool.success,
            errorCategory: item.tool.error_category,
            result: item.tool.result,
          });
          if (outcome === "rejected") rejectedToolCount += 1;
          else if (outcome === "failed") failedToolCount += 1;
          if (showArtifacts && conversationId) {
            for (const ref of resultArtifacts(item.tool.result?.blocks, conversationId)) recordArtifact(ref);
          }
          steps.push({ key: item.key, kind: "tool", tool: item.tool, messageSeq: item.messageSeq });
          break;
        }
        case "liveTool": {
          inferredRequestId ??= item.tool.requestId;
          const outcome = classifyToolOutcome({
            complete: Boolean(item.tool.completed),
            success: item.tool.completed?.success,
            errorCategory: item.tool.completed?.error_category,
            result: item.tool.completed?.result,
          });
          if (outcome === "rejected") rejectedToolCount += 1;
          else if (outcome === "failed") failedToolCount += 1;
          if (showArtifacts && conversationId) {
            for (const ref of resultArtifacts(item.tool.completed?.result?.blocks, conversationId)) recordArtifact(ref);
          }
          steps.push({ key: item.key, kind: "liveTool", tool: item.tool });
          break;
        }
        case "message":
          inferredRequestId ??= item.message.request_id;
          messageSeqs.push(item.message.seq);
          if (item.message.reasoning_content?.trim()) {
            steps.push({
              key: `${item.key}:thinking`, kind: "thinking",
              content: item.message.reasoning_content, streaming: false, messageSeq: item.message.seq,
            });
          }
          if (item.message.content.trim()) {
            steps.push({ key: item.key, kind: "narration", content: item.message.content, messageSeq: item.message.seq });
          }
          break;
        case "response":
          inferredRequestId ??= stream?.requestId;
          if (item.response.thinking) {
            steps.push({
              key: `${item.key}:thinking`, kind: "thinking", content: item.response.thinking,
              streaming: !item.response.content && !item.response.complete,
              startedAt: item.timing?.startedAt, endedAt: item.timing?.endedAt,
            });
          }
          if (item.response.content.trim()) {
            steps.push({ key: item.key, kind: "narration", content: item.response.content });
          }
          break;
      }
    }
    if (finalThinkingStep) steps.push(finalThinkingStep);
    for (const row of standaloneArtifacts) recordArtifact(row.artifact);

    if (steps.length > 0) {
      let processKey: string;
      if (inferredRequestId) {
        const ordinal = requestOrdinals.get(inferredRequestId) ?? 0;
        requestOrdinals.set(inferredRequestId, ordinal + 1);
        processKey = `process:req:${inferredRequestId}:${ordinal}`;
      } else if (currentAnchor) {
        processKey = `process:${currentAnchor.anchorKey}`;
      } else {
        processKey = `process:${steps[0]!.key}`;
      }
      const complete = finalReplyRow !== undefined && !isActiveTurn;
      output.push({
        kind: "process", key: processKey, steps, toolCount, failedToolCount, rejectedToolCount, complete,
        messageSeqs: [...new Set(messageSeqs)],
      });
    } else if (standaloneArtifacts.length === 0 && finalReplyRow) {
      output.push(finalReplyRow, ...outsideTail);
      segment = [];
      return;
    }

    for (const artifact of surfacedArtifacts) {
      output.push({ kind: "artifact", key: `artifact:${artifact.artifact_id}`, artifact });
    }
    if (finalReplyRow) output.push(finalReplyRow);
    output.push(...outsideTail);
    segment = [];
  }

  for (const row of leafRows) {
    if (isUserLeaf(row)) {
      flushSegment(false);
      output.push(row);
      currentAnchor = userTurnIdentity(row);
    } else {
      segment.push(row);
    }
  }
  flushSegment(true);
  return output;
}
