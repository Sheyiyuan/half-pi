import { displayText } from "../../sdk/presentation";
import { Badge } from "@/components/ui/badge";
import { Warnings } from "./EvidenceControls";

function diffLines(content: string) {
  let inHunk = false;
  return displayText(content).split("\n").map(line => {
    if (line.startsWith("diff --git ")) inHunk = false;
    if (line.startsWith("@@ ")) inHunk = true;
    const header = !inHunk && (line.startsWith("+++ ") || line.startsWith("--- "));
    const type = !header && line.startsWith("+") ? "add" : !header && line.startsWith("-") ? "del" : "context";
    return { type, text: type !== "context" || line.startsWith(" ") ? line.slice(1) : line };
  });
}

export function DiffPreview({ content, title, bytes, truncated, warnings }: {
  content: string; title?: string; bytes?: number; truncated?: boolean; warnings?: readonly string[];
}) {
  return <section className="grid min-w-0 gap-2">
    <h3 className="text-sm font-semibold">{displayText(title || "统一差异")}</h3>
    {(bytes !== undefined || truncated) && <div className="flex flex-wrap gap-1.5">
      {bytes !== undefined && <Badge variant="secondary">{bytes} B</Badge>}
      {truncated && <Badge variant="warning">已截断</Badge>}
    </div>}
    <div role="region" aria-label="统一差异" tabIndex={0} className="max-h-[min(45dvh,420px)] min-w-0 overflow-auto rounded-sm border border-border bg-hp-code py-2 font-mono text-xs/relaxed whitespace-pre max-md:text-base">
      {diffLines(content).map(({ type, text }, index) => <div key={index} className="grid w-max min-w-full grid-cols-[2ch_1fr] px-2 data-[kind=add]:bg-hp-diff-add data-[kind=add]:text-hp-diff-add-foreground data-[kind=del]:bg-hp-diff-del data-[kind=del]:text-hp-diff-del-foreground" data-kind={type}>
        <span aria-hidden="true">{type === "add" ? "+" : type === "del" ? "-" : " "}</span>
        <span role="group" aria-label={type === "add" ? "新增行" : type === "del" ? "删除行" : "上下文行"}>{text}</span>
      </div>)}
    </div>
    <Warnings warnings={warnings} />
  </section>;
}
