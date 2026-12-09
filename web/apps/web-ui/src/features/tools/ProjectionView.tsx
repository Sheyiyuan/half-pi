import { CopyText } from "@/components/agent/EvidenceControls";
import { Badge } from "@/components/ui/badge";
import type { FaceSDKState } from "@half-pi/face-web-sdk";
import { displayText } from "../../sdk/presentation";

export { CopyText, Warnings } from "@/components/agent/EvidenceControls";

type Approval = NonNullable<FaceSDKState["approvals"][string]>;
type Args = NonNullable<NonNullable<Approval["request"]>["args"]>;

export function projectedValue(field: Args["fields"][string]): string | undefined {
  if (field.state === "preview") return field.preview;
  if (field.state !== "show") return undefined;
  return typeof field.value === "string" ? field.value : JSON.stringify(field.value);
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
  return <section className="grid min-w-0 gap-2">
    <h3 className="text-sm font-semibold">参数</h3>
    <dl className="grid min-w-0 gap-1.5 text-sm">{fields.map(([name, field]) => {
      const value = projectedValue(field);
      return <div key={name} className="grid grid-cols-[minmax(0,1fr)_minmax(0,2fr)] gap-x-3 wrap-anywhere"><dt className="text-hp-text-secondary"><code>{displayText(name)}</code></dt><dd className="min-w-0">
        {field.state === "mask" && <Badge variant="secondary">[masked]</Badge>}
        {field.state === "hide" && <em className="text-hp-text-secondary">已隐藏</em>}
        {value !== undefined && <code className="whitespace-pre-wrap wrap-anywhere">{displayText(value)}</code>}
        {field.state === "preview" && <Badge variant="warning" className="ms-1">已截断{field.bytes !== undefined && ` · 原长 ${field.bytes} B`}</Badge>}
      </dd></div>;
    })}</dl>
    {(truncated ?? args?.truncated) && <p className="rounded-sm bg-hp-warning-soft px-2 py-1.5 text-sm text-hp-warning">参数已截断</p>}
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
  const metadata = <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2.5 gap-y-1 font-mono text-xs tabular-nums wrap-anywhere [&_dt]:text-hp-text-secondary">
    {version && <><dt>投影版本</dt><dd>{displayText(version)}</dd></>}
    {argsDigest && <><dt>参数摘要</dt><dd>{displayText(argsDigest)} <CopyText value={argsDigest} label="复制参数摘要" /></dd></>}
    {argsBytes !== undefined && <><dt>参数大小</dt><dd>{argsBytes} B</dd></>}
    {outputDigest && <><dt>输出摘要</dt><dd>{displayText(outputDigest)}</dd></>}
    {outputBytes !== undefined && <><dt>输出大小</dt><dd>{outputBytes} B</dd></>}
  </dl>;
  return summary ? metadata : <details className="min-w-0 space-y-1.5 border-t border-border pt-1"><summary className="w-fit cursor-pointer rounded-sm px-1.5 py-1 text-xs text-hp-text-secondary hover:bg-accent max-md:min-h-11 max-md:py-3">校验元数据</summary>{metadata}</details>;
}
