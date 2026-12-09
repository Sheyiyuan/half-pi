import { ArrowUp, Clock3, Square } from "lucide-react";
import { useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";

import { displayText } from "@/sdk/presentation";
import type { BusySendBehavior } from "@/sdk/uiPrefs";

export interface PromptComposerProps {
  text: string;
  recoveryText?: string;
  canChat: boolean;
  available: boolean;
  mobile: boolean;
  visible?: boolean;
  sending?: boolean;
  active?: boolean;
  canStop?: boolean;
  stopping?: boolean;
  controls?: ReactNode;
  footerAccessory?: ReactNode;
  queuedText?: string;
  queuedMode?: "followup" | "interrupt";
  queuePaused?: boolean;
  busySendBehavior?: BusySendBehavior;
  steerSupported?: boolean;
  steering?: boolean;
  pendingSteers?: readonly { steerId: string; content: string }[];
  onCancelQueue?: () => void;
  onEditQueue?: () => void;
  onChange: (text: string) => void;
  onSend: () => void;
  onStop: () => void;
}

export function PromptComposer({
  text, recoveryText, canChat, available, mobile, visible = true, sending, active, canStop,
  stopping, controls, footerAccessory, onChange, onSend, onStop, queuedText, queuedMode, queuePaused,
  busySendBehavior = "block", steerSupported, steering, pendingSteers, onCancelQueue, onEditQueue,
}: PromptComposerProps) {
  const composing = useRef(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const [dismissedRecovery, setDismissedRecovery] = useState<string>();
  const showRecovery = recoveryText && recoveryText !== text && recoveryText !== dismissedRecovery;
  const hasText = Boolean(text.trim());
  const effectiveBusyBehavior = busySendBehavior === "steer" && !steerSupported ? "followup" : busySendBehavior;
  const busyLabel = effectiveBusyBehavior === "steer" ? "插话" : effectiveBusyBehavior === "followup" ? "排队发送" :
    effectiveBusyBehavior === "interrupt" && hasText && canStop && !stopping ? "停止并发送" : undefined;
  const canSend = canChat && available && hasText && !steering && (active
    ? !queuedText && !!busyLabel && (effectiveBusyBehavior !== "steer" || (canStop && !stopping))
    : !sending && (!queuedText || queuePaused));
  const pendingSteer = active && pendingSteers?.at(-1);

  useLayoutEffect(() => {
    if (!visible || !input.current) return;
    input.current.style.height = "auto";
    input.current.style.height = `${input.current.scrollHeight}px`;
  }, [text, mobile, canChat, visible]);

  function send(event: FormEvent) {
    event.preventDefault();
    if (canSend && !composing.current) onSend();
  }

  function keyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (mobile || event.key !== "Enter" || event.shiftKey ||
      composing.current || event.nativeEvent.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    if (canSend) onSend();
  }

  if (!canChat) return null;

  return <form className="grid min-w-0 overflow-hidden rounded-lg border border-hp-border-strong bg-card shadow-xs focus-within:border-primary" onSubmit={send} aria-label="消息输入区">
    {showRecovery && <details className="mx-2 mt-2 rounded-md bg-hp-warning-soft px-2 text-sm text-hp-warning">
      <summary className="cursor-pointer py-1.5 max-md:min-h-11 max-md:py-3">查看待确认的草稿</summary>
      <p className="max-h-32 overflow-auto whitespace-pre-wrap wrap-anywhere">{recoveryText}</p>
      {!text && <Button variant="quiet" size="sm" onClick={() => {
        onChange(recoveryText);
        setDismissedRecovery(recoveryText);
      }}>恢复到输入框</Button>}
    </details>}
    {queuedText && <div className="mx-2 mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-border bg-hp-sidebar px-2.5 py-1.5">
      <Clock3 size={15} className="text-hp-accent-text" aria-hidden="true" />
      <div className="min-w-[8rem] flex-1">
        <p className="text-xs font-medium" role="status">{queuePaused ? "自动发送已暂停，可编辑后重新发送" :
          queuedMode === "interrupt" ? "正在停止当前回复，结束后自动发送" : "已排队，本轮结束后自动发送"}</p>
        <p className="truncate text-xs text-hp-text-secondary">{displayText(queuedText)}</p>
      </div>
      <div className="flex gap-0.5">
        <Button variant="quiet" size="sm" onClick={() => { onEditQueue?.(); input.current?.focus(); }}>编辑</Button>
        <Button variant="quiet" size="sm" onClick={onCancelQueue}>取消排队</Button>
      </div>
    </div>}
    {pendingSteer && <div className="mx-2 mt-2 min-w-0 rounded-md bg-hp-sidebar px-2.5 py-1.5" role="status">
      <p className="text-xs font-medium">已插话，将在当前步骤后生效</p>
      <p className="truncate text-xs text-hp-text-secondary">{displayText(pendingSteer.content)}</p>
    </div>}
    <Textarea className="max-h-[min(24dvh,176px)] min-h-14 resize-none rounded-none border-0 bg-card px-3 py-2.5 text-base focus-visible:shadow-none max-md:max-h-[min(21dvh,130px)]" ref={input} rows={2} value={text} onChange={event => onChange(event.target.value)}
      aria-label="消息" placeholder={active ? "编辑下一条消息…" : "输入消息…"} onKeyDown={keyDown}
      onCompositionStart={() => { composing.current = true; }}
      onCompositionEnd={() => { composing.current = false; }}
      onBlur={() => { composing.current = false; }} />
    {controls}
    <div className="flex flex-wrap items-center justify-between gap-2 px-2 pb-2 pt-1">
      <span className="text-xs text-hp-text-secondary">{sending && !active ? "正在提交…" : !available ? "草稿保留在此标签页" :
        !mobile && (!active || effectiveBusyBehavior !== "block") ? "Enter 发送 · Shift + Enter 换行" : ""}</span>
      <div className="ms-auto flex min-w-0 flex-wrap items-center justify-end gap-1.5">
        {footerAccessory}
        {active ? <div className="flex shrink-0 flex-wrap justify-end gap-1">
          <Button variant="default" onClick={onStop} disabled={!canStop || stopping}>
            <Square size={14} aria-hidden="true" />{stopping ? "停止确认中…" : "停止"}
          </Button>
          {!queuedText && busyLabel &&
            <Button type="submit" variant="primary" disabled={!canSend}>{busyLabel}</Button>}
        </div> : <Button type="submit" variant="primary" disabled={!canSend}>
          <ArrowUp size={17} aria-hidden="true" />发送
        </Button>}
      </div>
    </div>
  </form>;
}
