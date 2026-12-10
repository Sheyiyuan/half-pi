import { useRef, useState } from "react";
import type { FaceSessionUsage, FaceUsage } from "@half-pi/face-web-sdk";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import { cacheHitPercent, formatTokenCount } from "@/sdk/presentation";

export function CacheUsagePill({ usage, contextWindow = usage.last_turn.context_window ?? 0, onOpenUsage }: {
  usage: FaceSessionUsage;
  contextWindow?: number;
  onOpenUsage?: () => void;
}) {
  const [open, setOpen] = useState(false);
  const openSettings = useRef(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const hit = cacheHitPercent(usage.last_turn.cache_read_tokens, usage.last_turn.input_tokens);
  const tone = hit >= 70 ? "text-hp-success bg-hp-success-soft border-hp-success/30" :
    hit >= 30 ? "text-hp-text-secondary bg-secondary border-border" : "text-hp-text-muted bg-hp-sidebar border-border";

  return <Popover open={open} onOpenChange={setOpen}>
    <PopoverTrigger asChild>
      <Button ref={trigger} size="sm" className={cn("min-h-7 rounded-full px-2.5 py-0.5 text-xs font-normal tabular-nums", tone)}>
        缓存 {formatPercent(hit)} · {formatTokenCount(usage.last_turn.input_tokens)}
        {contextWindow > 0 && ` / ${formatTokenCount(contextWindow)}`}
      </Button>
    </PopoverTrigger>
    <PopoverContent align="end" side="top" aria-label="缓存与上下文" className="grid gap-3"
      onCloseAutoFocus={event => {
        if (!openSettings.current) return;
        event.preventDefault();
        openSettings.current = false;
        trigger.current?.focus({ preventScroll: true });
        onOpenUsage?.();
      }}>
      <UsageBreakdown usage={usage} contextWindow={contextWindow} />
      {onOpenUsage && <Button variant="quiet" size="sm" className="justify-self-end" onClick={() => {
        openSettings.current = true;
        setOpen(false);
      }}>查看用量详情</Button>}
    </PopoverContent>
  </Popover>;
}

export function UsageBreakdown({ usage, contextWindow = usage.last_turn.context_window ?? 0, showHitProgress = false }: {
  usage: FaceSessionUsage;
  contextWindow?: number;
  showHitProgress?: boolean;
}) {
  const latest = usage.last_turn;
  return <div className="grid min-w-0 gap-3 tabular-nums">
    {showHitProgress && <UsageProgress label="实时缓存命中率"
      value={cacheHitPercent(latest.cache_read_tokens, latest.input_tokens)} />}
    <div className={cn("grid gap-3", showHitProgress && "sm:grid-cols-2")}>
      <UsageMetrics title="本轮（最新响应）" usage={latest} />
      <UsageMetrics title={`会话累计（${usage.turns} 轮）`} usage={usage.cumulative} total />
    </div>
    {contextWindow > 0 && <UsageProgress label="上下文占用" value={100 * latest.input_tokens / contextWindow}
      detail={`${formatTokenCount(latest.input_tokens)} / ${formatTokenCount(contextWindow)}`} />}
  </div>;
}

function UsageMetrics({ title, usage, total }: { title: string; usage: FaceUsage; total?: boolean }) {
  const count = (tokens: number) => tokens.toLocaleString("zh-CN");
  const prefix = total ? "总" : "";
  const cacheWrite = usage.cache_write_tokens ?? 0;
  const hit = formatPercent(cacheHitPercent(usage.cache_read_tokens, usage.input_tokens));
  return <section className="grid gap-1 rounded-md border border-border bg-card p-2.5">
    <h3 className="text-sm font-semibold">{title}</h3>
    <dl className="grid gap-1 text-xs [&>div]:flex [&>div]:justify-between [&>div]:gap-1.5 [&_dt]:text-hp-text-secondary">
      <div><dt>{prefix}输入</dt><dd>{count(usage.input_tokens)} Token</dd></div>
      <div><dt>{prefix}缓存命中</dt><dd>{count(usage.cache_read_tokens)} Token ({hit})</dd></div>
      {cacheWrite > 0 && <div><dt>{prefix}缓存写入</dt><dd>{count(cacheWrite)} Token</dd></div>}
      <div><dt>{prefix}输出</dt><dd>{count(usage.output_tokens)} Token</dd></div>
    </dl>
  </section>;
}

function formatPercent(value: number) {
  return `${Math.round(value)}%`;
}

function UsageProgress({ label, value, detail }: { label: string; value: number; detail?: string }) {
  return <div className="grid gap-1.5">
    <div className="flex flex-wrap items-center justify-between gap-1.5 text-xs">
      <span className="font-medium">{label}</span>
      <span className="text-hp-text-secondary">{detail && `${detail} · `}{formatPercent(value)}</span>
    </div>
    <div role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100}
      aria-valuenow={Math.min(100, Math.round(value))} aria-valuetext={formatPercent(value)}
      className="h-1.5 overflow-hidden rounded-full bg-secondary">
      <div style={{ width: `${Math.min(100, value)}%` }} className="h-full rounded-full bg-hp-accent" />
    </div>
  </div>;
}
