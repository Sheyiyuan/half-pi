import { ArrowUp, Square } from "lucide-react";
import { useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { Slot } from "../../extensions/slots";

export interface ComposerProps {
  conversationId: string;
  isDraft: boolean;
  text: string;
  recoveryText?: string;
  canChat: boolean;
  readOnlyNotice?: string;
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

export function ChatComposer({
  conversationId, isDraft, text, recoveryText, canChat, readOnlyNotice, available, mobile, visible = true, sending, active, canStop,
  stopping, controls, onChange, onSend, onStop,
}: ComposerProps) {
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

  return <footer className="composer-wrap">
    <div className="chat-width">
      <Slot name="composer-above" context={{ conversationId, isDraft }} />
      {!canChat ? <p className="read-only">{readOnlyNotice ?? "只读模式 · 当前身份没有发送消息的权限"}</p> :
        <form className="composer" onSubmit={send} aria-label="消息输入区">
          {showRecovery && <details className="recovery-draft">
            <summary>查看待确认的草稿</summary>
            <p>{recoveryText}</p>
            {!text && <button type="button" className="button quiet" onClick={() => {
              onChange(recoveryText);
              setDismissedRecovery(recoveryText);
            }}>恢复到输入框</button>}
          </details>}
          <textarea ref={input} rows={2} value={text} onChange={event => onChange(event.target.value)}
            aria-label="消息" placeholder={active ? "编辑下一条消息…" : "输入消息…"} onKeyDown={keyDown}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={() => { composing.current = false; }}
            onBlur={() => { composing.current = false; }} />
          {controls}
          <div className="composer-actions">
            <span className="composer-hint">{sending && !active ? "正在提交…" : !available ? "草稿保留在此标签页" :
              !mobile ? "Enter 发送 · Shift + Enter 换行" : ""}</span>
            {active ? <button type="button" className="button stop-button" onClick={onStop}
              disabled={!canStop || stopping}>
              <Square size={14} aria-hidden="true" />{stopping ? "停止确认中…" : "停止"}
            </button> : <button type="submit" className="button primary send-button" disabled={!canSend}>
              <ArrowUp size={17} aria-hidden="true" />发送
            </button>}
          </div>
        </form>}
    </div>
  </footer>;
}
