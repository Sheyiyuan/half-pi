import type { ApprovalRequest, ArtifactRef, FaceSDKState } from "@half-pi/face-web-sdk";

export type Timeline = NonNullable<FaceSDKState["timelines"][string]>;
type Message = Timeline["messages"][number];
type Tool = Timeline["toolHistory"][number];
type LiveTool = Timeline["liveTools"][number];
type ChatStream = NonNullable<Timeline["stream"]>;

type Row = { key: string };
type CommittedRow = Row & (
  | { kind: "message"; message: Message }
  | { kind: "tool"; tool: Tool; messageSeq?: number }
);
type LiveToolRow = Row & { kind: "liveTool"; tool: LiveTool };
export type TimelineRow = CommittedRow | LiveToolRow | Row & (
  | { kind: "prompt"; content: string }
  | { kind: "response"; response: ChatStream["responses"][number]; timing?: { startedAt?: number; endedAt?: number } }
  | { kind: "approval"; id: string; first: boolean }
  | { kind: "artifact"; artifact: ArtifactRef }
  | { kind: "status" | "failure"; text: string }
);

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
    if (message.role === "user" || (message.role === "assistant" && (message.content.trim() !== "" || Boolean(message.reasoning_content?.trim())))) {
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

export function timelineRows(history: ReturnType<typeof committedHistory>, stream: ChatStream | undefined,
  liveTools: LiveToolRow[], artifacts: ArtifactRef[], approvals: readonly Pick<ApprovalRequest, "approval_id">[],
  failure: string | false | undefined): TimelineRow[] {
  const { messages, messageOffsets } = history;
  const pending = stream?.request;
  const sameRequest = (message: Message) => Boolean(message.request_id &&
    (message.request_id === stream?.requestId || message.request_id === stream?.chatId));
  const initialUserCommitted = pending && messages.some(message => message.role === "user" && sameRequest(message) &&
    !stream.appliedSteers?.some(steer => steer.messageSeq === message.seq) &&
    (stream.historyBase === undefined ? message.content === pending.content : message.seq <= stream.historyBase + 1));
  const committedResponses = stream ? messages.filter(message => message.role === "assistant" && sameRequest(message)).length : 0;
  const liveResponses = stream?.responses.filter(response => response.response_index > committedResponses) ?? [];
  const responseRows = (responses: ChatStream["responses"]) => responses.flatMap(response =>
    response.thinking || response.content
      ? [{ kind: "response" as const, key: `response:${stream?.requestId}:${response.response_index}`,
        response, timing: stream?.thinkingTiming?.[response.response_index] }]
      : []);

  const insertedRows = new Map<number, TimelineRow[]>();
  function insertAt(offset: number, rows: TimelineRow[]) {
    const current = insertedRows.get(offset);
    if (current) current.push(...rows);
    else insertedRows.set(offset, rows);
  }

  const end = history.rows.length;
  if (pending && !initialUserCommitted) {
    const firstTurnMessage = messages.find(sameRequest);
    insertAt((firstTurnMessage && messageOffsets.get(firstTurnMessage.seq)) ?? end,
      [{ kind: "prompt", key: `prompt:${stream?.requestId}`, content: pending.content }]);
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
  const rows: TimelineRow[] = insertedRows.size ? [] : history.rows.slice();
  if (insertedRows.size) {
    history.rows.forEach((row, index) => {
      const inserted = insertedRows.get(index);
      if (inserted) rows.push(...inserted);
      rows.push(row);
    });
    rows.push(...(insertedRows.get(end) ?? []));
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
