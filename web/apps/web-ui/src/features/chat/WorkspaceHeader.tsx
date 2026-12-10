import { Activity, ArrowLeft, Folder, Monitor, PanelLeft, Pencil } from "lucide-react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { RenameForm } from "../conversations/ConversationNav";
import { Slot } from "../../extensions/slots";
import { useFaceState } from "../../sdk/SDKProvider";
import { can, displayText, pendingApprovals, projectNameById, ready, securityModeLabel, supports } from "../../sdk/presentation";

export function WorkspaceHeader({ mobile, sidebar, activity, onBack, onSidebar, onActivity, onHands, handPickerOpen = false, draftProjectId, onOpenSettings }: {
  draftProjectId?: string;
  onOpenSettings: (section: "projects" | "security") => void;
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
  const projectId = supports(state, FaceFeature.Projects)
    ? (isDraftNew ? draftProjectId : state.conversationSettings[id]?.project_id ?? conversation?.project_id) : undefined;
  const projectName = projectNameById(state, projectId);
  const mode = isDraftNew ? state.projects.find(item => item.id === projectId)?.default_mode || state.workspaceSettings?.default_mode
    : state.conversationSettings[id]?.mode || conversation?.mode;
  const pillClass = "min-w-0 rounded-full border-hp-border-subtle bg-card px-2.5 text-xs font-normal text-hp-text-secondary hover:not-disabled:border-border hover:not-disabled:bg-hp-surface-hover hover:not-disabled:text-foreground";
  return <header className="group flex min-w-0 flex-[0_0_52px] items-center gap-1.5 border-b border-hp-border-subtle bg-hp-canvas px-3 text-foreground max-md:flex-[0_0_48px] max-md:gap-0.5 max-md:px-1.5"
    data-editing={editing}>
    <Button variant="ghost" size="icon" className="text-hp-text-secondary hover:not-disabled:text-foreground" onClick={mobile ? onBack : onSidebar}
      aria-label={mobile ? "返回最近对话" : sidebar ? "收起侧栏" : "展开侧栏"}
      aria-expanded={mobile ? undefined : sidebar}>
      {mobile ? <ArrowLeft size={18} aria-hidden /> : <PanelLeft size={18} aria-hidden />}
    </Button>
    <div className="flex min-w-0 flex-1 items-center gap-1 max-md:gap-0">
      {editing ? <RenameForm id={id} name={name} onClose={() => setRenaming(false)} /> : <>
        <h1 className="truncate text-[15px] font-semibold tracking-tight" title={name}>{name}</h1>
        {canRename && <Button variant="ghost" size="icon-sm" className="text-hp-text-muted hover:not-disabled:text-foreground" disabled={!ready(state)}
          aria-label="编辑对话标题" onClick={() => setRenaming(true)}><Pencil size={13} aria-hidden /></Button>}
      </>}
      <Slot name="conversation-header-role" context={{ conversationId: id, isDraft: isDraftNew }} />
    </div>
    {projectName && <Button size="sm" className={cn(pillClass, "max-w-[22%] shrink max-md:hidden")}
      title={projectName} aria-label={`项目 ${projectName}`} aria-haspopup="dialog" onClick={() => onOpenSettings("projects")}>
      <Folder size={13} className="text-hp-text-muted max-md:hidden" aria-hidden="true" /><span className="truncate">{projectName}</span>
    </Button>}
    {mode && <Button size="sm" className={cn(pillClass, "max-md:hidden",
      mode === "strict" ? "text-hp-success" : mode === "yolo" ? "text-hp-warning" : undefined)}
      aria-label={`安全模式 ${securityModeLabel(mode)}`} aria-haspopup="dialog" onClick={() => onOpenSettings("security")}>
      {securityModeLabel(mode)}
    </Button>}
    {hasHands && <Button size="sm" className={cn(pillClass,
      "max-w-[28%] shrink aria-expanded:border-border aria-expanded:bg-hp-surface-active aria-expanded:text-foreground max-md:gap-1 max-md:px-2 max-md:group-data-[editing=true]:hidden")}
      aria-haspopup="dialog" aria-expanded={handPickerOpen}
      onClick={event => onHands(event.currentTarget)}
      title={`设备 ${handLabel} · ${handStatus}`} aria-label={`设备 ${handLabel} · ${handStatus}`}>
      <Monitor size={14} className="text-hp-text-muted max-md:hidden" aria-hidden="true" /><span className="truncate">{handLabel}</span>
      {activeHand && <span aria-hidden className={cn("size-1.5 shrink-0 rounded-full", online ? "bg-hp-success" : "bg-hp-warning")} />}
    </Button>}
    <Button size="sm" className={cn(pillClass,
      "aria-expanded:border-hp-accent/30 aria-expanded:bg-hp-accent-soft aria-expanded:text-hp-accent-text max-md:gap-1 max-md:px-2 max-md:group-data-[editing=true]:hidden")}
      aria-expanded={activity} onClick={onActivity}>
      <Activity size={14} aria-hidden="true" /><span>活动</span>
      {count > 0 && <Badge variant="warning" aria-label={`${count} 项待审批`}>{count}</Badge>}
    </Button>
  </header>;
}
