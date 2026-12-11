import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ArtifactCard, UserAttachmentCard } from "@/components/agent/ArtifactCard";
import { cn } from "@/lib/utils";
import { FaceFeature, type Draft, type FaceSDKState } from "@half-pi/face-web-sdk";
import { ArrowDown, CircleAlert } from "lucide-react";
import { memo, useCallback, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { Virtuoso, type Components, type ListRange, type VirtuosoHandle } from "react-virtuoso";
import { ThinkingBlock } from "./ThinkingBlock";
import { TurnProcessBlock } from "./TurnProcessBlock";
import { UserMessageRail, type UserMessageJump } from "./UserMessageRail";
import { committedHistory, timelineRows, uncommittedToolRows, type Timeline, type TimelineRow } from "./timelineRows";
import { BrandLogo } from "../../components/BrandLogo";
import { SafeMarkdown } from "../../components/SafeMarkdown";
import { can, displayText, errorCode, errorMessage, pendingApprovals, ready, supports } from "../../sdk/presentation";
import { useSDK } from "../../sdk/SDKProvider";
import { ApprovalCard } from "../approvals/ApprovalCard";
import { resultArtifacts } from "../tools/ResultBlocks";
import { ToolCallCard } from "../tools/ToolCallCard";
import { ToolOutputCatalog } from "../tools/ToolOutputCatalog";

type Anchor = NonNullable<Draft["scrollAnchor"]>;
type Message = Timeline["messages"][number];
type PageKind = "messages" | "tools";
type History = ReturnType<typeof committedHistory>;
type PagingAnchor = {
  key: string; offset: number; index: number; firstIndex: number; history: History;
  kind: PageKind; cursor: number | string | undefined;
};

const chatStatus = { succeeded: "回复已完成", cancelled: "回复已停止", failed: "回复失败", timed_out: "回复超时" };
const initialFirstIndex = 1_000_000_000;
const topThreshold = 4;
const bottomThreshold = 48;
const userArticleClass = "user-message group ms-auto flex w-fit max-w-[min(85%,600px)] min-w-0 flex-col items-end gap-1";
const userBubbleClass = "min-w-0 max-w-full rounded-2xl rounded-ee-xs border border-hp-accent/20 bg-hp-accent-soft px-3.5 py-2.5 text-start text-foreground shadow-xs";

function isUserRow(row?: TimelineRow): boolean {
  return Boolean(row && (row.kind === "prompt" || (row.kind === "message" && row.message.role === "user")));
}

function isToolRow(row?: TimelineRow): boolean {
  return Boolean(row && (row.kind === "tool" || row.kind === "liveTool"));
}

function rowSpacing(row: TimelineRow, prev: TimelineRow | undefined, next: TimelineRow | undefined): string {
  const user = isUserRow(row);
  const top = !prev ? "pt-3" : user && !isUserRow(prev) ? "pt-5" : "";
  const bottom = user
    ? (isUserRow(next) ? "pb-2" : "pb-4")
    : row.kind === "process"
      ? (next && !isUserRow(next) ? "pb-2.5" : "pb-3")
      : isToolRow(row)
        ? (isToolRow(next) ? "pb-1.5" : "pb-3")
        : isToolRow(next) ? "pb-2.5" : "pb-3";
  return cn("chat-width", top, bottom);
}

function firstVisible(element: HTMLDivElement, selector: string) {
  const top = element.getBoundingClientRect().top;
  return Array.from(element.querySelectorAll<HTMLElement>(selector))
    .find(node => node.getBoundingClientRect().bottom > top);
}

function readAnchor(element: HTMLDivElement): Anchor | undefined {
  const message = firstVisible(element, "[data-message-seq]");
  if (message) return { messageSeq: Number(message.dataset.messageSeq),
    offset: message.getBoundingClientRect().top - element.getBoundingClientRect().top };
}

function restoreAnchor(element: HTMLDivElement, anchor: Anchor) {
  const message = element.querySelector(`[data-message-seq="${anchor.messageSeq}"]`);
  if (message) element.scrollTop += message.getBoundingClientRect().top - element.getBoundingClientRect().top - anchor.offset;
}

function messageKey(seq: number) { return `message:${seq}`; }
function itemKey(_index: number, row: TimelineRow) { return row.key; }
function followBottom() { return "auto" as const; }

interface TimelineContext {
  header: ReactNode;
  empty: ReactNode;
}

const listComponents: Components<TimelineRow, TimelineContext> = {
  Header: ({ context }) => <div className="chat-width grid grid-cols-[minmax(0,1fr)] gap-2 pt-4 has-[button]:pb-2 max-md:pt-3">
    {context.header}
  </div>,
  Footer: () => <div className="h-4" aria-hidden="true" />,
  EmptyPlaceholder: ({ context }) => <div className="chat-width absolute inset-0 grid place-items-center pointer-events-none">
    <div className="pointer-events-auto">{context.empty}</div>
  </div>,
};

interface ToolRowsProps {
  conversationId: string;
  mobile: boolean;
  scrollContainer: RefObject<HTMLDivElement | null>;
  onRun?: (runId: string) => void;
  onDetailChange: (open: boolean) => void;
}

export function MessageTimeline({ state, onError, mobile = false, onRun, pendingAttachmentIds }: {
  state: FaceSDKState;
  onError: (code: string) => void;
  mobile?: boolean;
  onRun?: (runId: string) => void;
  pendingAttachmentIds?: ReadonlySet<string>;
}) {
  return <ConversationTimeline key={state.selection.id} state={state} onError={onError} mobile={mobile} onRun={onRun}
    pendingAttachmentIds={pendingAttachmentIds} />;
}

function ConversationTimeline({ state, onError, mobile, onRun, pendingAttachmentIds }: {
  state: FaceSDKState;
  onError: (code: string) => void;
  mobile: boolean;
  onRun?: (runId: string) => void;
  pendingAttachmentIds?: ReadonlySet<string>;
}) {
  const sdk = useSDK();
  const { id, isDraftNew } = state.selection;
  const canRead = can(state, "face:sessions:read");
  const timeline = canRead ? state.timelines[id] : undefined;
  const toolHistory = timeline?.toolHistory;
  const liveToolHistory = timeline?.liveTools;
  const messages = timeline?.messages;
  const history = useMemo(() => committedHistory(messages, toolHistory), [messages, toolHistory]);
  const liveTools = useMemo(() => uncommittedToolRows(toolHistory, liveToolHistory), [toolHistory, liveToolHistory]);
  const showArtifacts = !isDraftNew && canRead && supports(state, FaceFeature.Artifacts);
  const attachedArtifacts = useMemo(() => {
    const ids = new Set<string>();
    if (!showArtifacts) return ids;
    for (const tool of toolHistory ?? []) {
      for (const artifact of resultArtifacts(tool.result?.blocks, id)) ids.add(artifact.artifact_id);
    }
    for (const { tool } of liveTools) {
      for (const artifact of resultArtifacts(tool.completed?.result?.blocks, id)) ids.add(artifact.artifact_id);
    }
    return ids;
  }, [id, liveTools, showArtifacts, toolHistory]);
  const announcedArtifacts = useMemo(() => showArtifacts ? Object.values(state.artifacts).flatMap(view =>
    view?.conversationId === id && view.announced && view.artifact?.direction === "hand_to_face" &&
      !attachedArtifacts.has(view.artifact.artifact_id)
      ? [view.artifact] : []) : [], [attachedArtifacts, id, showArtifacts, state.artifacts]);
  const uploadedArtifacts = useMemo(() => showArtifacts ? Object.values(state.artifacts).flatMap(view =>
    view?.conversationId === id && view.status !== "deleted" && view.artifact?.direction === "face_to_hand" &&
      !pendingAttachmentIds?.has(view.artifact.artifact_id)
      ? [view.artifact] : []) : [], [id, pendingAttachmentIds, showArtifacts, state.artifacts]);
  const stream = timeline?.stream;
  const approvals = useMemo(() => isDraftNew || !canRead ? [] : pendingApprovals(state, id), [state, id, isDraftNew, canRead]);
  const status = stream?.cancelling ? "停止确认中…" : stream ? "助手正在回复" :
    timeline?.lastChatStatus ? chatStatus[timeline.lastChatStatus] : "";
  const failure = !isDraftNew && !stream && (timeline?.lastChatStatus === "failed" || timeline?.lastChatStatus === "timed_out");
  const reason = timeline?.lastChatFailure;
  const failureMessage = failure && (displayText(reason?.message ?? "").trim() ||
    errorMessage(reason?.code ?? (timeline?.lastChatStatus === "timed_out" ? "timeout" : "internal_error")));
  const rows = useMemo(() => timelineRows(history, stream, liveTools, announcedArtifacts, approvals, failureMessage, {
    conversationId: id, showArtifacts, uploadedArtifacts,
  }), [history, stream, liveTools, announcedArtifacts, approvals, failureMessage, id, showArtifacts, uploadedArtifacts]);
  const rowIndexes = useMemo(() => new Map(rows.map((row, index) => [row.key, index])), [rows]);
  const [indexedRows, setIndexedRows] = useState({ rows, history, firstIndex: initialFirstIndex });
  const firstIndex = indexedRows.firstIndex;
  if (indexedRows.history !== history) {
    const oldFirst = indexedRows.rows[0]?.key;
    const prefixSize = oldFirst ? Math.max(0, rows.findIndex(row => row.key === oldFirst)) : 0;
    // This adjustment is published together with data so Virtuoso keeps its measurements on a prepend.
    setIndexedRows({ rows, history, firstIndex: firstIndex - prefixSize });
  } else if (indexedRows.rows !== rows) {
    setIndexedRows({ rows, history, firstIndex });
  }

  const saved = useRef(state.drafts[id]?.scrollAnchor).current;
  const savedIndex = saved && (rowIndexes.get(messageKey(saved.messageSeq)) ??
    rows.findIndex(row => (row.kind === "tool" && row.messageSeq === saved.messageSeq) ||
      (row.kind === "process" && row.messageSeqs.includes(saved.messageSeq))));
  const anchorIndex = savedIndex !== undefined && savedIndex >= 0 ? savedIndex : undefined;
  const pendingAnchor = useRef(anchorIndex === undefined ? saved : undefined);
  const remembered = useRef(saved);
  const pane = useRef<HTMLDivElement>(null);
  const virtuosoRef = useRef<VirtuosoHandle>(null);
  const pinned = useRef(!saved);
  const detailAnchor = useRef<Anchor>(undefined);
  const paginationAnchor = useRef<PagingAnchor>(undefined);
  const followFrame = useRef<number>(undefined);
  const reachedTop = useRef(false);
  const paging = useRef<PageKind>(undefined);
  const [pageKind, setPageKind] = useState<PageKind>();
  const [following, setFollowing] = useState(!saved);
  const [detailOpen, setDetailOpen] = useState(false);
  const [range, setRange] = useState<ListRange>();
  const loading = pageKind === "messages";
  const loadingTools = pageKind === "tools";
  const available = ready(state);
  const more = Boolean(timeline?.messageBefore && supports(state, FaceFeature.MessagePaging));
  const moreTools = Boolean(timeline?.toolCursor && supports(state, FaceFeature.HistoryPaging));
  const canReadOutputs = !isDraftNew && canRead && state.detailMode === "transparent" &&
    can(state, "face:runs:output") && supports(state, FaceFeature.ToolOutput);
  const focusedApprovals = useRef(new Set<string>());

  const detailChanged = useCallback((open: boolean) => {
    if (!mobile) return;
    const element = pane.current;
    if (open) {
      if (followFrame.current !== undefined) {
        cancelAnimationFrame(followFrame.current);
        followFrame.current = undefined;
      }
      if (element) detailAnchor.current = readAnchor(element);
    }
    if (!open && element && detailAnchor.current) {
      restoreAnchor(element, detailAnchor.current);
      detailAnchor.current = undefined;
    }
    setDetailOpen(open);
  }, [mobile]);

  const toolProps = useMemo<ToolRowsProps>(() => ({ conversationId: id, mobile, scrollContainer: pane, onRun,
    onDetailChange: detailChanged }), [id, mobile, onRun, detailChanged]);
  const renderItem = useCallback((index: number, row: TimelineRow) => {
    const offset = index - firstIndex;
    const prev = rows[offset - 1];
    const next = rows[offset + 1];
    return <TimelineItem row={row} spacing={rowSpacing(row, prev, next)}
      connectTool={isToolRow(row) && isToolRow(next)}
      toolProps={toolProps} focusedApprovals={focusedApprovals.current} />;
  }, [firstIndex, rows, toolProps]);

  useLayoutEffect(() => {
    if (pendingAnchor.current && anchorIndex !== undefined) {
      virtuosoRef.current?.scrollToIndex({ index: anchorIndex, align: "start", offset: -pendingAnchor.current.offset });
      pendingAnchor.current = undefined;
    }
    const page = paginationAnchor.current;
    if (!page || page.history === history ||
      page.cursor === (page.kind === "messages" ? timeline?.messageBefore : timeline?.toolCursor)) return;
    paginationAnchor.current = undefined;
    const nextIndex = rowIndexes.get(page.key);
    // A tool page can also fill an interior gap in chronological order. Compensate for
    // those insertions with the measured viewport anchor; Virtuoso handles the leading rows.
    if (nextIndex !== undefined && nextIndex + firstIndex !== page.index + page.firstIndex) {
      virtuosoRef.current?.scrollToIndex({ index: nextIndex, align: "start", offset: -page.offset });
    }
  });

  useLayoutEffect(() => () => {
    if (followFrame.current !== undefined) {
      cancelAnimationFrame(followFrame.current);
      followFrame.current = undefined;
    }
    if (!isDraftNew && can(sdk.getState(), "face:sessions:read") && sdk.getState().timelines[id]) {
      sdk.chat.saveScrollAnchor(remembered.current, id);
    }
  }, [id, isDraftNew, sdk]);

  const setScroller = useCallback((element: HTMLElement | Window | null) => {
    pane.current = element instanceof HTMLDivElement ? element : null;
  }, []);
  const followHeight = useCallback(() => {
    // Streaming text and expanded rows can grow without the item count changing.
    if (!pinned.current || detailOpen || followFrame.current !== undefined) return;
    followFrame.current = requestAnimationFrame(() => {
      followFrame.current = undefined;
      const element = pane.current;
      if (pinned.current && element && (element.clientHeight === 0 ||
        element.scrollTop + element.clientHeight < element.scrollHeight)) {
        virtuosoRef.current?.scrollToIndex({ index: "LAST", align: "end" });
      }
    });
  }, [detailOpen]);

  function scrolled(element: HTMLDivElement) {
    if (detailOpen) return;
    if (element.scrollTop > topThreshold) reachedTop.current = false;
    const next = element.scrollHeight - element.scrollTop - element.clientHeight < bottomThreshold;
    pinned.current = next;
    remembered.current = next ? undefined : readAnchor(element) ?? remembered.current;
    if (paging.current) capturePagingAnchor(paging.current);
    setFollowing(next);
  }

  function capturePagingAnchor(kind: PageKind) {
    paginationAnchor.current = undefined;
    const element = pane.current;
    if (!element || pinned.current) return;
    const row = firstVisible(element, "[data-timeline-row]");
    const key = row?.dataset.timelineRow;
    const index = key === undefined ? undefined : rowIndexes.get(key);
    if (row && key && index !== undefined) {
      paginationAnchor.current = { key, index, firstIndex, history, kind,
        cursor: kind === "messages" ? timeline?.messageBefore : timeline?.toolCursor,
        offset: row.getBoundingClientRect().top - element.getBoundingClientRect().top };
    }
  }

  async function loadEarlier(kind: PageKind) {
    if (!available || loading || loadingTools || paging.current) return;
    capturePagingAnchor(kind);
    paging.current = kind;
    setPageKind(kind);
    try {
      if (kind === "messages") {
        const page = await sdk.conversations.loadOlderMessages(id);
        if (!page?.messages.length) paginationAnchor.current = undefined;
      } else {
        const page = await sdk.conversations.loadOlderToolHistory(id);
        if (!page?.tool_history.length) paginationAnchor.current = undefined;
      }
    } catch (error) {
      paginationAnchor.current = undefined;
      onError(errorCode(error));
    } finally {
      paging.current = undefined;
      setPageKind(undefined);
    }
  }

  function loadAtTop() {
    const element = pane.current;
    if (!element || detailOpen || pinned.current || element.scrollTop > topThreshold ||
      element.scrollHeight <= element.clientHeight || reachedTop.current || !available || loading || loadingTools || paging.current) return;
    const kind = more ? "messages" : moreTools ? "tools" : undefined;
    if (!kind) return;
    reachedTop.current = true;
    void loadEarlier(kind);
  }

  const jump = useCallback((index: number) => {
    pinned.current = false;
    setFollowing(false);
    virtuosoRef.current?.scrollToIndex({ index, align: "start", behavior: "smooth" });
  }, []);
  const jumps = useMemo<UserMessageJump[]>(() => {
    if (mobile) return [];
    const items: UserMessageJump[] = [];
    for (let i = 0; i < rows.length; i++) {
      const row = rows[i]!;
      if (row.kind !== "message" || row.message.role !== "user") continue;
      const { seq, content } = row.message;
      const preview = displayText(content.slice(0, 512)).replace(/\s+/g, " ").trim();
      let replyRaw = "";
      for (let j = i + 1; j < rows.length; j++) {
        const next = rows[j]!;
        if (next.kind === "message" && next.message.role === "user") break;
        if (next.kind === "message" && next.message.role === "assistant" && next.message.content.trim()) {
          replyRaw = next.message.content;
        } else if (next.kind === "response" && next.response.content.trim()) {
          replyRaw = next.response.content;
        }
      }
      const replyClean = replyRaw ? displayText(replyRaw.slice(0, 512)).replace(/\s+/g, " ").trim() : "";
      items.push({
        index: i,
        seq,
        preview: preview.length > 80 ? `${preview.slice(0, 79)}…` : preview,
        replyPreview: replyClean ? (replyClean.length > 140 ? `${replyClean.slice(0, 139)}…` : replyClean) : undefined,
      });
    }
    return items;
  }, [mobile, rows]);
  const start = range ? range.startIndex - firstIndex : anchorIndex ?? rows.length - 1;
  const end = range ? range.endIndex - firstIndex : start;
  const visibleJump = jumps.findIndex(item => item.index >= start);
  const activeJump = visibleJump === -1 ? jumps.at(-1) :
    jumps[visibleJump]!.index <= end ? jumps[visibleJump] : jumps[visibleJump - 1];

  const header = <>
    {(more || moreTools) && <div className="flex flex-wrap items-center justify-center gap-1.5">
      {more && <Button variant="quiet" size="sm" className="min-h-6 rounded-full px-2.5 py-0.5 text-xs text-hp-text-muted hover:not-disabled:text-hp-text-secondary"
        onClick={() => void loadEarlier("messages")}
        disabled={loading || loadingTools || !available}>{loading ? "正在加载…" : "加载更早消息"}</Button>}
      {moreTools && <Button variant="quiet" size="sm" className="min-h-6 rounded-full px-2.5 py-0.5 text-xs text-hp-text-muted hover:not-disabled:text-hp-text-secondary"
        onClick={() => void loadEarlier("tools")}
        disabled={loading || loadingTools || !available}>{loadingTools ? "正在加载…" : "加载更早工具记录"}</Button>}
    </div>}
    {canReadOutputs && <ToolOutputCatalog conversationId={id} mobile={mobile}
      onOpenChange={detailChanged} scrollContainer={pane} />}
  </>;
  const empty = isDraftNew && !stream ? <div className="timeline-empty">
    <div className="mb-1 flex size-12 items-center justify-center rounded-2xl border border-hp-border-subtle bg-card shadow-xs" aria-hidden="true">
      <BrandLogo size={26} />
    </div>
    <h2>新对话</h2>
    {can(state, "face:chat") && can(state, "face:sessions:write") &&
      <p>发送第一条消息后，此对话将出现在最近对话中。</p>}
  </div> : !timeline && canRead ? <p className="timeline-empty">正在等待对话同步…</p> : null;

  return <div className="relative min-h-0 min-w-0 flex-1">
    <UserMessageRail messages={jumps} active={activeJump?.seq} onJump={jump} />
    <Virtuoso ref={virtuosoRef} scrollerRef={setScroller} data={rows} computeItemKey={itemKey} itemContent={renderItem}
      firstItemIndex={firstIndex} followOutput={following && !detailOpen ? followBottom : false}
      startReached={loadAtTop} atTopThreshold={topThreshold}
      atTopStateChange={atTop => { if (atTop) queueMicrotask(loadAtTop); }}
      rangeChanged={setRange} totalListHeightChanged={followHeight}
      initialTopMostItemIndex={saved && anchorIndex !== undefined
        ? { index: anchorIndex, align: "start", offset: -saved.offset } : undefined}
      components={listComponents} context={{ header, empty }}
      className="h-full overscroll-contain [overflow-anchor:none] [scrollbar-width:thin]"
      role="region" aria-label="消息历史" data-scroll-anchor onScroll={event => scrolled(event.currentTarget)} />
    <span className="sr-only" aria-live="polite" aria-atomic="true">{failure ? "" : status}</span>
    {!following && <Button variant="default" size="sm"
      className="absolute start-1/2 bottom-3 z-10 -translate-x-1/2 rounded-full border-border bg-popover px-3.5 text-xs shadow-md hover:not-disabled:bg-hp-surface-hover"
      onClick={() => {
        pinned.current = true;
        remembered.current = undefined;
        setFollowing(true);
        virtuosoRef.current?.scrollToIndex({ index: "LAST", align: "end" });
      }}>返回最新<ArrowDown size={14} /></Button>}
  </div>;
}

const TimelineItem = memo(function TimelineItem({ row, spacing, connectTool, toolProps, focusedApprovals }: {
  row: TimelineRow; spacing: string; connectTool: boolean; toolProps: ToolRowsProps; focusedApprovals: Set<string>;
}) {
  return <div className={spacing} data-timeline-row={row.key}>{renderRow(row, connectTool, toolProps, focusedApprovals)}</div>;
});

function renderRow(row: TimelineRow, connectTool: boolean, toolProps: ToolRowsProps, focusedApprovals: Set<string>) {
  switch (row.kind) {
    case "message": return <CommittedMessage message={row.message} attachments={row.attachments} />;
    case "process": return <TurnProcessBlock row={row} toolProps={toolProps} />;
    case "tool": return <ToolCallCard tool={row.tool} messageSeq={row.messageSeq} connectBottom={connectTool} {...toolProps} />;
    case "liveTool": return <ToolCallCard live={row.tool} connectBottom={connectTool} {...toolProps} />;
    case "artifact": return <ArtifactCard artifact={row.artifact} />;
    case "prompt": return <article className={userArticleClass}>
      <span className="sr-only">你</span>
      {row.attachments && row.attachments.length > 0 &&
        <div className="flex max-w-full flex-wrap justify-end gap-1.5" aria-label="消息附件">
          {row.attachments.map(artifact => <UserAttachmentCard key={artifact.artifact_id} artifact={artifact} />)}
        </div>}
      <div className={userBubbleClass}>
        <p className="whitespace-pre-wrap wrap-anywhere leading-relaxed">{displayText(row.content)}</p>
      </div>
    </article>;
    case "response": {
      const { response, timing } = row;
      return <article className="message assistant-message min-w-0">
        {response.thinking && <ThinkingBlock content={response.thinking} streaming={!response.content && !response.complete}
          startedAt={timing?.startedAt} endedAt={timing?.endedAt} />}
        {response.content && <SafeMarkdown content={response.content} />}
      </article>;
    }
    case "status": return <p className="inline-flex items-center gap-2 py-0.5 text-[13px] text-hp-text-secondary">
      <i className="size-1.5 shrink-0 rounded-full bg-hp-accent motion-safe:animate-[thinking-pulse_1.8s_ease-in-out_infinite_alternate]" aria-hidden="true" />
      {row.text}
    </p>;
    case "approval": return <section aria-label="待处理审批" onFocusCapture={() => { focusedApprovals.add(row.id); }}>
      <ApprovalCard approvalId={row.id} conversationId={toolProps.conversationId}
        autoFocusHeading={row.first && !focusedApprovals.has(row.id)} />
    </section>;
    case "failure": return <div className="flex min-w-0 items-start gap-2.5 rounded-xl border border-hp-danger/50 bg-hp-danger-soft px-3.5 py-2.5 text-sm text-hp-danger" role="alert">
      <CircleAlert size={16} className="mt-0.5 shrink-0" aria-hidden="true" /><p><strong>本轮对话已中止：</strong>{row.text}</p>
    </div>;
  }
}

const CommittedMessage = memo(function CommittedMessage({ message, attachments }: {
  message: Message;
  attachments?: readonly (Parameters<typeof UserAttachmentCard>[0]["artifact"])[];
}) {
  if (message.role === "user") {
    return <article className={userArticleClass} data-message-seq={message.seq}>
      <span className="sr-only">你</span>
      {attachments && attachments.length > 0 &&
        <div className="flex max-w-full flex-wrap justify-end gap-1.5" aria-label="消息附件">
          {attachments.map(artifact => <UserAttachmentCard key={artifact.artifact_id} artifact={artifact} />)}
        </div>}
      <div className={userBubbleClass}>
        <p className="whitespace-pre-wrap wrap-anywhere leading-relaxed">{displayText(message.content)}</p>
      </div>
      <time className="px-1 text-[11px] leading-none text-hp-text-muted" dateTime={message.created_at}>
        {new Date(message.created_at).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}
      </time>
    </article>;
  }
  return <article className="message assistant-message min-w-0" data-message-seq={message.seq}>
    {message.reasoning_content && <ThinkingBlock content={message.reasoning_content} streaming={false} />}
    {message.content.trim() ? <SafeMarkdown content={message.content} /> : null}
    {message.role === "assistant" && message.aborted && (
      <div className="mt-1.5 flex items-center gap-2 text-[11px] leading-none text-hp-text-muted">
        <Badge variant="warning">已中止</Badge>
        <time dateTime={message.created_at}>
          {new Date(message.created_at).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}
        </time>
      </div>
    )}
  </article>;
});
