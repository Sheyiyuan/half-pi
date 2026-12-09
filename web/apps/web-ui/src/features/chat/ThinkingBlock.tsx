import { ChevronDown, ChevronRight } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { displayText } from "../../sdk/presentation";

export function ThinkingBlock({ content, streaming, startedAt, endedAt }: {
  content: string;
  streaming: boolean;
  startedAt?: number;
  endedAt?: number;
}) {
  const body = useId();
  const [openOverride, setOpenOverride] = useState<boolean>();
  const [now, setNow] = useState(Date.now);
  const open = openOverride ?? streaming;

  useEffect(() => {
    if (!streaming || startedAt === undefined) return;
    const timer = window.setInterval(() => setNow(Date.now()), 200);
    return () => window.clearInterval(timer);
  }, [streaming, startedAt]);

  const until = streaming ? now : endedAt;
  const duration = startedAt !== undefined && until !== undefined
    ? `${(Math.max(0, until - startedAt) / 1000).toFixed(1)}s` : undefined;
  const Chevron = open ? ChevronDown : ChevronRight;

  return <div className="thinking-block">
    <button type="button" className="thinking-toggle" aria-expanded={open} aria-controls={body}
      onClick={() => setOpenOverride(!open)}>
      <Chevron size={14} aria-hidden="true" />
      {streaming && <i className="thinking-indicator" aria-hidden="true" />}
      <span>{streaming ? "正在思考…" : duration ? "已思考" : "思考过程"}</span>
      {duration && <span className="thinking-duration">{duration}</span>}
    </button>
    <div id={body} className="thinking-body" hidden={!open}>{open && displayText(content)}</div>
  </div>;
}
