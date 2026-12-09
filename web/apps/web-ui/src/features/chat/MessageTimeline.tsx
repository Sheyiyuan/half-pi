import { Button } from "@/components/ui/button";
import { ArrowDown, CircleAlert } from "lucide-react";
import { memo, useCallback, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { FaceFeature, type Draft, type FaceSDKState } from "@half-pi/face-web-sdk";
import { ThinkingBlock } from "./ThinkingBlock";
import { SafeMarkdown } from "../../components/SafeMarkdown";
import { can, displayText, errorCode, errorMessage, pendingApprovals, ready, supports } from "../../sdk/presentation";
import { useSDK } from "../../sdk/SDKProvider";
import { ApprovalCard } from "../approvals/ApprovalCard";
import { ToolCallCard } from "../tools/ToolCallCard";
import { ToolOutputCatalog } from "../tools/ToolOutputCatalog";

type Timeline = NonNullable<FaceSDKState["timelines"][string]>;
type Anchor = NonNullable<Draft["scrollAnchor"]>;
type Message = Timeline["messages"][number];

const chatStatus = { succeeded: "回复已完成", cancelled: "回复已停止", failed: "回复失败", timed_out: "回复超时" };

function readAnchor(element: HTMLDivElement): Anchor | undefined {
  const top = element.getBoundingClientRect().top;
  const message = Array.from(element.querySelectorAll<HTMLElement>("[data-message-seq]"))
    .find(node => node.getBoundingClientRect().bottom > top);
  if (message) return { messageSeq: Number(message.dataset.messageSeq), offset: message.getBoundingClientRect().top - top };
}

function restoreAnchor(element: HTMLDivElement, anchor: Anchor): boolean {
  const message = element.querySelector(`[data-message-seq="${anchor.messageSeq}"]`);
  if (!message) return false;
  element.scrollTop += message.getBoundingClientRect().top - element.getBoundingClientRect().top - anchor.offset;
  return true;
}

const userMessageClass = "user-message min-w-0 rounded-e-md border-s-2 border-hp-accent bg-hp-accent-soft px-3 py-2";

export function MessageTimeline({ state, onError, mobile = false, onRun }: {
  state: FaceSDKState; onError: (code: string) => void; mobile?: boolean; onRun?: (runId: string) => void;
}) {
  const sdk = useSDK();
  const { id, isDraftNew } = state.selection;
  const canRead = can(state, "face:sessions:read");
  const timeline = canRead ? state.timelines[id] : undefined;
  const stream = timeline?.stream;
  const approvals = isDraftNew || !canRead ? [] : pendingApprovals(state, id);
  const approvalCount = approvals.length;
  const saved = state.drafts[id]?.scrollAnchor;
  const pane = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const pinned = useRef(!saved);
  const pendingAnchor = useRef(saved);
  const paginationAnchor = useRef<{ anchor: Anchor; before: number } | undefined>(undefined);
  const remembered = useRef(saved);
  const [following, setFollowing] = useState(!saved);
  const [loading, setLoading] = useState(false);
  const [loadingTools, setLoadingTools] = useState(false);
  const mobileDetail = useRef(false);
  const detailAnchor = useRef<Anchor>(undefined);
  const earlierToolsAnchor = useRef<Anchor>(undefined);
  const moreTools = Boolean(timeline?.toolCursor && supports(state, FaceFeature.HistoryPaging));
  const canReadOutputs = !isDraftNew && canRead && state.detailMode === "transparent" &&
    can(state, "face:runs:output") && supports(state, FaceFeature.ToolOutput);

  const detailChanged = useCallback((open: boolean) => {
    const element = pane.current;
    if (open && mobile && element) detailAnchor.current = readAnchor(element);
    if (!open && element && detailAnchor.current) {
      restoreAnchor(element, detailAnchor.current);
      detailAnchor.current = undefined;
    }
    mobileDetail.current = mobile && open;
  }, [mobile]);
  const more = Boolean(timeline?.messageBefore && state.capabilities?.features.includes(FaceFeature.MessagePaging));

  useLayoutEffect(() => {
    const element = pane.current;
    if (!element || mobileDetail.current) return;
    const page = paginationAnchor.current;
    const first = timeline?.messages[0]?.seq;
    if (!loadingTools && earlierToolsAnchor.current) {
      restoreAnchor(element, earlierToolsAnchor.current);
      earlierToolsAnchor.current = undefined;
    } else if (page && first !== undefined && first < page.before && restoreAnchor(element, page.anchor)) {
      paginationAnchor.current = undefined;
    } else if (pendingAnchor.current && restoreAnchor(element, pendingAnchor.current)) {
      pendingAnchor.current = undefined;
    } else if (pinned.current) {
      element.scrollTop = element.scrollHeight;
    }
  }, [timeline, approvalCount, loading, loadingTools]);

  useLayoutEffect(() => {
    const element = pane.current;
    const area = content.current;
    const observer = typeof ResizeObserver !== "undefined" && element && area ? new ResizeObserver(() => {
      if (!mobileDetail.current && pinned.current) element.scrollTop = element.scrollHeight;
    }) : undefined;
    if (element && area) { observer?.observe(element); observer?.observe(area); }
    return () => {
      observer?.disconnect();
      if (!isDraftNew && can(sdk.getState(), "face:sessions:read") && sdk.getState().timelines[id]) {
        sdk.chat.saveScrollAnchor(remembered.current, id);
      }
    };
  }, [id, isDraftNew, sdk]);

  function scrolled(element: HTMLDivElement) {
    if (mobileDetail.current) return;
    const next = element.scrollHeight - element.scrollTop - element.clientHeight < 48;
    pinned.current = next;
    remembered.current = next ? undefined : readAnchor(element);
    setFollowing(next);
  }

  async function loadEarlier() {
    if (loading || !pane.current) return;
    const before = timeline?.messages[0]?.seq;
    const anchor = readAnchor(pane.current);
    if (before !== undefined && anchor) paginationAnchor.current = { anchor, before };
    setLoading(true);
    try {
      const page = await sdk.conversations.loadOlderMessages(id);
      if (!page?.messages.length) paginationAnchor.current = undefined;
    } catch (error) {
      paginationAnchor.current = undefined;
      onError(errorCode(error));
    } finally {
      setLoading(false);
    }
  }

  async function loadEarlierTools() {
    if (loadingTools) return;
    if (pane.current) earlierToolsAnchor.current = readAnchor(pane.current);
    setLoadingTools(true);
    try {
      await sdk.conversations.loadOlderToolHistory(id);
    } catch (error) {
      onError(errorCode(error));
    } finally {
      setLoadingTools(false);
    }
  }

  const pending = stream?.request;
  const sameRequest = (message: Message) => Boolean(message.request_id &&
    (message.request_id === stream?.requestId || message.request_id === stream?.chatId));
  const initialUserCommitted = timeline?.messages.some(message => message.role === "user" && sameRequest(message) &&
    !stream?.appliedSteers?.some(steer => steer.messageSeq === message.seq) &&
    (stream?.historyBase === undefined ? message.content === pending?.content : message.seq <= stream.historyBase + 1));
  const committedResponses = stream
    ? timeline?.messages.filter(message => message.role === "assistant" && sameRequest(message)).length ?? 0 : 0;
  const liveResponses = stream?.responses.filter(response => response.response_index > committedResponses) ?? [];
  const pendingPrompt = pending && !initialUserCommitted && <article className={userMessageClass}>
    <span className="message-author">你</span>
    <p className="whitespace-pre-wrap">{displayText(pending.content)}</p>
  </article>;
  const liveTools = timeline && <ToolList timeline={timeline} conversationId={id} mobile={mobile}
    pane={pane} onRun={onRun} onDetailChange={detailChanged} />;
  const beforeMessage = new Map<number, ReactNode>();
  const firstTurnMessage = pendingPrompt && timeline?.messages.find(sameRequest);
  if (firstTurnMessage) beforeMessage.set(firstTurnMessage.seq, pendingPrompt);
  let responseCursor = 0;
  const steers = stream?.appliedSteers ?? [];
  for (const [index, steer] of steers.entries()) {
    const start = responseCursor;
    while (liveResponses[responseCursor] && liveResponses[responseCursor]!.response_index <= steer.responseIndex) {
      responseCursor++;
    }
    beforeMessage.set(steer.messageSeq, <>
      {beforeMessage.get(steer.messageSeq)}
      {liveResponses.slice(start, responseCursor).map(renderLiveResponse)}
      {index === 0 && liveTools}
    </>);
  }

  function renderLiveResponse(response: typeof liveResponses[number]) {
    if (!response.thinking && !response.content) return null;
    const timing = stream?.thinkingTiming?.[response.response_index];
    return <article className="message assistant-message min-w-0" key={response.response_index}>
      <span className="message-author">助手</span>
      {response.thinking && <ThinkingBlock content={response.thinking} streaming={!response.content && !response.complete}
        startedAt={timing?.startedAt} endedAt={timing?.endedAt} />}
      {response.content && <SafeMarkdown content={response.content} />}
    </article>;
  }
  const status = stream?.cancelling ? "停止确认中…" : stream ? "助手正在回复" :
    timeline?.lastChatStatus ? chatStatus[timeline.lastChatStatus] : "";
  const failure = !isDraftNew && !stream && (timeline?.lastChatStatus === "failed" || timeline?.lastChatStatus === "timed_out");
  const reason = timeline?.lastChatFailure;
  const failureMessage = failure && (displayText(reason?.message ?? "").trim() ||
    errorMessage(reason?.code ?? (timeline.lastChatStatus === "timed_out" ? "timeout" : "internal_error")));

  return <div className="relative min-h-0 min-w-0 flex-1">
    <div ref={pane} className="h-full overflow-auto overscroll-contain [overflow-anchor:none] [scrollbar-width:thin]" role="region" aria-label="消息历史" tabIndex={0} data-scroll-anchor
      onScroll={event => scrolled(event.currentTarget)}>
      <div ref={content} className="chat-width flex min-h-full flex-col gap-[18px] py-6 max-md:py-4">
        {more && <div className="flex justify-center">
          <Button variant="quiet" size="sm" onClick={() => void loadEarlier()} disabled={loading || !ready(state)}>
            {loading ? "正在加载…" : "加载更早消息"}
          </Button>
        </div>}
        {moreTools && <div className="flex justify-center">
          <Button variant="quiet" size="sm" onClick={() => void loadEarlierTools()} disabled={loadingTools || !ready(state)}>
            {loadingTools ? "正在加载…" : "加载更早工具记录"}
          </Button>
        </div>}
        {canReadOutputs && <ToolOutputCatalog conversationId={id} mobile={mobile}
          onOpenChange={detailChanged} scrollContainer={pane} />}
        {isDraftNew && !stream ? <div className="timeline-empty">
          <h2>新对话</h2>
          {can(state, "face:chat") && can(state, "face:sessions:write") &&
            <p>发送第一条消息后，此对话将出现在最近对话中。</p>}
        </div> : !timeline && canRead ? <p className="timeline-empty">正在等待对话同步…</p> : null}
        {timeline && <CommittedTimeline messages={timeline.messages} tools={timeline.toolHistory} conversationId={id} mobile={mobile}
          pane={pane} onRun={onRun} onDetailChange={detailChanged}
          beforeMessage={beforeMessage.size ? beforeMessage : undefined} />}
        {!firstTurnMessage && pendingPrompt}
        {steers.length === 0 && liveTools}
        {liveResponses.slice(responseCursor).map(renderLiveResponse)}
        {stream && !committedResponses && !liveResponses.some(response => response.thinking || response.content) &&
          <p className="text-[13px] text-hp-text-muted">正在等待回复…</p>}
        {stream?.gap && <p className="text-[13px] text-hp-text-muted">正在补齐回复片段…</p>}
        {approvalCount > 0 && <section className="grid min-w-0 gap-2.5" aria-label="待处理审批">
          {approvals.map((approval, index) => <ApprovalCard key={approval.approval_id} approvalId={approval.approval_id}
            conversationId={id} autoFocusHeading={index === 0} />)}
        </section>}
        {failureMessage && <div className="flex min-w-0 items-start gap-2 rounded-md border border-hp-danger bg-hp-danger-soft px-3 py-2 text-hp-danger" role="alert">
          <CircleAlert size={16} aria-hidden="true" /><p><strong>本轮对话已中止：</strong>{failureMessage}</p>
        </div>}
      </div>
    </div>
    <span className="sr-only" aria-live="polite" aria-atomic="true">{failure ? "" : status}</span>
    {!following && <Button variant="default" size="sm" className="absolute end-[max(24px,calc((100%-760px)/2))] bottom-2 rounded-full bg-popover shadow-sm max-md:end-4" onClick={() => {
      pinned.current = true;
      remembered.current = undefined;
      setFollowing(true);
      if (pane.current) pane.current.scrollTop = pane.current.scrollHeight;
    }}>返回最新<ArrowDown size={15} /></Button>}
  </div>;
}

interface ToolRowsProps {
  conversationId: string;
  mobile: boolean;
  pane: RefObject<HTMLDivElement | null>;
  onRun?: (runId: string) => void;
  onDetailChange: (open: boolean) => void;
}

const CommittedTimeline = memo(function CommittedTimeline({ messages, tools, pane, beforeMessage, ...props }: ToolRowsProps & {
  messages: Timeline["messages"]; tools: Timeline["toolHistory"]; beforeMessage?: ReadonlyMap<number, ReactNode>;
}) {
  // A history window can start in the middle of a Chat. Index tool messages only when
  // the issuing message is present so the ordinal cannot point at another tool's output.
  const toolSeqs = new Map<string, number[]>();
  let lastSeq: number | undefined;
  let chat: string | undefined;
  for (const message of messages) {
    // A gap can hide tool messages. Keep the known prefix without mapping later ordinals.
    if (lastSeq !== undefined && message.seq !== lastSeq + 1) chat = undefined;
    lastSeq = message.seq;
    if (message.role === "user" && message.request_id !== chat) {
      chat = message.request_id;
      if (chat) {
        // A second user message can be a steer within the same Chat.
        if (toolSeqs.has(chat)) chat = undefined;
        else toolSeqs.set(chat, []);
      }
    }
    if (message.role === "tool" && chat && message.request_id === chat) toolSeqs.get(chat)?.push(message.seq);
  }
  let cursor = 0;
  function toolRows(until: number) {
    const start = cursor;
    while (tools[cursor] && Date.parse(tools[cursor]!.created_at) <= until) cursor++;
    return tools.slice(start, cursor).map(tool => <ToolCallCard key={`${tool.request_id}:${tool.ordinal}`} tool={tool} {...props}
      scrollContainer={pane} messageSeq={toolSeqs.get(tool.request_id)?.[tool.ordinal - 1]} />);
  }
  return <>{messages.map(message => {
    const rows = toolRows(Date.parse(message.created_at));
    const visible = message.role === "user" || message.role === "assistant";
    const preceding = beforeMessage?.get(message.seq);
    return (visible || rows.length > 0 || preceding) && <div key={message.seq} className="grid min-w-0 gap-3">
      {preceding}
      {rows}
      {visible && <CommittedMessage message={message} />}
    </div>;
  })}{toolRows(Infinity)}</>;
});

const CommittedMessage = memo(function CommittedMessage({ message }: { message: Message }) {
  const user = message.role === "user";
  return <article className={user ? userMessageClass : "message assistant-message min-w-0"} data-message-seq={message.seq}>
    <div className="message-meta"><span className="message-author">{user ? "你" : "助手"}</span>
      <time dateTime={message.created_at}>{new Date(message.created_at).toLocaleTimeString("zh-CN",
        { hour: "2-digit", minute: "2-digit" })}</time></div>
    {message.role === "assistant" && message.reasoning_content && <ThinkingBlock content={message.reasoning_content} streaming={false} />}
    {user ? <p className="whitespace-pre-wrap">{displayText(message.content)}</p> : <SafeMarkdown content={message.content} />}
  </article>;
});

function ToolList({ timeline, pane, ...props }: ToolRowsProps & { timeline: Timeline }) {
  const committed = new Map<string, number>();
  for (const tool of timeline.toolHistory) {
    const key = JSON.stringify([tool.request_id, tool.tool]);
    committed.set(key, (committed.get(key) ?? 0) + 1);
  }
  return <>{timeline.liveTools.map((tool, index) => {
    const key = JSON.stringify([tool.requestId, tool.tool]);
    const remaining = committed.get(key) ?? 0;
    if (remaining > 0) { committed.set(key, remaining - 1); return null; }
    return <ToolCallCard key={`${key}:${index}`} live={tool} {...props} scrollContainer={pane} />;
  })}</>;
}
