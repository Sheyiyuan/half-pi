import { displayText } from "../../sdk/presentation";
import { Warnings } from "./ProjectionView";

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

export function SafeDiffView({ content, title, bytes, truncated, warnings }: {
  content: string; title?: string; bytes?: number; truncated?: boolean; warnings?: readonly string[];
}) {
  return <section className="evidence-section">
    <h3>{displayText(title || "统一差异")}</h3>
    {bytes !== undefined && <p className="numeric evidence-caption">{bytes} B {truncated && <span className="evidence-badge">已截断</span>}</p>}
    <div role="region" aria-label="统一差异" tabIndex={0} className="safe-output safe-diff">
      {diffLines(content).map(({ type, text }, index) => <div key={index} className="diff-line" data-kind={type}>
        <span aria-hidden="true">{type === "add" ? "+" : type === "del" ? "-" : " "}</span>
        <span role="group" aria-label={type === "add" ? "新增行" : type === "del" ? "删除行" : "上下文行"}>{text}</span>
      </div>)}
    </div>
    <Warnings warnings={warnings} />
  </section>;
}
