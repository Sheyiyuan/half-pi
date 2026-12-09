import { displayText } from "../../sdk/presentation";
import { CopyText, Warnings } from "./ProjectionView";

export function SafeLogView({ text, label, bytes, digest, truncated, gap, summary, warnings, showToolbar = true }: {
  text?: string; label: string; bytes?: number; digest?: string; truncated?: boolean; gap?: boolean;
  summary?: boolean; warnings?: readonly string[] | null; showToolbar?: boolean;
}) {
  const visible = summary || text === undefined ? undefined : displayText(text);
  return <section className="evidence-section">
    {showToolbar && <div className="evidence-toolbar">
      <h3>{label}</h3>
      {visible && <CopyText value={visible} label={`复制${label}`} />}
    </div>}
    {gap && <p className="evidence-banner" role="status">存在进度缺口</p>}
    {summary && <p className="evidence-banner">摘要模式：仅可查看元数据</p>}
    {(bytes !== undefined || digest || truncated) && <p className="evidence-caption numeric">
      {bytes !== undefined && `${bytes} B `}
      {digest && <code>{displayText(digest)}</code>} {truncated && <span className="evidence-badge">已截断</span>}
    </p>}
    {visible !== undefined && <pre className="safe-output" role="region" aria-label={label} tabIndex={0}>{visible}</pre>}
    <Warnings warnings={warnings} />
  </section>;
}
