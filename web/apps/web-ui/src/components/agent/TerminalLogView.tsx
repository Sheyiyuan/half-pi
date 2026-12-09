import { displayText } from "../../sdk/presentation";
import { Badge } from "@/components/ui/badge";
import { CopyText, Warnings } from "./EvidenceControls";

export function TerminalLogView({ text, label, bytes, digest, truncated, gap, summary, warnings, showToolbar = true }: {
  text?: string; label: string; bytes?: number; digest?: string; truncated?: boolean; gap?: boolean;
  summary?: boolean; warnings?: readonly string[] | null; showToolbar?: boolean;
}) {
  const visible = summary || text === undefined ? undefined : displayText(text);
  return <section className="grid min-w-0 gap-2">
    {showToolbar && <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
      <h3 className="text-sm font-semibold">{label}</h3>
      {visible && <CopyText value={visible} label={`复制${label}`} />}
    </div>}
    {gap && <p className="rounded-sm bg-hp-warning-soft px-2 py-1.5 text-sm text-hp-warning" role="status">存在进度缺口</p>}
    {summary && <p className="rounded-sm bg-hp-warning-soft px-2 py-1.5 text-sm text-hp-warning">摘要模式：仅可查看元数据</p>}
    {(bytes !== undefined || digest || truncated) && <div className="flex min-w-0 flex-wrap gap-1.5">
      {bytes !== undefined && <Badge variant="secondary">{bytes} B</Badge>}
      {digest && <Badge variant="outline" className="max-w-full font-mono whitespace-normal wrap-anywhere">{displayText(digest)}</Badge>}
      {truncated && <Badge variant="warning">已截断</Badge>}
    </div>}
    {visible !== undefined && <pre className="max-h-[min(45dvh,420px)] min-w-0 overflow-auto rounded-sm border border-border bg-hp-code p-2 font-mono text-xs/relaxed whitespace-pre max-md:text-base" role="region" aria-label={label} tabIndex={0}>{visible}</pre>}
    <Warnings warnings={warnings} />
  </section>;
}
