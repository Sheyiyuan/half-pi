import { Ban, Check, ChevronRight, CircleAlert, Wrench } from "lucide-react";
import { useId, type ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { ToolOutcome } from "@/features/tools/toolOutcome";
import { cn } from "@/lib/utils";
import { useUIPrefs } from "../../sdk/uiPrefs";
import { displayText } from "../../sdk/presentation";

export function ToolCallCardFrame({ children, className, id }: { children: ReactNode; className?: string; id?: string }) {
  return <div id={id} className={cn(
    "relative z-10 grid min-w-0 gap-3 rounded-lg border border-border bg-card p-3 text-card-foreground shadow-xs wrap-anywhere",
    className,
  )}>{children}</div>;
}

export function ToolCallShell({
  name, preview, complete, success, outcome, duration, hasWarnings, expanded,
  connectBottom = false, onToggle, overlay, attachments, children,
}: {
  name: string;
  preview?: string;
  complete: boolean;
  success?: boolean;
  outcome?: ToolOutcome;
  duration?: number;
  hasWarnings: boolean;
  expanded: boolean;
  connectBottom?: boolean;
  onToggle: () => void;
  overlay?: (detail: ReactNode) => ReactNode;
  attachments?: ReactNode;
  children: ReactNode;
}) {
  const { prefs: { toolDisplay } } = useUIPrefs();
  const compact = toolDisplay === "compact";
  const detailId = useId();
  const safeName = displayText(name);
  const resolvedOutcome: ToolOutcome = outcome ?? (!complete ? "running" : success === false ? "failed" : "succeeded");
  const isError = resolvedOutcome === "failed" || resolvedOutcome === "rejected";
  const StatusIcon = resolvedOutcome === "running"
    ? Wrench
    : resolvedOutcome === "succeeded"
      ? Check
      : resolvedOutcome === "rejected"
        ? Ban
        : CircleAlert;
  const statusLabel = resolvedOutcome === "running"
    ? "执行中"
    : resolvedOutcome === "succeeded"
      ? "已完成"
      : resolvedOutcome === "rejected"
        ? "已拒绝"
        : "失败";
  const detail = expanded ? <ToolCallCardFrame id={detailId}>{children}</ToolCallCardFrame> : null;

  return <div className="relative grid min-w-0 gap-1.5">
    {!compact && connectBottom && <span aria-hidden="true"
      className="pointer-events-none absolute top-3.5 -bottom-1.5 start-4 z-0 w-px bg-border" />}
    <Button variant="default" size="sm" className={cn(
      "group relative z-10 max-w-full justify-self-start overflow-hidden border-hp-border-subtle bg-card px-2.5 py-1 text-xs font-normal text-hp-text-secondary shadow-xs hover:not-disabled:border-border hover:not-disabled:bg-hp-surface-hover aria-expanded:border-border aria-expanded:bg-hp-surface-hover",
      resolvedOutcome === "running" && "border-hp-accent/35",
      isError && "border-hp-danger/40 bg-hp-danger-soft",
      compact && "min-h-6 gap-1 rounded-full px-2.5 py-0",
    )}
      aria-expanded={expanded} aria-controls={expanded ? detailId : undefined} onClick={onToggle}>
      <StatusIcon size={13} aria-hidden="true" className={cn(
        resolvedOutcome === "running" ? "text-hp-accent motion-safe:animate-[thinking-pulse_1.4s_ease-in-out_infinite_alternate]" :
          resolvedOutcome === "succeeded" ? "text-hp-success" : "text-hp-danger",
      )} />
      <code className="max-w-[26ch] shrink-0 truncate font-mono text-xs font-medium text-foreground" title={safeName}>{safeName}</code>
      {!compact && preview && <span className="tool-preview max-w-[42ch] min-w-0 truncate font-mono text-[11.5px] text-hp-text-secondary max-sm:max-w-[18ch]" title={displayText(preview)}>{displayText(preview)}</span>}
      <span aria-hidden="true" className="text-hp-text-muted">·</span><span className={isError ? "font-medium text-hp-danger" : "text-hp-text-muted"}>{statusLabel}</span>
      {duration !== undefined && duration >= 0 && <><span aria-hidden="true" className="text-hp-text-muted">·</span><span className="tabular-nums text-hp-text-muted">{duration} ms</span></>}
      {hasWarnings && <Badge variant="warning" title="有扫描提示" aria-label="有扫描提示">!</Badge>}
      <ChevronRight size={13} aria-hidden="true" className="ms-0.5 text-hp-text-muted motion-safe:transition-transform group-aria-expanded:rotate-90" />
    </Button>
    {detail && (overlay ? overlay(detail) : detail)}
    {attachments}
  </div>;
}
