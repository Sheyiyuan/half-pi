import { FaceFeature } from "@half-pi/face-web-sdk";
import { Check, Folder, FolderGit2, Monitor, Settings, X } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogPortal } from "@/components/ui/dialog";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorMessage, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { HandsView } from "./HandsView";
import { SandboxBadge } from "./SandboxBadge";
import {
  listHandWorkspaces,
  listProjectWorkspaces,
  resolveActiveWorkspace,
  resolveConversationProjectId,
  useHiddenDefaultWorkspaces,
  type HandWorkspaceEntry,
  type ProjectWorkspaceEntry,
} from "./workspaceModel";

export interface WorkspacePickerSheetProps {
  mobile: boolean;
  anchor: HTMLElement | null;
  onClose: () => void;
  draftProjectId?: string;
  onSelectDraftProject?: (projectId?: string) => void;
  draftHandId?: string;
  onSelectDraftHand?: (handId?: string) => void;
  onOpenProjects?: () => void;
  onOpenHands?: () => void;
}

export function WorkspacePickerSheet({
  mobile,
  anchor,
  onClose,
  draftProjectId,
  onSelectDraftProject,
  draftHandId,
  onSelectDraftHand,
  onOpenProjects,
  onOpenHands,
}: WorkspacePickerSheetProps) {
  const [browse, setBrowse] = useState(false);
  const container = anchor?.closest<HTMLElement>(".workbench");
  const onOpenChange = (open: boolean) => { if (!open) onClose(); };
  const restoreFocus = (event: Event) => {
    if (anchor?.isConnected) {
      event.preventDefault();
      anchor.focus({ preventScroll: true });
    }
  };
  const handleSelected = () => {
    if (anchor?.isConnected) anchor.focus({ preventScroll: true });
    onClose();
  };
  const handleOpenProjects = onOpenProjects ? () => {
    if (anchor?.isConnected) anchor.focus({ preventScroll: true });
    onClose();
    onOpenProjects();
  } : undefined;
  const handleOpenHands = onOpenHands ? () => {
    if (anchor?.isConnected) anchor.focus({ preventScroll: true });
    onClose();
    onOpenHands();
  } : undefined;

  const panelClass = "overflow-hidden [&>.activity-panel]:border-0 [&>.activity-panel]:bg-popover";
  const body = browse
    ? <HandsView onClose={onClose} onBack={() => setBrowse(false)} onManageHands={handleOpenHands} />
    : <WorkspacePickerView
        onClose={onClose}
        onSelected={handleSelected}
        onBrowse={() => setBrowse(true)}
        onOpenProjects={handleOpenProjects}
        onOpenHands={handleOpenHands}
        draftProjectId={draftProjectId}
        onSelectDraftProject={onSelectDraftProject}
        draftHandId={draftHandId}
        onSelectDraftHand={onSelectDraftHand}
      />;

  if (mobile) {
    return <Sheet open onOpenChange={onOpenChange}>
      <SheetContent side="bottom" aria-label={browse ? "设备" : "切换工作区"} container={container}
        className={panelClass} onCloseAutoFocus={restoreFocus}>
        {body}
      </SheetContent>
    </Sheet>;
  }

  const bounds = anchor?.getBoundingClientRect();
  return <Dialog open modal={false} onOpenChange={onOpenChange}>
    <DialogPortal container={container}>
      <div className="fixed inset-0 z-40 bg-transparent" aria-hidden="true" />
    </DialogPortal>
    <DialogContent aria-label={browse ? "设备" : "切换工作区"} container={container} showOverlay={false} onCloseAutoFocus={restoreFocus}
      className={cn("right-3 top-[58px] left-auto flex w-[min(412px,calc(100%-24px))] flex-col translate-x-0 translate-y-0 p-0", panelClass)}
      style={bounds ? {
        top: bounds.bottom + 6,
        right: Math.max(12, window.innerWidth - bounds.right),
        maxHeight: `min(85dvh, calc(100dvh - ${bounds.bottom + 18}px))`,
      } : undefined}>
      {body}
    </DialogContent>
  </Dialog>;
}

export const HandPickerSheet = WorkspacePickerSheet;

function WorkspacePickerView({
  onClose,
  onSelected,
  onBrowse,
  onOpenProjects,
  onOpenHands,
  draftProjectId,
  onSelectDraftProject,
  draftHandId,
  onSelectDraftHand,
}: {
  onClose: () => void;
  onSelected: () => void;
  onBrowse: () => void;
  onOpenProjects?: () => void;
  onOpenHands?: () => void;
  draftProjectId?: string;
  onSelectDraftProject?: (projectId?: string) => void;
  draftHandId?: string;
  onSelectDraftHand?: (handId?: string) => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const selection = useOperation();
  const { hiddenHandIds } = useHiddenDefaultWorkspaces(state);
  const { id, isDraftNew } = state.selection;
  const conversationId = isDraftNew ? undefined : id;
  const allowed = can(state, "face:hands:read");
  const canWriteSessions = can(state, "face:sessions:write");
  const draftSelectHandAllowed = Boolean(allowed && canWriteSessions && supports(state, FaceFeature.HandSelection));
  const selectHandAllowed = Boolean(conversationId && draftSelectHandAllowed);
  const canSyncProject = Boolean(
    conversationId && canWriteSessions && can(state, "face:chat") &&
    supports(state, FaceFeature.Projects) && supports(state, FaceFeature.Models),
  );
  const currentHand = allowed && conversationId
    ? state.conversations.find(item => item.conversation_id === conversationId)?.active_hand
    : undefined;
  const currentProjectId = resolveConversationProjectId(state, draftProjectId);
  const currentWorkspaceDir = conversationId ? state.conversationSettings[conversationId]?.active_workspace_dir || "" : "";
  const active = resolveActiveWorkspace(state, { draftProjectId, draftHandId });
  const projectWorkspaces = listProjectWorkspaces(state);
  const handWorkspaces = listHandWorkspaces(state, { hiddenHandIds });
  const switching = Boolean(conversationId && state.handSelections[conversationId]) || selection.busy;
  const usable = ready(state);

  function selectProjectWorkspace(entry: ProjectWorkspaceEntry) {
    if (isDraftNew) {
      onSelectDraftProject?.(entry.projectId);
      onSelected();
      return;
    }
    if (!conversationId) return;
    const targetHand = entry.targetHandId;
    const targetDir = entry.targetWorkDir ?? "";
    void selection.run(async () => {
      if (targetHand !== currentHand && selectHandAllowed && state.hands[targetHand]?.connected === true) {
        await sdk.hands.select(conversationId, targetHand);
      }
      if (canSyncProject && (currentProjectId !== entry.projectId || currentWorkspaceDir !== targetDir)) {
        await sdk.models.setConversationSettings(conversationId, {
          project_id: entry.projectId,
          active_workspace_dir: targetDir,
        });
      }
      return true;
    }, code => code === "busy"
      ? "对话正在运行，当前工作区已保留。请在回复结束后切换。"
      : errorMessage(code)).then(ok => {
      if (ok) onSelected();
    });
  }

  function selectHandWorkspace(entry: HandWorkspaceEntry) {
    if (isDraftNew) {
      if (!draftSelectHandAllowed || !entry.online || !onSelectDraftHand) return;
      onSelectDraftHand(entry.handId);
      onSelected();
      return;
    }
    if (!conversationId) return;
    void selection.run(async () => {
      if (entry.handId !== currentHand) {
        await sdk.hands.select(conversationId, entry.handId);
      }
      if (canSyncProject && (currentProjectId || currentWorkspaceDir)) {
        await sdk.models.setConversationSettings(conversationId, {
          ...(currentProjectId ? { project_id: "" } : {}),
          ...(currentWorkspaceDir ? { active_workspace_dir: "" } : {}),
        });
      }
      return true;
    }, code => code === "busy"
      ? "对话正在运行，当前工作区已保留。请在回复结束后切换。"
      : errorMessage(code)).then(ok => {
      if (ok) onSelected();
    });
  }

  const currentSummary = active.kind === "project"
    ? `${active.projectName} · ${displayText(active.handId ?? "")}${active.workDir ? ` (${active.workDir})` : ""}`
    : active.kind === "hand"
      ? `${active.primaryLabel} · ${active.workDir ?? active.secondaryHint ?? "默认工作目录"}`
      : "未选择";

  return <section className="activity-panel" aria-label="快速切换工作区">
    <header className="panel-header">
      <h2 tabIndex={-1} data-initial-focus>
        <FolderGit2 size={18} className="text-hp-accent-text" aria-hidden="true" />切换工作区
      </h2>
      <Button variant="quiet" size="icon-sm" onClick={onClose} aria-label="关闭工作区面板">
        <X size={17} aria-hidden="true" />
      </Button>
    </header>
    <div className="panel-body grid gap-3">
      <p className="min-w-0 truncate text-xs text-hp-text-secondary" title={currentSummary}>
        当前工作区：<span className="font-medium text-foreground">{currentSummary}</span>
      </p>
      {switching && <p role="status" className="rounded-lg bg-hp-accent-soft px-2.5 py-1.5 text-xs text-hp-accent-text">
        等待 Mind 确认工作区切换…
      </p>}
      {selection.issue && <p className="form-error rounded-lg bg-hp-danger-soft px-2.5 py-1.5 text-xs" role="status">
        {selection.issue}
      </p>}

      {projectWorkspaces.length > 0 && <div className="grid min-w-0 gap-1.5">
        <h3 className="!mt-0 px-0.5 text-[11px] font-semibold tracking-wide text-hp-text-muted">项目工作区</h3>
        <ul aria-label="项目工作区" className="m-0 grid list-none gap-1.5 p-0">
          {projectWorkspaces.map(entry => {
            const isCurrent = active.kind === "project" && active.projectId === entry.projectId;
            const handSwitchable = entry.targetHandId === currentHand
              ? Boolean(canSyncProject || currentProjectId === entry.projectId)
              : Boolean(selectHandAllowed && entry.hasOnlineHand);
            const selectable = !isCurrent && (isDraftNew ? Boolean(onSelectDraftProject) : handSwitchable);
            const statusText = entry.distinctHandCount > 1
              ? (entry.onlineHandCount === 0 ? "离线" : `${entry.onlineHandCount}/${entry.distinctHandCount} 在线`)
              : (entry.hasOnlineHand ? "在线" : "离线");
            const statusVariant = entry.onlineHandCount === 0
              ? "warning"
              : entry.onlineHandCount === entry.distinctHandCount
                ? "success"
                : "secondary";

            return <li key={entry.projectId} className="min-w-0">
              <WorkspaceEntryRow
                selectable={selectable}
                current={isCurrent}
                disabled={!usable || switching}
                ariaLabel={`切换到项目工作区 ${entry.projectName}`}
                onSelect={() => selectProjectWorkspace(entry)}
              >
                <FolderGit2 size={15} className={cn("mt-0.5 shrink-0", isCurrent ? "text-hp-accent-text" : "text-hp-text-secondary")} aria-hidden="true" />
                <span className="grid min-w-0 flex-1 gap-1.5">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <strong className="min-w-0 truncate text-[13px] font-semibold text-foreground">{entry.projectName}</strong>
                    <Badge variant={statusVariant} className="ms-auto shrink-0">
                      {statusText}
                    </Badge>
                    {isCurrent && <Check size={14} className="shrink-0 text-hp-accent-text" aria-hidden="true" />}
                  </span>
                  <span className="flex min-w-0 flex-wrap items-center gap-1">
                    {entry.bindings.map(binding => {
                      const safeHand = displayText(binding.handId);
                      return <span key={binding.key}
                        className="inline-flex max-w-full min-w-0 items-center gap-1 rounded-md border border-hp-border-subtle bg-hp-sidebar px-1.5 py-0.5 text-[11px]">
                        <span aria-label={binding.online ? "在线" : "离线"}
                          title={`${safeHand} · ${binding.online ? "在线" : "离线"}`}
                          className={cn("size-1.5 shrink-0 rounded-full", binding.online ? "bg-hp-success" : "bg-hp-warning")} />
                        <span className="shrink-0 font-medium text-foreground">{safeHand}</span>
                        {binding.isDefault && <span className="shrink-0 rounded bg-hp-accent-soft px-1 text-[9.5px] font-semibold text-hp-accent-text">
                          默认
                        </span>}
                        {binding.workDir && <code className="min-w-0 truncate font-mono text-[10.5px] text-hp-text-secondary" title={binding.workDir}>
                          {binding.workDir}
                        </code>}
                        {binding.label && <span className="shrink-0 text-[10px] text-hp-text-muted">[{binding.label}]</span>}
                      </span>;
                    })}
                  </span>
                  {isCurrent && <span className="text-[11px] font-medium text-hp-accent-text">当前工作区</span>}
                </span>
              </WorkspaceEntryRow>
            </li>;
          })}
        </ul>
      </div>}

      <div className="grid min-w-0 gap-1.5">
        <h3 className="!mt-0 px-0.5 text-[11px] font-semibold tracking-wide text-hp-text-muted">设备默认工作区</h3>
        {!handWorkspaces.length ? <p className="panel-empty rounded-lg border border-dashed border-hp-border-subtle">
          {allowed ? "暂无已同步设备。" : "当前身份没有查看设备的权限。"}
        </p> : <ul aria-label="设备默认工作区" className="m-0 grid list-none gap-1.5 p-0">
          {handWorkspaces.map(entry => {
            const safeHand = displayText(entry.handId);
            const isCurrent = active.kind === "hand" && active.handId === entry.handId;
            const isProjectUnderlyingHand = active.kind === "project" &&
              (entry.handId === currentHand || entry.handId === active.handId);
            const selectable = isDraftNew
              ? Boolean(draftSelectHandAllowed && entry.online && onSelectDraftHand)
              : entry.handId !== currentHand
                ? Boolean(selectHandAllowed && entry.online)
                : Boolean(active.kind === "project" && canSyncProject);
            return <li key={entry.handId} className="min-w-0">
              <WorkspaceEntryRow
                selectable={!isCurrent && selectable}
                current={isCurrent}
                disabled={!usable || switching}
                ariaLabel={`切换到 ${safeHand}`}
                onSelect={() => selectHandWorkspace(entry)}
              >
                <Monitor size={15} className={cn("mt-0.5 shrink-0", isCurrent ? "text-hp-accent-text" : "text-hp-text-secondary")} aria-hidden="true" />
                <span className="grid min-w-0 flex-1 gap-0.5">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <strong className="min-w-0 truncate text-[13px] font-semibold text-foreground">{safeHand}</strong>
                    <Badge variant={entry.online ? "success" : "warning"} className="ms-auto shrink-0">
                      {entry.online ? "在线" : "离线"}
                    </Badge>
                    {isCurrent && <Check size={14} className="shrink-0 text-hp-accent-text" aria-hidden="true" />}
                  </span>
                  <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11.5px] text-hp-text-secondary">
                    <code className="max-w-full min-w-0 truncate rounded bg-hp-code px-1 py-0.5 text-[11px] text-hp-text-secondary"
                      title={entry.workDir ?? "默认工作目录"}>
                      {entry.workDir ?? "默认工作目录"}
                    </code>
                    {entry.osArch && <>
                      <span aria-hidden="true">·</span>
                      <span className="shrink-0">{entry.osArch}</span>
                    </>}
                    {entry.sandbox && <SandboxBadge sandbox={entry.sandbox} />}
                    {isCurrent && <span className="shrink-0 font-medium text-hp-accent-text">· 当前工作区</span>}
                    {isProjectUnderlyingHand && !selectable && <span className="shrink-0 text-hp-text-muted">· 当前设备</span>}
                  </span>
                </span>
              </WorkspaceEntryRow>
            </li>;
          })}
        </ul>}
      </div>
    </div>
    <footer className="flex shrink-0 flex-wrap items-center justify-between gap-1.5 border-t border-border px-3 py-2">
      <div className="flex flex-wrap items-center gap-1">
        {onOpenProjects && <Button variant="quiet" size="sm" className="gap-1.5 text-xs" onClick={onOpenProjects}>
          <Folder size={13.5} aria-hidden="true" />管理项目与工作区
        </Button>}
        {onOpenHands && <Button variant="quiet" size="sm" className="gap-1.5 text-xs" onClick={onOpenHands}>
          <Settings size={13.5} aria-hidden="true" />管理设备
        </Button>}
      </div>
      <Button variant="quiet" size="sm" className="ms-auto gap-1.5 text-xs" onClick={onBrowse}>
        <Monitor size={13.5} aria-hidden="true" />查看全部设备
      </Button>
    </footer>
  </section>;
}

function WorkspaceEntryRow({
  selectable,
  current,
  disabled,
  ariaLabel,
  onSelect,
  children,
}: {
  selectable: boolean;
  current: boolean;
  disabled: boolean;
  ariaLabel: string;
  onSelect: () => void;
  children: ReactNode;
}) {
  const baseClass = cn(
    "flex w-full min-w-0 items-start gap-2.5 rounded-lg border px-2.5 py-2 text-start transition-colors",
    current
      ? "border-hp-accent/40 bg-hp-accent-soft/45"
      : "border-border bg-card",
  );
  if (selectable) {
    return <button
      type="button"
      aria-label={ariaLabel}
      disabled={disabled}
      onClick={onSelect}
      className={cn(
        baseClass,
        "hover:not-disabled:border-hp-border-strong hover:not-disabled:bg-hp-surface-hover focus-visible:outline-none focus-visible:shadow-[var(--hp-focus-ring)]",
      )}
    >
      {children}
    </button>;
  }
  return <div aria-current={current ? "true" : undefined} className={baseClass}>
    {children}
  </div>;
}
