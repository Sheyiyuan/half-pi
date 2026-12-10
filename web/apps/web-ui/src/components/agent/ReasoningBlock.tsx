import { ChevronRight } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { useUIPrefs } from "../../sdk/uiPrefs";
import { displayText } from "../../sdk/presentation";

import { Button } from "@/components/ui/button";

export function ReasoningBlock({ content, streaming, startedAt, endedAt }: {
  content: string;
  streaming: boolean;
  startedAt?: number;
  endedAt?: number;
}) {
  const { prefs: { thinkingDisplay } } = useUIPrefs();
  const body = useId();
  const [openOverride, setOpenOverride] = useState<boolean>();
  const [now, setNow] = useState(Date.now);
  const open = openOverride ?? (thinkingDisplay === "always_expanded" ||
    (thinkingDisplay === "auto_collapse" && streaming));

  useEffect(() => {
    if (thinkingDisplay === "hidden" || !streaming || startedAt === undefined) return;
    const timer = window.setInterval(() => setNow(Date.now()), 200);
    return () => window.clearInterval(timer);
  }, [streaming, startedAt, thinkingDisplay]);

  if (thinkingDisplay === "hidden") return null;

  const until = streaming ? now : endedAt;
  const duration = startedAt !== undefined && until !== undefined
    ? `${(Math.max(0, until - startedAt) / 1000).toFixed(1)}s` : undefined;

  return <div className="mb-2.5 min-w-0 text-hp-text-secondary">
    <Button variant="quiet" size="sm"
      className="group -ms-2 min-h-7 max-w-full justify-start gap-1.5 rounded-md px-2 py-1 text-xs text-hp-text-muted hover:not-disabled:bg-hp-surface-hover hover:not-disabled:text-hp-text-secondary aria-expanded:text-hp-text-secondary"
      aria-expanded={open} aria-controls={body}
      onClick={() => setOpenOverride(!open)}>
      <ChevronRight className="motion-safe:transition-transform group-aria-expanded:rotate-90" size={13} aria-hidden="true" />
      {streaming && <i className="size-1.5 shrink-0 rounded-full bg-hp-accent motion-safe:animate-[thinking-pulse_1.8s_ease-in-out_infinite_alternate]" aria-hidden="true" />}
      <span>{streaming ? "正在思考…" : duration ? "已思考" : "思考过程"}</span>
      {duration && <span className="tabular-nums text-hp-text-muted">{duration}</span>}
    </Button>
    <div id={body} className="mt-1 ms-1.5 border-s-2 border-border ps-3 py-0.5 text-[13px]/relaxed text-hp-text-secondary whitespace-pre-wrap wrap-anywhere" hidden={!open}>{open && displayText(content)}</div>
  </div>;
}
