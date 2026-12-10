import { ArtifactCard } from "@/components/agent/ArtifactCard";
import { ToolCallShell } from "@/components/agent/ToolCallCard";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useEffect, useLayoutEffect, useState, type RefObject } from "react";
import { FaceFeature, type FaceSDKState } from "@half-pi/face-web-sdk";
import { DetailOverlay, useDetailAnchor } from "../../layouts/DetailOverlay";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { useUIPrefs } from "../../sdk/uiPrefs";
import { can, displayText, ready, supports } from "../../sdk/presentation";
import { argumentPreview, CopyText, ProjectionView, VerificationMetadata, Warnings } from "./ProjectionView";
import { ResultBlocks, resultArtifacts } from "./ResultBlocks";
import { SafeLogView } from "./SafeLogView";
import { classifyToolOutcome, extractToolRunId } from "./toolOutcome";
import { ToolOutputPager } from "./ToolOutputPager";

type Timeline = NonNullable<FaceSDKState["timelines"][string]>;
type History = Timeline["toolHistory"][number];
type Live = Timeline["liveTools"][number];

export function ToolCallCard({ conversationId, tool, live, mobile = false, messageSeq, connectBottom, hideArtifacts = false, scrollContainer, onRun, onDetailChange }: {
  conversationId: string;
  tool?: History;
  live?: Live;
  mobile?: boolean;
  messageSeq?: number;
  connectBottom?: boolean;
  hideArtifacts?: boolean;
  scrollContainer?: RefObject<HTMLDivElement | null>;
  onDetailChange?: (open: boolean) => void;
  onRun?: (runId: string) => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const { prefs: { toolDisplay } } = useUIPrefs();
  const complete = tool?.complete ?? Boolean(live?.completed);
  const [expandedOverride, setExpanded] = useState<boolean>();
  const expanded = expandedOverride ?? (toolDisplay === "expand_active" || (toolDisplay === "collapsed" && !complete));
  // Preference-driven expansion stays inline so a running tool cannot open a modal.
  const overlayOpen = mobile && expandedOverride === true;
  useDetailAnchor(overlayOpen, scrollContainer?.current);
  useLayoutEffect(() => {
    if (overlayOpen) {
      onDetailChange?.(true);
      return () => { onDetailChange?.(false); };
    }
  }, [overlayOpen, onDetailChange]);
  const name = tool?.tool ?? live?.tool ?? "";
  const success = tool?.success ?? live?.completed?.success;
  const summary = state.detailMode === "summary" || tool?.detail_mode === "summary";
  const args = tool?.args ?? live?.called?.args;
  const preview = summary || toolDisplay === "compact" ? undefined : argumentPreview(args);
  const result = tool?.result ?? live?.completed?.result;
  const warnings = [...(tool?.scan_warnings ?? []), ...(live?.called?.scan_warnings ?? []),
    ...(live?.completed?.scan_warnings ?? []), ...(!summary ? [...(args?.warnings ?? []), ...(result?.warnings ?? [])] : [])];
  const outputDigest = tool?.output_digest ?? live?.completed?.output_digest ?? result?.digest;
  const outputBytes = tool?.output_bytes ?? live?.completed?.output_bytes ?? result?.output_bytes;
  const truncated = result?.truncated ?? tool?.truncated ?? live?.completed?.truncated;
  const blocks = !summary && supports(state, FaceFeature.ToolResultBlocks)
    ? result?.blocks?.filter(block => block.kind !== "artifact") : undefined;
  const artifacts = !hideArtifacts && supports(state, FaceFeature.Artifacts) && can(state, "face:sessions:read")
    ? resultArtifacts(result?.blocks, conversationId) : [];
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
  const argsDigest = tool?.args_digest || live?.called?.args_digest;
  const errorCategory = tool?.error_category ?? live?.completed?.error_category;
  const parsedRunId = extractToolRunId(result);
  const matchingRuns = can(state, "face:runs:read") ? Object.values(state.runs).flatMap(run => {
    const details = run?.change ?? run?.summary;
    if (!details || run?.conversationId !== conversationId) return [];
    const matchesByRunId = parsedRunId !== undefined && details.run_id === parsedRunId;
    const matchesByRequest = Boolean(requestId && (
      run.summary?.request_id === requestId || run.progress.some(chunk => chunk.request_id === requestId)
    ));
    return matchesByRunId || matchesByRequest ? [details] : [];
  }) : [];
  const runs = onRun ? matchingRuns : [];
  const approvalDenied = complete && Object.values(state.approvals).some(card => {
    if (!card || card.conversationId !== conversationId) return false;
    const decision = card.resolution?.decision;
    if (decision !== "deny_once" && decision !== "deny_session") return false;
    const req = card.request;
    if (!req || req.tool !== name) return false;
    if (parsedRunId && req.run_id) return req.run_id === parsedRunId;
    if (requestId && req.request_id && req.request_id !== requestId) return false;
    if (argsDigest && req.args_digest !== argsDigest) return false;
    return Boolean(argsDigest || (requestId && req.request_id === requestId));
  });
  const outcome = classifyToolOutcome({
    complete,
    success,
    errorCategory,
    result,
    runStatuses: matchingRuns.map(run => run.status),
    approvalDenied,
  });
  return <ToolCallShell name={name} preview={preview} complete={complete} success={success} outcome={outcome} duration={duration}
    hasWarnings={warnings.length > 0} expanded={expanded} connectBottom={connectBottom} onToggle={() => setExpanded(!expanded)}
    attachments={artifacts.map(artifact => <ArtifactCard key={artifact.artifact_id} artifact={artifact} />)}
    overlay={overlayOpen ? detail => <DetailOverlay title={displayText(name)} onBack={() => setExpanded(false)}>{detail}</DetailOverlay> : undefined}>
    {summary ? <p className="rounded-sm bg-hp-warning-soft px-2 py-1.5 text-sm text-hp-warning">摘要模式：服务端已省略原始参数与正文</p> :
      <ProjectionView args={args} truncated={tool?.args_truncated ?? live?.called?.args_truncated} />}
    {!summary && (result || outputDigest || outputBytes !== undefined) && <section className="grid min-w-0 gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold">输出</h3>
        {outputText && <CopyText value={outputText} label="复制" />}
      </div>
      {blocks && <ResultBlocks blocks={blocks} conversationId={conversationId} />}
      {result?.stdout && <SafeLogView label="输出" text={result.stdout} showToolbar={false} />}
      {result?.stderr && <SafeLogView label="标准错误" text={result.stderr} />}
      {truncated && <p><Badge variant="warning">已截断</Badge></p>}
    </section>}
    <Warnings warnings={warnings} />
    {!summary && Boolean(live?.progress.length || live?.gap) && <SafeLogView label="实时进度"
      text={live?.progress.map(chunk => chunk.data).join("")} gap={live?.gap} />}
    {output && <ToolOutputPager conversationId={conversationId} output={output} />}
    {runs.length > 0 && <section className="grid min-w-0 gap-2">
      <h3 className="text-sm font-semibold">关联前台执行</h3>
      {runs.map(run => <Button size="sm" className="justify-self-start whitespace-normal" key={run.run_id} onClick={() => {
        setExpanded(false);
        onRun?.(run.run_id);
      }}>{displayText(run.hand_id)} · {displayText(run.tool)}</Button>)}
    </section>}
    <VerificationMetadata summary={summary} argsDigest={tool?.args_digest || live?.called?.args_digest}
      version={summary ? undefined : (tool?.projection_version || live?.called?.projection_version ||
        live?.completed?.projection_version || args?.projection_version)}
      argsBytes={args?.bytes ?? tool?.args_bytes ?? live?.called?.args_bytes}
      outputDigest={outputDigest} outputBytes={outputBytes} />
  </ToolCallShell>;
}
