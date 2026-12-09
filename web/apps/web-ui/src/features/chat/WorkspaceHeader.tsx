import { Activity, ArrowLeft, Monitor, PanelLeft, Pencil } from "lucide-react";
import { useState } from "react";
import { RenameForm } from "../conversations/ConversationNav";
import { Slot } from "../../extensions/slots";
import { useFaceState } from "../../sdk/SDKProvider";
import { can, displayText, pendingApprovals, ready } from "../../sdk/presentation";

export function WorkspaceHeader({ mobile, sidebar, activity, onBack, onSidebar, onActivity, onHands, handPickerOpen = false }: {
  mobile: boolean; sidebar: boolean; activity: boolean;
  onBack: () => void; onSidebar: () => void; onActivity: () => void; onHands: (element: HTMLButtonElement) => void; handPickerOpen?: boolean;
}) {
  const state = useFaceState();
  const { id, isDraftNew } = state.selection;
  const [renaming, setRenaming] = useState(false);
  const canRead = can(state, "face:sessions:read");
  const canRename = !isDraftNew && canRead && can(state, "face:sessions:write");
  const conversation = canRead && !isDraftNew ? state.conversations.find(item => item.conversation_id === id) : undefined;
  const name = conversation ? displayText(conversation.name) || "未命名对话" : isDraftNew ? "新对话" : "对话";
  const hasHands = can(state, "face:hands:read");
  const activeHand = hasHands ? conversation?.active_hand : undefined;
  const online = Boolean(activeHand && state.hands[activeHand]?.connected);
  const handLabel = activeHand ? displayText(activeHand) : "未选设备";
  const handStatus = activeHand ? online ? "在线" : "离线" : "未选择";
  const count = pendingApprovals(state, id).length;
  const editing = canRename && renaming;
  return <header className="workspace-header" data-editing={editing}>
    <button type="button" className="icon-button header-nav" onClick={mobile ? onBack : onSidebar}
      aria-label={mobile ? "返回最近对话" : sidebar ? "收起侧栏" : "展开侧栏"}
      aria-expanded={mobile ? undefined : sidebar}>
      {mobile ? <ArrowLeft size={19} /> : <PanelLeft size={19} />}
    </button>
    <div className="workspace-heading">
      {editing ? <RenameForm id={id} name={name} onClose={() => setRenaming(false)} /> : <>
        <h1 title={name}>{name}</h1>
        {canRename && <button type="button" className="icon-button heading-rename" disabled={!ready(state)}
          aria-label="编辑对话标题" onClick={() => setRenaming(true)}><Pencil size={14} /></button>}
      </>}
      <Slot name="conversation-header-role" context={{ conversationId: id, isDraft: isDraftNew }} />
    </div>
    {hasHands && <button type="button" className="button hand-pill" aria-haspopup="dialog" aria-expanded={handPickerOpen}
      onClick={event => onHands(event.currentTarget)}
      title={`设备 ${handLabel} · ${handStatus}`} aria-label={`设备 ${handLabel} · ${handStatus}`}>
      <Monitor size={16} aria-hidden="true" /><span className="hand-name">{handLabel}</span>
      {activeHand && <i className="status-dot" data-tone={online ? "success" : "warning"} />}
    </button>}
    <button type="button" className="button activity-toggle" aria-expanded={activity} onClick={onActivity}>
      <Activity size={17} aria-hidden="true" /><span>活动</span>
      {count > 0 && <span className="count-badge" aria-label={`${count} 项待审批`}>{count}</span>}
    </button>
  </header>;
}
