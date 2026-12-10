import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { ChevronRight, CircleAlert, Layers } from "lucide-react";
import { memo, useId, useState, type RefObject } from "react";
import { ThinkingBlock } from "./ThinkingBlock";
import type { ProcessRow, ProcessStep } from "./timelineRows";
import { SafeMarkdown } from "../../components/SafeMarkdown";
import { ToolCallCard } from "../tools/ToolCallCard";

export interface TurnProcessToolProps {
  conversationId: string;
  mobile: boolean;
  scrollContainer: RefObject<HTMLDivElement | null>;
  onRun?: (runId: string) => void;
  onDetailChange: (open: boolean) => void;
}

function isToolStep(step?: ProcessStep): boolean {
  return step?.kind === "tool" || step?.kind === "liveTool";
}

function processSummary(row: ProcessRow): string {
  const prefix = row.complete ? "执行过程" : "正在执行";
  const count = `${row.steps.length} 步`;
  if (row.toolCount === 0) return `${prefix} · ${count}`;
  const rejected = (row.rejectedToolCount ?? 0) > 0 ? `，${row.rejectedToolCount} 次已拒绝` : "";
  const failure = row.failedToolCount > 0 ? `，${row.failedToolCount} 次失败` : "";
  return `${prefix} · ${count}（${row.toolCount} 次工具调用${rejected}${failure}）`;
}

export const TurnProcessBlock = memo(function TurnProcessBlock({ row, toolProps }: {
  row: ProcessRow;
  toolProps: TurnProcessToolProps;
}) {
  const bodyId = useId();
  const [openOverride, setOpenOverride] = useState<boolean>();
  const open = openOverride ?? !row.complete;
  const hasFailure = row.failedToolCount + (row.rejectedToolCount ?? 0) > 0;
  const label = processSummary(row);

  return <section className="turn-process min-w-0" aria-label="执行过程">
    <Button variant="quiet" size="sm"
      className={cn(
        "group -ms-2 min-h-7 max-w-full justify-start gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium text-hp-text-secondary hover:not-disabled:bg-hp-surface-hover hover:not-disabled:text-foreground",
        hasFailure && "text-hp-warning hover:not-disabled:text-hp-warning",
      )}
      aria-expanded={open}
      aria-controls={open ? bodyId : undefined}
      onClick={() => setOpenOverride(!open)}>
      <ChevronRight size={13} aria-hidden="true" className="text-hp-text-muted motion-safe:transition-transform group-aria-expanded:rotate-90" />
      {!row.complete ? (
        <i className="size-1.5 shrink-0 rounded-full bg-hp-accent motion-safe:animate-[thinking-pulse_1.6s_ease-in-out_infinite_alternate]" aria-hidden="true" />
      ) : hasFailure ? (
        <CircleAlert size={13} aria-hidden="true" className="text-hp-warning" />
      ) : (
        <Layers size={13} aria-hidden="true" className="text-hp-text-muted" />
      )}
      <span className="truncate">{label}</span>
    </Button>
    {open && <div id={bodyId} className="mt-1.5 ms-1.5 grid min-w-0 gap-2 border-s-2 border-hp-border-subtle ps-3.5 py-0.5">
      {row.steps.map((step, index) => {
        const next = row.steps[index + 1];
        switch (step.kind) {
          case "thinking":
            return <ThinkingBlock key={step.key} content={step.content} streaming={step.streaming}
              startedAt={step.startedAt} endedAt={step.endedAt} />;
          case "tool":
            return <ToolCallCard key={step.key} tool={step.tool} messageSeq={step.messageSeq}
              hideArtifacts connectBottom={isToolStep(next)} {...toolProps} />;
          case "liveTool":
            return <ToolCallCard key={step.key} live={step.tool}
              hideArtifacts connectBottom={isToolStep(next)} {...toolProps} />;
          case "narration":
            return <div key={step.key} className="min-w-0 text-[13.5px] text-hp-text-secondary" data-message-seq={step.messageSeq}>
              <SafeMarkdown content={step.content} />
            </div>;
        }
      })}
    </div>}
  </section>;
});
