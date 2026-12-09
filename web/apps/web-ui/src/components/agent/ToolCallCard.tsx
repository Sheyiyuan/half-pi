import { Check, ChevronRight, CircleAlert, Wrench } from "lucide-react";
import { useId, type ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useUIPrefs } from "../../sdk/uiPrefs";
import { displayText } from "../../sdk/presentation";

export function ToolCallCardFrame({ children, className, id }: { children: ReactNode; className?: string; id?: string }) {
  return <div id={id} className={cn(
    "grid min-w-0 gap-2.5 rounded-md border border-border bg-card p-2.5 text-card-foreground shadow-xs wrap-anywhere",
    className,
  )}>{children}</div>;
}

export function ToolCallShell({ name, preview, complete, success, duration, hasWarnings, expanded, onToggle, overlay, children }: {
  name: string;
  preview?: string;
  complete: boolean;
  success?: boolean;
  duration?: number;
  hasWarnings: boolean;
  expanded: boolean;
  onToggle: () => void;
  overlay?: (detail: ReactNode) => ReactNode;
  children: ReactNode;
}) {
  const { prefs: { toolDisplay } } = useUIPrefs();
  const compact = toolDisplay === "compact";
  const detailId = useId();
  const safeName = displayText(name);
  const StatusIcon = complete ? success ? Check : CircleAlert : Wrench;
  const detail = expanded ? <ToolCallCardFrame id={detailId}>{children}</ToolCallCardFrame> : null;

  return <div className="grid min-w-0 gap-1.5">
    <Button variant="secondary" size="sm" className={cn("group max-w-full justify-self-start overflow-hidden border-border text-xs",
      compact && "min-h-6 gap-1 rounded-full px-2 py-0")}
      aria-expanded={expanded} aria-controls={expanded ? detailId : undefined} onClick={onToggle}>
      <ChevronRight size={14} aria-hidden="true" className="motion-safe:transition-transform group-aria-expanded:rotate-90" />
      <StatusIcon size={14} aria-hidden="true" className={complete ? success ? "text-hp-success" : "text-hp-danger" : "text-hp-text-secondary"} />
      <code className="min-w-0 truncate font-mono font-semibold" title={safeName}>{safeName}</code>
      {!compact && preview && <span className="tool-preview max-w-[17ch] min-w-0 truncate text-hp-text-secondary" title={displayText(preview)}>{displayText(preview)}</span>}
      <span aria-hidden="true">·</span><span>{complete ? success ? "已完成" : "失败" : "执行中"}</span>
      {duration !== undefined && duration >= 0 && <><span aria-hidden="true">·</span><span className="tabular-nums">{duration} ms</span></>}
      {hasWarnings && <Badge variant="warning" title="有扫描提示" aria-label="有扫描提示">!</Badge>}
    </Button>
    {detail && (overlay ? overlay(detail) : detail)}
  </div>;
}
