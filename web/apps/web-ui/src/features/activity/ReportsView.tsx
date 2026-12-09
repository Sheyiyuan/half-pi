import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useEffect, useState } from "react";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { displayText, errorCode, errorMessage, ready, relativeTimestamp } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { ApprovalCard } from "../approvals/ApprovalCard";
import { WorkDetail } from "../work/WorkPanel";
import { TaskDetail } from "./ExecutionDetails";
import { evidenceTarget, outcome, reportsAllowed, showActivity, type ActivityTarget, type OpenActivity, type Report } from "./activityModel";

export const reportLabels = {
  task_terminal: "任务终态报告",
  approval_action_required: "审批跟进报告",
  delegation_terminal: "委派终态报告",
  rule_match: "规则报告",
  work_terminal: "Work 终态报告",
};

export function ReportRows({ rows, onOpen }: { rows: readonly { conversationId: string; report: Report }[]; onOpen: OpenActivity }) {
  const unique = [...new Map(rows.map(row => [row.report.report_id, row])).values()]
    .sort((a, b) => Date.parse(b.report.created_at) - Date.parse(a.report.created_at) ||
      a.report.report_id.localeCompare(b.report.report_id));
  return unique.length > 0 && <ul className="activity-list">{unique.map(({ conversationId, report }) =>
    <li key={report.report_id}><Button variant="quiet" className="activity-row"
      onClick={event => onOpen({ kind: "report", id: report.report_id, conversationId }, event.currentTarget)}>
      <strong>{reportLabels[report.report_kind]}</strong><Badge variant="secondary">{outcome(report.outcome)}</Badge>
      <span className="item-detail">{report.needs_action ? "需关注 · " : ""}
        <time dateTime={report.created_at}>{relativeTimestamp(report.created_at)}</time></span>
    </Button></li>)}</ul>;
}

export function ReportsView({ conversationId, onOpen }: { conversationId: string; onOpen: OpenActivity }) {
  const state = useFaceState();
  const sdk = useSDK();
  const operation = useOperation();
  const [issue, setIssue] = useState<string>();
  const allowed = reportsAllowed(state);
  const available = ready(state);
  const feed = state.reports[conversationId];
  const loaded = Boolean(feed);
  useEffect(() => {
    if (!allowed || !available || loaded) return;
    let current = true;
    setIssue(undefined);
    void sdk.reports.list(conversationId).catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [allowed, available, conversationId, loaded, sdk]);
  if (!allowed) return null;
  return <div className="detail-stack">
    {feed?.items.length ? <ReportRows rows={feed.items.map(report => ({ conversationId, report }))} onOpen={onOpen} /> :
      <p className="panel-empty">暂无已同步报告。</p>}
    {feed?.olderCursor && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || operation.busy}
      onClick={() => void operation.run(() => sdk.reports.loadMore(conversationId))}>加载更多报告</Button>}
    {(issue || operation.issue) && <p className="form-error" role="status">{operation.issue ?? issue}</p>}
  </div>;
}

export function ReportDetail({ target, onOpen, onOpenConversation }: {
  target: ActivityTarget; onOpen: OpenActivity; onOpenConversation?: (id: string) => void;
}) {
  const { id, conversationId } = target;
  const sdk = useSDK();
  const state = useFaceState();
  const operation = useOperation();
  const [issue, setIssue] = useState<string>();
  const allowed = reportsAllowed(state);
  const available = ready(state);
  const report = state.reports[conversationId]?.items.find(item => item.report_id === id);
  const hasReport = Boolean(report);
  useEffect(() => {
    if (!allowed || !available || hasReport) return;
    let current = true;
    setIssue(undefined);
    void sdk.reports.list(conversationId).catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [allowed, available, conversationId, hasReport, sdk]);
  if (!allowed) return <p>当前身份没有查看报告的权限。</p>;
  if (!report) return <div className="detail-stack"><p>当前页没有此报告。</p>
    {state.reports[conversationId]?.olderCursor && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || operation.busy}
      onClick={() => void operation.run(() => sdk.reports.loadMore(conversationId))}>加载更多报告</Button>}
    {(issue || operation.issue) && <p className="form-error" role="status">{operation.issue ?? issue}</p>}
  </div>;

  const kind = report.subject_kind;
  const links = [...new Map(report.evidence.map(ref => [`${ref.kind}:${ref.id}`, ref])).values()].flatMap(ref => {
    const next = evidenceTarget(state, conversationId, ref);
    return next ? [{ ref, next }] : [];
  });
  const taskEvidence = links.filter(({ next }) => next.kind === "task" && next.id === report.subject_id && next.evidence);
  const openLog = taskEvidence.some(({ next }) => next.evidence === "log");
  const openResult = taskEvidence.some(({ next }) => next.evidence === "result");
  const source = (kind === "task" || kind === "approval" || kind === "work") && showActivity(state, kind)
    ? { kind, id: report.subject_id, conversationId, evidence: openLog ? "log" : openResult ? "result" : undefined,
      expiredApproval: kind === "approval" && report.outcome === "expired" } satisfies ActivityTarget
    : undefined;
  return <div className="detail-stack">
    <section className="evidence-section">
      <h3>报告事实（已提交）</h3>
      <dl className="evidence-meta">
        <dt>类型</dt><dd>{reportLabels[report.report_kind]}</dd><dt>结果</dt><dd>{outcome(report.outcome)}</dd>
        <dt>报告</dt><dd><code>{displayText(report.report_id)}</code></dd>
        <dt>提交时间</dt><dd><time dateTime={report.created_at}>{new Date(report.created_at).toLocaleString("zh-CN")}</time></dd>
      </dl>
      {source && <Button size="sm" className="justify-self-start whitespace-normal" data-activity-link="source" onClick={event => onOpen(source, event.currentTarget)}>
        {kind === "task" ? "打开来源任务" : kind === "work" ? "打开来源 Work" : "打开来源审批"}
      </Button>}
    </section>
    <section className="evidence-section">
      <h3>底层证据可读性</h3>
      {links.length ? <><p className="evidence-caption">可请求以下证据，实际内容由 Mind 按当前权限返回。</p>
        <ul className="evidence-list">{links.map(({ ref, next }) => <li key={`${ref.kind}:${ref.id}`}>
          <Button size="sm" className="justify-self-start whitespace-normal" data-activity-link={`${ref.kind}:${ref.id}`} onClick={event => onOpen(next, event.currentTarget)}>
            {ref.kind === "task_log" ? "查看日志" : ref.kind === "task_result" ? "查看任务结果" :
              ref.kind === "task_status" ? "查看任务状态" : "查看前台执行"} · {displayText(ref.id)}
          </Button>
        </li>)}</ul></> : <p className="evidence-caption">当前投影没有可打开的证据。</p>}
    </section>
    {source && <section className="evidence-section report-source" aria-label="来源详情">
      <h3>来源详情</h3>
      {source.kind === "task" && <TaskDetail target={source} openLog={openLog} openResult={openResult} />}
      {source.kind === "work" && <WorkDetail target={source} onOpen={onOpen} currentReportId={id} />}
      {source.kind === "approval" && <ApprovalCard approvalId={source.id} conversationId={conversationId}
        expiredReport={source.expiredApproval} onOpen={onOpenConversation} />}
    </section>}
  </div>;
}
