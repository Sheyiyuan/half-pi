import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ShieldAlert } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { Slot } from "../../extensions/slots";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, ready, supports } from "../../sdk/presentation";
import { ProjectionView, VerificationMetadata, Warnings } from "../tools/ProjectionView";

type Decision = "allow_once" | "deny_once";

export function ApprovalCard({ approvalId, conversationId, onOpen, expiredReport = false, autoFocusHeading = true }: {
  approvalId: string;
  conversationId: string;
  onOpen?: (id: string) => void;
  expiredReport?: boolean;
  autoFocusHeading?: boolean;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const visible = can(state, "face:approve");
  const card = visible && state.approvals[approvalId]?.conversationId === conversationId ? state.approvals[approvalId] : undefined;
  const request = card?.request;
  const summary = state.detailMode === "summary" || !request?.args;
  const resolution = card?.resolution;
  const canResolve = visible && (!request?.delegation ||
    (supports(state, FaceFeature.DelegationApprovals) && can(state, "face:sessions:read") && can(state, "face:tasks:read")));
  const deadline = request ? Date.parse(request.expires_at) : undefined;
  const [now, setNow] = useState(Date.now);
  const [decision, setDecision] = useState<Decision>();
  const [sending, setSending] = useState(false);
  const [issue, setIssue] = useState<string>();
  const busy = useRef(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const headingId = useId();
  const actor = resolution?.actor ?? state.capabilities?.identity.id;
  const race = issue === "request_conflict" || Boolean(resolution && actor !== state.capabilities?.identity.id);
  const expired = expiredReport || issue === "approval_expired" || (deadline !== undefined && deadline <= now);
  const ruling = resolution?.decision ?? decision;
  const status = !visible ? undefined : race ? "已由另一端裁决" : ruling
    ? ruling.startsWith("allow") ? "已允许" : "已拒绝" : expired ? "已过期" : undefined;
  const seconds = deadline === undefined ? undefined : Math.max(0, Math.ceil((deadline - now) / 1000));
  const conversation = state.conversations.find(item => item.conversation_id === conversationId);
  const run = request?.run_id ? state.runs[request.run_id] : undefined;
  const runId = request?.run_id;
  const canReadRun = can(state, "face:runs:read");
  const projectedHand = !summary ? request?.args?.fields.hand_id : undefined;
  const projectedEscalate = !summary ? request?.args?.fields.sandbox_escalate : undefined;
  const projectedJustification = !summary ? request?.args?.fields.justification : undefined;
  const escalationJustification = projectedJustification?.state === "show" && typeof projectedJustification.value === "string"
    ? projectedJustification.value.trim() || undefined
    : projectedJustification?.state === "preview" && typeof projectedJustification.preview === "string"
      ? projectedJustification.preview.trim() || undefined
      : undefined;
  const sandboxEscalate = Boolean(
    (projectedEscalate?.state === "show" && (projectedEscalate.value === true || projectedEscalate.value === "true")) ||
    escalationJustification,
  );
  const targetNode = request?.target_node || undefined;
  const hand = request?.delegation?.hand_id ?? targetNode ?? (run?.conversationId === conversationId ? (run.change ?? run.summary)?.hand_id : undefined) ??
    (projectedHand?.state === "show" && typeof projectedHand.value === "string" ? projectedHand.value : undefined);

  const available = ready(state);
  useLayoutEffect(() => {
    if (!autoFocusHeading) return;
    const openDialog = document.activeElement?.closest('[role="dialog"], dialog[open]');
    if (!openDialog || openDialog.contains(heading.current)) heading.current?.focus({ preventScroll: true });
  }, [approvalId, autoFocusHeading]);
  useEffect(() => {
    if (runId && !hand && canReadRun && available) void sdk.executions.getRun(conversationId, runId).catch(() => {});
  }, [available, canReadRun, conversationId, hand, runId, sdk]);
  useEffect(() => {
    if (deadline === undefined || status) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [deadline, status]);

  async function decide(choice: Decision) {
    if (!request || !canResolve || !ready(state) || status || sending || card.submitting || busy.current) return;
    busy.current = true;
    setSending(true);
    setIssue(undefined);
    try {
      await sdk.approvals.resolve(approvalId, choice);
      setDecision(choice);
    } catch (error) {
      setIssue(errorCode(error));
    } finally {
      setSending(false);
      busy.current = false;
    }
  }

  return <article className="relative z-10 grid min-w-0 gap-3 rounded-xl border border-border border-s-[3px] border-s-hp-warning bg-card p-3.5 shadow-xs" aria-labelledby={headingId}>
    <header className="grid justify-items-start gap-1">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <h3 ref={heading} id={headingId} className="text-base font-semibold" tabIndex={-1} data-initial-focus>
          {request?.delegation || resolution?.delegation ? "委派证据单次审批" : request && !status ? "待单次审批" : "单次审批"}
        </h3>
        {sandboxEscalate && <Badge variant="warning" className="gap-1 border-hp-warning/40 px-1.5 py-0.5 text-xs">
          <ShieldAlert size={13} className="shrink-0" aria-hidden="true" />
          <span>申请沙箱提权</span>
        </Badge>}
      </div>
      {seconds !== undefined && !ruling && !race && <p className="evidence-caption">
        <span className="numeric">{Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, "0")}</span> · 以 Mind 裁决为准
      </p>}
      {conversation && onOpen && <Button variant="quiet" size="sm" className="max-w-full text-start whitespace-normal text-hp-accent-text"
        onClick={() => onOpen(conversationId)} disabled={!ready(state)}>{displayText(conversation.name || "未命名对话")}</Button>}
      {visible && <Slot name="approval-card-role-context" context={{ conversationId, approvalId }} />}
    </header>
    {request && <>
      <dl className="evidence-meta">
        <dt>工具</dt><dd><code>{displayText(request.tool)}</code></dd>
        {targetNode
          ? <><dt>目标设备</dt><dd>{displayText(targetNode)}</dd></>
          : hand && <><dt>目标 Hand</dt><dd>{displayText(hand)}</dd></>}
        <dt>触发原因</dt><dd>{displayText(request.reason)}</dd>
      </dl>
      {sandboxEscalate && <div role="note" aria-label="沙箱提权说明"
        className="grid min-w-0 gap-1 rounded-lg border border-hp-warning/40 bg-hp-warning-soft/60 px-3 py-2 text-sm">
        <div className="flex items-center gap-1.5 font-semibold text-hp-warning">
          <ShieldAlert size={14} className="shrink-0" aria-hidden="true" />
          <span>此命令申请绕过 OS 沙箱执行</span>
        </div>
        {escalationJustification && <p className="m-0 min-w-0 whitespace-pre-wrap wrap-anywhere text-foreground">
          <span className="font-medium text-hp-text-secondary">提权理由：</span>{displayText(escalationJustification)}
        </p>}
      </div>}
      {summary ? <p className="evidence-banner">摘要模式：服务端已省略原始参数</p> :
        <ProjectionView args={request.args} truncated={request.args_truncated} />}
      <Warnings warnings={[...(request.scan_warnings ?? []), ...(!summary ? request.args?.warnings ?? [] : [])]} />
      {summary && <VerificationMetadata summary argsDigest={request.args_digest} argsBytes={request.args_bytes} />}
    </>}
    {status ? <footer aria-live="polite" className="evidence-actions">
      <Badge variant={ruling?.startsWith("allow") ? "success" : "warning"}>{status}</Badge>
      {race && resolution && <span className="evidence-caption">
        {resolution.decision.startsWith("allow") ? "已允许" : "已拒绝"}
      </span>}
      {(resolution || decision) && actor && <span className="evidence-caption">裁决者 {displayText(actor)}</span>}
    </footer> : request && canResolve ? <footer>
      <div className="evidence-actions">
        <Button variant="default" disabled={sending || card.submitting || !ready(state)} onClick={() => void decide("deny_once")}>拒绝本次</Button>
        <Button variant="primary" disabled={sending || card.submitting || !ready(state)} onClick={() => void decide("allow_once")}>仅允许本次</Button>
      </div>
      {(sending || card.submitting) && <p role="status">等待 Mind 确认…</p>}
    </footer> : <p className="panel-empty">{request ? "当前身份没有裁决此审批的权限。" : "当前没有可读的审批详情。"}</p>}
    {visible && issue && !status && <p className="form-error" role="status">{errorMessage(issue)}</p>}
    {request && !summary && <VerificationMetadata summary={false} argsDigest={request.args_digest}
      version={request.projection_version || request.args?.projection_version} argsBytes={request.args_bytes ?? request.args?.bytes} />}
  </article>;
}
