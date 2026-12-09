import { useState } from "react";
import type { FaceSDKState } from "@half-pi/face-web-sdk";
import { displayText } from "../../sdk/presentation";

type Approval = NonNullable<FaceSDKState["approvals"][string]>;
type Args = NonNullable<NonNullable<Approval["request"]>["args"]>;

export function projectedValue(field: Args["fields"][string]): string | undefined {
  if (field.state === "preview") return field.preview;
  if (field.state !== "show") return undefined;
  return typeof field.value === "string" ? field.value : JSON.stringify(field.value);
}

export function CopyText({ value, label }: { value: string; label: string }) {
  const [status, setStatus] = useState("");
  return <span className="copy-control">
    <button type="button" className="button quiet" onClick={() => {
      const clipboard = navigator.clipboard;
      if (!clipboard) { setStatus("无法复制"); return; }
      void clipboard.writeText(displayText(value)).then(() => setStatus("已复制"), () => setStatus("无法复制"));
    }}>{label}</button>
    <span role="status">{status}</span>
  </span>;
}

export function Warnings({ warnings }: { warnings?: readonly string[] | null }) {
  const items = [...new Set(warnings ?? [])];
  return items.length > 0 && <ul className="evidence-warnings" aria-label="扫描提示">
    {items.map(item => <li key={item}>{displayText(item)}</li>)}
  </ul>;
}

const previewKeys = ["command", "hand_id", "path", "file_path", "url", "query", "name", "output_id"];

export function argumentPreview(args: Args | undefined): string | undefined {
  if (!args) return;
  for (const key of previewKeys) {
    const field = args.fields[key];
    const value = field && projectedValue(field)?.trim();
    if (value) return value;
  }
  for (const field of Object.values(args.fields)) {
    if (field.state !== "show") continue;
    const value = projectedValue(field)?.trim();
    if (value) return value;
  }
}

export function ProjectionView({ args, truncated }: {
  args?: Args;
  truncated?: boolean;
}) {
  const fields = Object.entries(args?.fields ?? {});
  if (fields.length === 0) return null;
  return <section className="evidence-section">
    <h3>参数</h3>
    <dl className="projection-fields">{fields.map(([name, field]) => {
      const value = projectedValue(field);
      return <div key={name}><dt><code>{displayText(name)}</code></dt><dd>
        {field.state === "mask" && <span className="profile-badge">[masked]</span>}
        {field.state === "hide" && <em>已隐藏</em>}
        {value !== undefined && <code className="projection-value">{displayText(value)}</code>}
        {field.state === "preview" && <span className="evidence-badge">已截断{field.bytes !== undefined && ` · 原长 ${field.bytes} B`}</span>}
      </dd></div>;
    })}</dl>
    {(truncated ?? args?.truncated) && <p className="evidence-banner">参数已截断</p>}
  </section>;
}

export function VerificationMetadata({ version, argsDigest, argsBytes, outputDigest, outputBytes, summary }: {
  version?: string;
  argsDigest?: string;
  argsBytes?: number;
  outputDigest?: string;
  outputBytes?: number;
  summary: boolean;
}) {
  if (!version && !argsDigest && argsBytes === undefined && !outputDigest && outputBytes === undefined) return null;
  const metadata = <dl className="evidence-meta verification-values">
    {version && <><dt>投影版本</dt><dd>{displayText(version)}</dd></>}
    {argsDigest && <><dt>参数摘要</dt><dd>{displayText(argsDigest)} <CopyText value={argsDigest} label="复制参数摘要" /></dd></>}
    {argsBytes !== undefined && <><dt>参数大小</dt><dd>{argsBytes} B</dd></>}
    {outputDigest && <><dt>输出摘要</dt><dd>{displayText(outputDigest)}</dd></>}
    {outputBytes !== undefined && <><dt>输出大小</dt><dd>{outputBytes} B</dd></>}
  </dl>;
  return summary ? metadata : <details className="tech-meta"><summary>校验元数据</summary>{metadata}</details>;
}
