import { ArrowUp, Square } from "lucide-react";
import { useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";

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
  onChange: (text: string) => void;
  onSend: () => void;
  onStop: () => void;
}

export function PromptComposer({
  text, recoveryText, canChat, available, mobile, visible = true, sending, active, canStop,
  stopping, controls, onChange, onSend, onStop,
}: PromptComposerProps) {
  const composing = useRef(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const [dismissedRecovery, setDismissedRecovery] = useState<string>();
  const showRecovery = recoveryText && recoveryText !== text && recoveryText !== dismissedRecovery;
  const canSend = canChat && available && !active && !sending && Boolean(text.trim());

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
    <Textarea className="max-h-[min(24dvh,176px)] min-h-14 resize-none rounded-none border-0 bg-card px-3 py-2.5 text-base focus-visible:shadow-none max-md:max-h-[min(21dvh,130px)]" ref={input} rows={2} value={text} onChange={event => onChange(event.target.value)}
      aria-label="消息" placeholder={active ? "编辑下一条消息…" : "输入消息…"} onKeyDown={keyDown}
      onCompositionStart={() => { composing.current = true; }}
      onCompositionEnd={() => { composing.current = false; }}
      onBlur={() => { composing.current = false; }} />
    {controls}
    <div className="flex items-center justify-between gap-2 px-2 pb-2">
      <span className="text-xs text-hp-text-secondary">{sending && !active ? "正在提交…" : !available ? "草稿保留在此标签页" :
        !mobile ? "Enter 发送 · Shift + Enter 换行" : ""}</span>
      {active ? <Button variant="default" onClick={onStop}
        disabled={!canStop || stopping}>
        <Square size={14} aria-hidden="true" />{stopping ? "停止确认中…" : "停止"}
      </Button> : <Button type="submit" variant="primary" disabled={!canSend}>
        <ArrowUp size={17} aria-hidden="true" />发送
      </Button>}
    </div>
  </form>;
}
