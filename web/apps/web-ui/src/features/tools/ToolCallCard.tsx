import { Check, ChevronRight, CircleAlert, Wrench } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useState, type RefObject } from "react";
import { FaceFeature, type FaceSDKState } from "@half-pi/face-web-sdk";
import { DetailOverlay, useDetailAnchor } from "../../layouts/DetailOverlay";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, ready, supports } from "../../sdk/presentation";
import { argumentPreview, CopyText, ProjectionView, VerificationMetadata, Warnings } from "./ProjectionView";
import { ResultBlocks } from "./ResultBlocks";
import { SafeLogView } from "./SafeLogView";
import { ToolOutputPager } from "./ToolOutputPager";

type Timeline = NonNullable<FaceSDKState["timelines"][string]>;
type History = Timeline["toolHistory"][number];
type Live = Timeline["liveTools"][number];

export function ToolCallCard({ conversationId, tool, live, mobile = false, messageSeq, scrollContainer, onRun, onDetailChange }: {
  conversationId: string;
  tool?: History;
  live?: Live;
  mobile?: boolean;
  messageSeq?: number;
  scrollContainer?: RefObject<HTMLDivElement | null>;
  onDetailChange?: (open: boolean) => void;
  onRun?: (runId: string) => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const [expanded, setExpanded] = useState(false);
  const detailId = useId();
  useDetailAnchor(mobile && expanded, scrollContainer?.current);
  useLayoutEffect(() => {
    if (mobile && expanded) {
      onDetailChange?.(true);
      return () => { onDetailChange?.(false); };
    }
  }, [expanded, mobile, onDetailChange]);
  const name = tool?.tool ?? live?.tool ?? "";
  const complete = tool?.complete ?? Boolean(live?.completed);
  const success = tool?.success ?? live?.completed?.success;
  const status = complete ? success ? "已完成" : "失败" : "执行中";
  const summary = state.detailMode === "summary" || tool?.detail_mode === "summary";
  const args = tool?.args ?? live?.called?.args;
  const preview = summary ? undefined : argumentPreview(args);
  const result = tool?.result ?? live?.completed?.result;
  const warnings = [...(tool?.scan_warnings ?? []), ...(live?.called?.scan_warnings ?? []),
    ...(live?.completed?.scan_warnings ?? []), ...(!summary ? [...(args?.warnings ?? []), ...(result?.warnings ?? [])] : [])];
  const outputDigest = tool?.output_digest ?? live?.completed?.output_digest ?? result?.digest;
  const outputBytes = tool?.output_bytes ?? live?.completed?.output_bytes ?? result?.output_bytes;
  const truncated = result?.truncated ?? tool?.truncated ?? live?.completed?.truncated;
  const blocks = !summary && supports(state, FaceFeature.ToolResultBlocks) ? result?.blocks : undefined;
  const outputText = !summary && expanded
    ? [result?.stdout || blocks?.map(block => block.content).join("\n"), result?.stderr].filter(Boolean).join("\n") : "";
  const duration = tool?.completed_at ? Date.parse(tool.completed_at) - Date.parse(tool.created_at) : undefined;
  const mayReadOutput = !summary && can(state, "face:runs:output") && supports(state, FaceFeature.ToolOutput);
  const output = mayReadOutput ? state.toolOutputs[conversationId]?.find(ref => ref.message_seq === messageSeq) : undefined;
  const available = ready(state);
  useEffect(() => {
    if (!expanded || !complete || !mayReadOutput || !available || output || messageSeq === undefined) return;
    // The list cursor is exclusive. Ask for the closest reference, then require an exact message match.
    void sdk.executions.listToolOutputs(conversationId, messageSeq + 1, 1).catch(() => {});
  }, [available, complete, conversationId, expanded, mayReadOutput, messageSeq, output, sdk]);
  const requestId = tool?.request_id ?? live?.requestId;
  const runs = onRun && can(state, "face:runs:read") ? Object.values(state.runs).flatMap(run => {
    const details = run?.change ?? run?.summary;
    return requestId && run?.conversationId === conversationId &&
      (run.summary?.request_id === requestId || run.progress.some(chunk => chunk.request_id === requestId)) && details ? [details] : [];
  }) : [];
  const details = expanded && <div id={detailId} className="tool-details">
    {summary ? <p className="evidence-banner">摘要模式：服务端已省略原始参数与正文</p> :
      <ProjectionView args={args} truncated={tool?.args_truncated ?? live?.called?.args_truncated} />}
    {!summary && (result || outputDigest || outputBytes !== undefined) && <section className="evidence-section">
      <div className="evidence-toolbar">
        <h3>输出</h3>
        {outputText && <CopyText value={outputText} label="复制" />}
      </div>
      {blocks && <ResultBlocks blocks={blocks} />}
      {result?.stdout && <SafeLogView label="输出" text={result.stdout} showToolbar={false} />}
      {result?.stderr && <SafeLogView label="标准错误" text={result.stderr} />}
      {truncated && <p><span className="evidence-badge">已截断</span></p>}
    </section>}
    <Warnings warnings={warnings} />
    {!summary && Boolean(live?.progress.length || live?.gap) && <SafeLogView label="实时进度"
      text={live?.progress.map(chunk => chunk.data).join("")} gap={live?.gap} />}
    {output && <ToolOutputPager conversationId={conversationId} output={output} />}
    {runs.length > 0 && <section className="evidence-section">
      <h3>关联前台执行</h3>
      {runs.map(run => <button className="button" type="button" key={run.run_id} onClick={() => {
        setExpanded(false);
        onRun?.(run.run_id);
      }}>{displayText(run.hand_id)} · {displayText(run.tool)}</button>)}
    </section>}
    <VerificationMetadata summary={summary} argsDigest={tool?.args_digest || live?.called?.args_digest}
      version={summary ? undefined : (tool?.projection_version || live?.called?.projection_version ||
        live?.completed?.projection_version || args?.projection_version)}
      argsBytes={args?.bytes ?? tool?.args_bytes ?? live?.called?.args_bytes}
      outputDigest={outputDigest} outputBytes={outputBytes} />
  </div>;
  return <div className="tool-card">
    <button type="button" className="tool-chip" aria-expanded={expanded}
      aria-controls={expanded ? detailId : undefined} onClick={() => setExpanded(value => !value)}>
      <ChevronRight className="tool-chevron" size={14} aria-hidden="true" />
      {complete ? success ? <Check size={14} aria-hidden="true" /> : <CircleAlert size={14} aria-hidden="true" /> :
        <Wrench size={14} aria-hidden="true" />}
      <code title={displayText(name)}>{displayText(name)}</code>
      {preview && <span className="tool-preview" title={displayText(preview)}>{displayText(preview)}</span>}
      <span aria-hidden="true">·</span><span>{status}</span>
      {duration !== undefined && duration >= 0 && <><span aria-hidden="true">·</span><span className="numeric">{duration} ms</span></>}
      {warnings.length > 0 && <span className="evidence-badge" title="有扫描提示" aria-label="有扫描提示">!</span>}
    </button>
    {details && (mobile ? <DetailOverlay title={displayText(name)} onBack={() => setExpanded(false)}>{details}</DetailOverlay> : details)}
  </div>;
}
