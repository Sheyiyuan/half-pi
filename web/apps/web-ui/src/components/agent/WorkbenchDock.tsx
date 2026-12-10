import { ClipboardList, MessageSquare, Monitor, Settings } from "lucide-react";
import { useState, type CSSProperties, type ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetTitle } from "@/components/ui/sheet";
import { cn } from "@/lib/utils";

export type MobileTab = "conversations" | "pending" | "hands";

const mobileTabs = [
  { id: "conversations", label: "对话", Icon: MessageSquare },
  { id: "pending", label: "待处理", Icon: ClipboardList },
  { id: "hands", label: "设备", Icon: Monitor },
] as const;

export function WorkbenchDock({ layout, keyboard, height, top, sidebar, workspace, activity, onCloseActivity, preview, onClosePreview,
  mobileTab, onMobileTab, pendingCount, onSettings, children }: {
  layout: "wide" | "medium" | "mobile";
  keyboard: boolean;
  height: number;
  top: number;
  sidebar?: ReactNode;
  workspace: ReactNode;
  activity?: ReactNode;
  onCloseActivity: () => void;
  preview?: ReactNode;
  onClosePreview?: () => void;
  mobileTab: MobileTab;
  onMobileTab: (tab: MobileTab) => void;
  pendingCount: number;
  onSettings?: () => void;
  children?: ReactNode;
}) {
  const [portal, setPortal] = useState<HTMLDivElement | null>(null);
  const mobile = layout === "mobile";
  const wide = layout === "wide";
  const previewOpen = Boolean(preview);
  const dockedPreview = wide && previewOpen;
  const dockedActivity = wide && Boolean(activity) && !previewOpen;
  const columns = dockedPreview
    ? (sidebar ? "grid-cols-[248px_minmax(360px,1fr)_clamp(420px,42vw,680px)]" : "grid-cols-[minmax(360px,1fr)_clamp(420px,42vw,680px)]")
    : dockedActivity
      ? (sidebar ? "grid-cols-[248px_minmax(0,1fr)_352px]" : "grid-cols-[minmax(0,1fr)_352px]")
      : (sidebar ? "grid-cols-[248px_minmax(0,1fr)]" : "grid-cols-1");
  const drawerClass = "bottom-auto top-[var(--hp-viewport-top,0px)] h-[var(--hp-viewport-height,100dvh)] overflow-hidden";
  const mobileDrawerClass = "w-full border-s-0 pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]";
  const style = {
    "--hp-viewport-height": `${height}px`,
    "--hp-viewport-top": `${keyboard ? top : 0}px`,
  } as CSSProperties;

  return <div ref={setPortal} data-layout={layout} data-keyboard={keyboard} style={style}
    className={cn("workbench flex h-[var(--hp-viewport-height,100dvh)] flex-col overflow-hidden bg-hp-canvas text-foreground",
      mobile && "fixed inset-x-0 top-[var(--hp-viewport-top,0px)]")}>
    <div data-sidebar={Boolean(sidebar)} data-activity={dockedActivity} data-preview={dockedPreview}
      className={cn("grid min-h-0 flex-1", columns, mobile && "pt-[env(safe-area-inset-top)]")}>
      {sidebar}
      <main className="flex min-h-0 min-w-0 flex-col">{workspace}</main>
      {wide && activity && <div hidden={previewOpen} className={cn("min-h-0 min-w-0", previewOpen ? "hidden" : "flex")}>{activity}</div>}
      {dockedPreview && <aside aria-label="文件预览" className="flex min-h-0 min-w-0 border-s border-border">{preview}</aside>}
    </div>
    {mobile && !keyboard && <nav aria-label="工作台导航" className={cn(
      "grid h-[calc(56px+env(safe-area-inset-bottom))] shrink-0 border-t border-border bg-card pb-[env(safe-area-inset-bottom)]",
      onSettings ? "grid-cols-4" : "grid-cols-3",
    )}>
      {mobileTabs.map(({ id, label, Icon }) => <Button key={id} variant="quiet"
        className="min-w-0 flex-col gap-0.5 rounded-none px-0 text-xs aria-[current=page]:bg-hp-accent-soft aria-[current=page]:text-hp-accent-text"
        aria-current={mobileTab === id ? "page" : undefined} onClick={() => onMobileTab(id)}>
        <span className="relative flex">
          <Icon size={19} aria-hidden="true" />
          {id === "pending" && pendingCount > 0 && <Badge variant="warning" className="absolute -top-1 start-3.5">{pendingCount}</Badge>}
        </span>{label}
      </Button>)}
      {onSettings && <Button variant="quiet" className="min-w-0 flex-col gap-0.5 rounded-none px-0 text-xs"
        aria-haspopup="dialog" onClick={onSettings}><Settings size={19} aria-hidden="true" />设置</Button>}
    </nav>}
    {children}
    {!wide && activity && portal && <Sheet open onOpenChange={open => { if (!open) onCloseActivity(); }}>
      <SheetContent side="right" container={portal} aria-label="会话活动" aria-describedby={undefined}
        className={cn(drawerClass, mobile && mobileDrawerClass)}>
        <SheetTitle className="sr-only">会话活动</SheetTitle>
        {activity}
      </SheetContent>
    </Sheet>}
    {!wide && previewOpen && portal && <Sheet open onOpenChange={open => { if (!open) onClosePreview?.(); }}>
      <SheetContent side="right" container={portal} aria-label="文件预览" aria-describedby={undefined}
        className={cn(drawerClass, mobile
          ? cn(mobileDrawerClass, "pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)]")
          : "w-[min(680px,85vw)]")}>
        <SheetTitle className="sr-only">文件预览</SheetTitle>
        {preview}
      </SheetContent>
    </Sheet>}
  </div>;
}
