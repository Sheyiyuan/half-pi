import { LogOut, MessageSquare, Pencil, Plus, Settings } from "lucide-react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { useLayoutEffect, useRef, useState, type FormEvent, type RefObject } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { BrandLogo } from "../../components/BrandLogo";
import { ThemeButton } from "../../components/Theme";
import { Slot } from "../../extensions/slots";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, pendingApprovals, projectNameById, ready, relativeTimestamp, supports } from "../../sdk/presentation";

export function ConversationNav({ mobile, scroll, onOpen, onNew, onError, onSettings, projectFilter, onProjectFilter }: {
  mobile: boolean;
  scroll: RefObject<number>;
  onOpen: (id: string) => void;
  onNew: () => void;
  onSettings?: () => void;
  projectFilter: string;
  onProjectFilter: (filter: string) => void;
  onError: (code: string) => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const list = useRef<HTMLDivElement>(null);
  const [renaming, setRenaming] = useState<string>();
  const canRead = can(state, "face:sessions:read");
  const canWrite = can(state, "face:sessions:write");
  const canStart = can(state, "face:chat") && canWrite;
  const showProjects = canRead && supports(state, FaceFeature.Projects) && state.projects.length > 0;
  const project = showProjects ? state.projects.find(item => item.id === projectFilter) : undefined;
  const conversations = canRead
    ? [...state.conversations].sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at))
    : [];
  const projectCounts = new Map<string, number>();
  for (const conversation of conversations) {
    const key = conversation.project_id ?? "";
    projectCounts.set(key, (projectCounts.get(key) ?? 0) + 1);
  }
  const filtered = !showProjects || projectFilter === "all" ? conversations : conversations.filter(conversation =>
    projectFilter === "unassigned" ? !conversation.project_id : conversation.project_id === projectFilter);
  const counts = new Map<string, number>();
  for (const approval of pendingApprovals(state)) {
    counts.set(approval.conversation_id, (counts.get(approval.conversation_id) ?? 0) + 1);
  }

  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = scroll.current;
  }, [scroll]);

  return <aside className={cn("flex min-h-0 min-w-0 flex-col bg-hp-sidebar text-foreground", mobile ? "flex-1" : "border-e border-border")} aria-label="对话导航">
    <div className="flex min-h-[52px] items-center gap-2.5 border-b border-border px-3.5 py-2 font-semibold max-md:px-4">
      <BrandLogo /><span>Half-Pi <span className="ms-0.5 font-medium text-muted-foreground">半派</span></span>
      {mobile && <ThemeButton className="ms-auto" />}
    </div>
    {canStart && <div className="px-3 pt-3">
      <Button className="w-full justify-start" onClick={onNew}><Plus size={17} aria-hidden />新对话</Button>
      <Slot name="new-conversation-role" context={{ startDraft: onNew }} />
    </div>}
    {showProjects && <div className="px-3 pt-2">
      <Select value={projectFilter} onValueChange={onProjectFilter}>
        <SelectTrigger aria-label="筛选项目" className="h-auto min-h-8 w-full text-xs [&>span]:min-w-0 [&>span]:truncate">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">全部项目</SelectItem>
          {state.projects.map(item => <SelectItem key={item.id} value={item.id}>
            <span className="me-1.5">{displayText(item.name)}</span>
            <Badge variant="secondary" aria-label={`${projectCounts.get(item.id) ?? 0} 个对话`}>{projectCounts.get(item.id) ?? 0}</Badge>
          </SelectItem>)}
          <SelectItem value="unassigned">未归类</SelectItem>
        </SelectContent>
      </Select>
      {project && <p className="mt-1.5 px-0.5 text-xs text-hp-text-secondary">
        {project.workspaces.length} 个工作目录{canStart && " · 新对话将归属此项目"}
      </p>}
    </div>}
    <h2 className="mx-3.5 mt-3.5 mb-1.5 text-xs font-semibold text-muted-foreground max-md:mx-4">最近对话</h2>
    <div className="conversation-list min-h-0 flex-1 overflow-auto px-2 py-0.5 [scrollbar-width:thin]"
      ref={list} onScroll={event => { scroll.current = event.currentTarget.scrollTop; }}>
      {filtered.length === 0 && <p className="mx-2 my-2 text-muted-foreground">
        {!state.capabilities ? "正在等待会话同步" : canRead ? "暂无对话" : "当前身份无法读取对话"}
      </p>}
      {filtered.map(conversation => {
        const id = conversation.conversation_id;
        const current = !state.selection.isDraftNew && state.selection.id === id;
        const name = displayText(conversation.name) || "未命名对话";
        const count = counts.get(id) ?? 0;
        const projectName = showProjects && projectFilter === "all" ? projectNameById(state, conversation.project_id) : undefined;
        return <div key={id} className="my-0.5 flex min-w-0 items-center rounded-md border border-transparent hover:bg-accent data-[current=true]:border-border data-[current=true]:bg-secondary"
          data-current={current}>
          {canWrite && renaming === id ? <RenameForm id={id} name={name} onClose={() => setRenaming(undefined)} /> : <>
            <Button variant="ghost" className="min-w-0 flex-1 justify-start gap-2.5 border-0 px-2 py-1.5 text-start text-foreground"
              onClick={() => onOpen(id)}
              disabled={!current && !ready(state)} aria-current={current ? "page" : undefined} title={name}>
              <MessageSquare size={15} className="text-muted-foreground" aria-hidden="true" />
              <span className="flex min-w-0 flex-1 flex-col">
                <strong className="truncate text-[13px] font-semibold max-md:text-base">{name}</strong>
                <span className="flex min-w-0 items-center gap-1.5">
                  <time className="shrink-0 text-[11px] text-muted-foreground max-md:text-[13px]"
                    dateTime={conversation.updated_at}>{relativeTimestamp(conversation.updated_at)}</time>
                  {projectName && <Badge variant="secondary" className="block min-w-0 truncate px-1" title={projectName}>{projectName}</Badge>}
                </span>
              </span>
              {count > 0 && <Badge variant="warning" aria-label={`已同步 ${count} 项待审批`}>{count}</Badge>}
            </Button>
            {canWrite && <Button variant="ghost" size="icon-sm"
              aria-label={`重命名 ${name}`} disabled={!ready(state)} onClick={() => setRenaming(id)}>
              <Pencil size={14} aria-hidden />
            </Button>}
          </>}
        </div>;
      })}
    </div>
    <div className="grid gap-2 border-t border-border px-2.5 pt-2.5 pb-2">
      {onSettings && <Button variant="quiet" className="justify-start" aria-haspopup="dialog" onClick={onSettings}>
        <Settings size={16} aria-hidden="true" />设置
      </Button>}
      <ConnectionStatus />
      <div className="flex min-w-0 items-center gap-1.5">
        <div className="flex min-w-0 flex-1 items-center gap-1.5 rounded-md border border-border bg-card px-1.5 py-1 text-card-foreground" aria-label="当前身份">
          <span className="truncate text-xs max-md:text-[13px]" title={displayText(state.label ?? "")}>{displayText(state.label ?? "")}</span>
          {state.capabilities && <Badge variant="secondary">{state.capabilities.identity.profile}</Badge>}
        </div>
        {!mobile && <ThemeButton />}
        <Button variant="ghost" size="icon-sm" aria-label="退出登录" title="退出登录"
          onClick={() => void sdk.disconnect().catch(error => onError(errorCode(error)))}><LogOut size={17} aria-hidden /></Button>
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

  return <form className="flex min-w-0 flex-1 flex-wrap items-center gap-1" onSubmit={rename} onKeyDown={event => {
    if (event.key === "Escape") { event.stopPropagation(); onClose(); }
  }}>
    <Input aria-label="对话标题" aria-invalid={Boolean(failure)} autoFocus value={value}
      className="w-0 flex-[1_1_54px] px-1.5 py-0.5" onChange={event => setValue(event.target.value)} required />
    <Button type="submit" variant="quiet" size="sm" className="px-1 text-xs" disabled={busy || !ready(state)}>保存</Button>
    <Button variant="quiet" size="sm" className="px-1 text-xs" onClick={onClose}>取消</Button>
    {failure && <span className="basis-full text-sm text-destructive" role="alert">{errorMessage(failure)}</span>}
  </form>;
}

const browserLabels = { disconnected: "已断开", connecting: "连接中", connected: "已连接", reconnecting: "重连中" };
const mindLabels = { disconnected: "未连接", negotiating: "协商中", reconciling: "同步中", ready: "已同步", reconnecting: "重连中" };

export function ConnectionStatus() {
  const { browserStatus, mindStatus, serverUrl } = useFaceState();
  return <div className="flex flex-wrap gap-x-2.5 gap-y-1 px-1 text-[11px] text-hp-text-secondary max-md:text-[13px]" aria-label="连接状态">
    {serverUrl && <span className="min-w-0 basis-full truncate" title={serverUrl}>{new URL(serverUrl).host}</span>}
    <span className="flex min-w-0 items-center gap-1.5"><ConnectionDot online={browserStatus === "connected"} />事件流 {browserLabels[browserStatus]}</span>
    <span className="flex min-w-0 items-center gap-1.5"><ConnectionDot online={mindStatus === "ready"} />Mind {mindLabels[mindStatus]}</span>
  </div>;
}

function ConnectionDot({ online }: { online: boolean }) {
  return <span aria-hidden className={cn("size-[7px] shrink-0 rounded-full", online ? "bg-hp-success" : "bg-hp-warning")} />;
}
