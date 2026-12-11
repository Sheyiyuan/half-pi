import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ArrowLeft, Monitor, Settings, X } from "lucide-react";
import { useState } from "react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorMessage, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { describeSandbox, SandboxBadge } from "./SandboxBadge";

export function HandsView({ onClose, picker = false, onBrowse, onBack, onManageHands }: {
  onClose?: () => void; picker?: boolean; onBrowse?: () => void; onBack?: () => void; onManageHands?: () => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const selection = useOperation();
  const details = useOperation();
  const [inspected, setInspected] = useState<string>();
  const conversationId = state.selection.isDraftNew ? undefined : state.selection.id;
  const allowed = can(state, "face:hands:read");
  const selected = allowed ? state.conversations.find(item => item.conversation_id === conversationId)?.active_hand : undefined;
  const switching = Boolean(conversationId && state.handSelections[conversationId]) || selection.busy;
  const selectAllowed = Boolean(conversationId && allowed && can(state, "face:sessions:write") && supports(state, FaceFeature.HandSelection));
  const ids = new Set<string>();
  if (allowed) {
    for (const [id, hand] of Object.entries(state.hands)) if (hand) ids.add(id);
    if (selected) ids.add(selected);
    if (can(state, "face:tasks:read")) {
      for (const task of Object.values(state.tasks)) if (task) ids.add(task.hand_id);
    }
  }
  async function inspect(id: string) {
    if (inspected === id) { setInspected(undefined); return; }
    setInspected(id);
    await details.run(() => sdk.hands.get(id));
  }
  return <section className="activity-panel" aria-label={picker ? "快速切换设备" : "设备"}>
    <header className="panel-header">
      <div className="flex min-w-0 items-center gap-1.5">
        {onBack && <Button variant="quiet" size="sm" className="gap-1 px-2 text-xs" onClick={onBack}>
          <ArrowLeft size={14} aria-hidden="true" />返回工作区
        </Button>}
        <h2 tabIndex={-1} data-initial-focus><Monitor size={19} />{picker ? "切换设备" : "设备"}</h2>
      </div>
      <div className="flex min-w-0 items-center gap-1.5">
        {onManageHands && <Button variant="quiet" size="sm" className="gap-1 text-xs" onClick={onManageHands}>
          <Settings size={14} aria-hidden="true" />管理设备
        </Button>}
        {onClose && <Button variant="quiet" size="icon" onClick={onClose} aria-label="关闭设备"><X size={18} /></Button>}
      </div>
    </header>
    <div className="panel-body">
      {picker && <p className="evidence-caption">当前对话设备：{selected ? displayText(selected) : "未选择"}</p>}
      {switching && <p role="status">等待 Mind 确认设备切换…</p>}
      {selection.issue && <p className="form-error" role="status">{selection.issue}</p>}
      {!ids.size ? <p className="panel-empty">{allowed ? "暂无已同步设备。" : "当前身份没有查看设备的权限。"}</p>
        : <ul className="activity-list">{[...ids].sort((a, b) =>
          Number(Boolean(state.hands[b]?.connected)) - Number(Boolean(state.hands[a]?.connected)) || a.localeCompare(b)).map(id => {
          const hand = state.hands[id];
          const online = hand?.connected === true;
          const selectable = selectAllowed && online && id !== selected;
          const selectDevice = () => {
            if (!conversationId) return;
            void selection.run(() => sdk.hands.select(conversationId, id), code => code === "busy"
              ? "对话正在运行，当前设备已保留。请在回复结束后切换。" : errorMessage(code)).then(result => {
              if (result && picker) onClose?.();
            });
          };
          const identity = <>
            <strong>{displayText(id)}</strong>
            <Badge variant={online ? "success" : "warning"}>{online ? "在线" : "离线"}</Badge>
            <SandboxBadge sandbox={hand?.sandbox} />
            <span className="item-detail">{id === selected && "当前对话设备"}
              {id === selected && hand && " · "}{hand && displayText(`${hand.os} / ${hand.arch}`)}
            </span>
          </>;
          const switchLabel = `切换到 ${displayText(id)}`;
          if (picker && selectable) return <li key={id}>
            <Button variant="quiet" className="activity-row" aria-label={switchLabel}
              disabled={!ready(state) || switching} onClick={selectDevice}>{identity}</Button>
          </li>;
          return <li key={id}>{identity}
            {selectable && <Button size="sm" className="justify-self-start whitespace-normal" aria-label={switchLabel}
              disabled={!ready(state) || switching} onClick={selectDevice}>切换到此设备</Button>}
            {!picker && online && <Button variant="quiet" size="sm" aria-expanded={inspected === id}
              disabled={!ready(state) || details.busy} onClick={() => void inspect(id)}>
              {inspected === id ? "收起能力" : "查看能力"}
            </Button>}
            {!picker && online && inspected === id && <div className="hand-details">
              {details.busy && <p role="status">正在读取设备能力…</p>}
              {details.issue && <p className="form-error" role="status">{details.issue}</p>}
              <dl className="evidence-meta">
                <dt>主机名</dt><dd>{displayText(hand.hostname)}</dd>
                <dt>平台</dt><dd>{displayText(`${hand.os} / ${hand.arch}`)}</dd>
                <dt>工作目录</dt><dd>{hand.work_dir ? <code>{displayText(hand.work_dir)}</code> : "当前投影未提供"}</dd>
                {hand.sandbox && <><dt>OS 沙箱</dt><dd>{describeSandbox(hand.sandbox).detail}</dd></>}
              </dl>
              <h3>已公布工具</h3>
              {hand.tools?.length ? <ul className="evidence-list">{hand.tools.map(tool => <li key={tool.name}>
                <code>{displayText(tool.name)}</code> · {displayText(tool.description)}
              </li>)}</ul> : <p className="evidence-caption">暂无可见工具。</p>}
            </div>}
          </li>;
        })}</ul>}
      {onBrowse && <Button variant="quiet" size="sm" className="mt-2" onClick={onBrowse}>查看全部设备</Button>}
    </div>
  </section>;
}
