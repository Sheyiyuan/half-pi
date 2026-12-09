import { LogOut, MessageSquare, Pencil, Plus, Settings2 } from "lucide-react";
import { useLayoutEffect, useRef, useState, type FormEvent, type RefObject } from "react";
import { BrandLogo } from "../../components/BrandLogo";
import { ThemeButton } from "../../components/Theme";
import { Slot } from "../../extensions/slots";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, pendingApprovals, ready, relativeTimestamp } from "../../sdk/presentation";

export function ConversationNav({ mobile, scroll, onOpen, onNew, onError, onModels }: {
  mobile: boolean;
  scroll: RefObject<number>;
  onOpen: (id: string) => void;
  onNew: () => void;
  onModels?: () => void;
  onError: (code: string) => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const list = useRef<HTMLDivElement>(null);
  const [renaming, setRenaming] = useState<string>();
  const canRead = can(state, "face:sessions:read");
  const canWrite = can(state, "face:sessions:write");
  const canStart = can(state, "face:chat") && canWrite;
  const conversations = canRead
    ? [...state.conversations].sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at))
    : [];
  const counts = new Map<string, number>();
  for (const approval of pendingApprovals(state)) {
    counts.set(approval.conversation_id, (counts.get(approval.conversation_id) ?? 0) + 1);
  }

  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = scroll.current;
  }, [scroll]);

  return <aside className={mobile ? "conversation-nav mobile-conversations" : "conversation-nav"} aria-label="对话导航">
    <div className="sidebar-brand"><BrandLogo /><span>Half-Pi <span className="brand-secondary">半派</span></span>
      {mobile && <ThemeButton />}
    </div>
    {canStart && <div className="new-conversation">
      <button type="button" className="button new-button" onClick={onNew}><Plus size={17} />新对话</button>
      <Slot name="new-conversation-role" context={{ startDraft: onNew }} />
    </div>}
    <h2 className="nav-heading">最近对话</h2>
    <div className="conversation-list" ref={list} onScroll={event => { scroll.current = event.currentTarget.scrollTop; }}>
      {conversations.length === 0 && <p className="sidebar-empty">
        {!state.capabilities ? "正在等待会话同步" : canRead ? "暂无对话" : "当前身份无法读取对话"}
      </p>}
      {conversations.map(conversation => {
        const id = conversation.conversation_id;
        const current = !state.selection.isDraftNew && state.selection.id === id;
        const name = displayText(conversation.name) || "未命名对话";
        const count = counts.get(id) ?? 0;
        return <div key={id} className="conversation-row" data-current={current}>
          {canWrite && renaming === id ? <RenameForm id={id} name={name} onClose={() => setRenaming(undefined)} /> : <>
            <button type="button" className="conversation-open" onClick={() => onOpen(id)}
              disabled={!current && !ready(state)} aria-current={current ? "page" : undefined} title={name}>
              <MessageSquare size={15} aria-hidden="true" />
              <span className="conversation-row-text"><strong>{name}</strong>
                <time dateTime={conversation.updated_at}>{relativeTimestamp(conversation.updated_at)}</time>
              </span>
              {count > 0 && <span className="count-badge" aria-label={`已同步 ${count} 项待审批`}>{count}</span>}
            </button>
            {canWrite && <button type="button" className="icon-button row-rename"
              aria-label={`重命名 ${name}`} disabled={!ready(state)} onClick={() => setRenaming(id)}>
              <Pencil size={14} />
            </button>}
          </>}
        </div>;
      })}
    </div>
    <div className="sidebar-footer">
      {onModels && <button type="button" className="button quiet model-settings-entry" aria-haspopup="dialog" onClick={onModels}>
        <Settings2 size={16} aria-hidden="true" />模型配置
      </button>}
      <ConnectionStatus />
      <div className="account-row">
        <div className="identity" aria-label="当前身份">
          <span title={displayText(state.label ?? "")}>{displayText(state.label ?? "")}</span>
          {state.capabilities && <span className="profile-badge">{state.capabilities.identity.profile}</span>}
        </div>
        {!mobile && <ThemeButton />}
        <button type="button" className="icon-button" aria-label="退出登录" title="退出登录"
          onClick={() => void sdk.disconnect().catch(error => onError(errorCode(error)))}><LogOut size={17} /></button>
      </div>
    </div>
  </aside>;
}

export function RenameForm({ id, name, onClose }: { id: string; name: string; onClose: () => void }) {
  const sdk = useSDK();
  const state = useFaceState();
  const [value, setValue] = useState(name);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string>();

  async function rename(event: FormEvent) {
    event.preventDefault();
    const title = value.trim();
    if (busy || !title) return;
    if (title === name) { onClose(); return; }
    setBusy(true);
    try {
      await sdk.conversations.rename(id, title);
      onClose();
    } catch (error) {
      setFailure(errorCode(error));
      setBusy(false);
    }
  }

  return <form className="rename-form" onSubmit={rename} onKeyDown={event => {
    if (event.key === "Escape") { event.stopPropagation(); onClose(); }
  }}>
    <input aria-label="对话标题" autoFocus value={value} onChange={event => setValue(event.target.value)} required />
    <button type="submit" className="button quiet" disabled={busy || !ready(state)}>保存</button>
    <button type="button" className="button quiet" onClick={onClose}>取消</button>
    {failure && <span className="form-error" role="alert">{errorMessage(failure)}</span>}
  </form>;
}

const browserLabels = { disconnected: "已断开", connecting: "连接中", connected: "已连接", reconnecting: "重连中" };
const mindLabels = { disconnected: "未连接", negotiating: "协商中", reconciling: "同步中", ready: "已同步", reconnecting: "重连中" };

export function ConnectionStatus() {
  const { browserStatus, mindStatus, serverUrl } = useFaceState();
  return <div className="connection-status" aria-label="连接状态">
    {serverUrl && <span className="connection-host" title={serverUrl}>{new URL(serverUrl).host}</span>}
    <span><i className="status-dot" data-tone={browserStatus === "connected" ? "success" : "warning"} />事件流 {browserLabels[browserStatus]}</span>
    <span><i className="status-dot" data-tone={mindStatus === "ready" ? "success" : "warning"} />Mind {mindLabels[mindStatus]}</span>
  </div>;
}
