import { useEffect, useState } from "react";
import { FaceFeature, type FaceSDKState } from "@half-pi/face-web-sdk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogTitle } from "@/components/ui/dialog";
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import {
  confirmedTerminal, evidenceTarget, outcome, reportsAllowed, workAllowed,
  type ActivityTarget, type OpenActivity,
} from "../activity/activityModel";

export function canCreateWork(state: FaceSDKState) {
  return workAllowed(state) && can(state, "face:chat") &&
    state.capabilities?.identity.profile !== "observer" && state.detailMode === "transparent";
}

export function WorkPanel({ conversationId, onOpen, mobile }: {
  conversationId: string; onOpen: OpenActivity; mobile: boolean;
}) {
  const state = useFaceState();
  const sdk = useSDK();
  const operation = useOperation();
  const [creating, setCreating] = useState(false);
  const [cursor, setCursor] = useState<string>();
  const [issue, setIssue] = useState<string>();
  const available = ready(state);
  const mayList = workAllowed(state) && supports(state, FaceFeature.WorkControl);
  const mayCreate = canCreateWork(state);
  useEffect(() => {
    if (!available || !mayList) return;
    let current = true;
    setIssue(undefined);
    void sdk.work.list(conversationId).then(page => { if (current) setCursor(page.next_before); })
      .catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [available, conversationId, mayList, sdk]);

  const works = workAllowed(state) ? Object.values(state.work)
    .filter(item => item !== undefined).filter(item => item.conversationId === conversationId) : [];
  return <div className="detail-stack">
    {mayCreate && <Button variant="primary" size="sm" className="justify-self-start" disabled={!available} onClick={() => setCreating(true)}>创建 Work</Button>}
    {works.length ? <ul className="activity-list">{works.map(item => <li key={item.detail.work_id}>
      <Button variant="quiet" className="activity-row" onClick={event =>
        onOpen({ kind: "work", id: item.detail.work_id, conversationId }, event.currentTarget)}>
        <strong>{displayText(item.detail.work_id)}</strong>
        <Badge variant="secondary">{outcome(item.detail.control_state ?? item.detail.status)}</Badge>
      </Button>
    </li>)}</ul> : <p className="panel-empty">暂无已同步的 Work。</p>}
    {mayList && cursor && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || operation.busy}
      onClick={() => void operation.run(async () => {
        const page = await sdk.work.list(conversationId, cursor);
        setCursor(page.next_before);
      })}>加载更多 Work</Button>}
    {(operation.issue || issue) && <p className="form-error" role="status">{operation.issue ?? issue}</p>}
    {creating && mayCreate && <CreateWorkSheet conversationId={conversationId} mobile={mobile} onClose={() => setCreating(false)}
      onCreated={id => {
        setCreating(false);
        onOpen({ kind: "work", id, conversationId });
      }} />}
  </div>;
}

function CreateWorkSheet({ conversationId, mobile, onClose, onCreated }: {
  conversationId: string; mobile: boolean; onClose: () => void; onCreated: (id: string) => void;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const submit = useOperation();
  const paging = useOperation();
  const [failedId, setFailed] = useState("");
  const [baselineId, setBaseline] = useState("");
  const [cursor, setCursor] = useState<string>();
  const [issue, setIssue] = useState<string>();
  const available = ready(state);
  useEffect(() => {
    if (!available) return;
    let current = true;
    setIssue(undefined);
    void sdk.executions.listTasks(conversationId, { statuses: ["failed", "succeeded"] }).then(page => {
      if (current) setCursor(page.next_cursor);
    }).catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [available, conversationId, sdk]);

  const sources = Object.values(state.tasks).filter(task => task !== undefined).filter(task =>
    task.conversation_id === conversationId && confirmedTerminal(task) && task.detail_mode === "transparent");
  const failures = sources.filter(task => task.status === "failed");
  const failed = failures.find(task => task.task_id === failedId);
  const baselines = sources.filter(task => task.status === "succeeded" && failed && task.hand_id !== failed.hand_id);
  const baseline = baselines.find(task => task.task_id === baselineId);

  const Modal = mobile ? Sheet : Dialog;
  const Content = mobile ? SheetContent : DialogContent;
  const Title = mobile ? SheetTitle : DialogTitle;
  const Description = mobile ? SheetDescription : DialogDescription;

  return <Modal open onOpenChange={open => { if (!open && !submit.busy) onClose(); }}>
    <Content {...(mobile ? { side: "bottom" as const } : {})} aria-label="创建 Work" aria-labelledby={undefined}>
      <form className={mobile ? "detail-stack p-4" : "detail-stack"} onSubmit={event => {
        event.preventDefault();
        if (!failed || !baseline || !available || !canCreateWork(state)) return;
        void submit.run(async () => {
          const detail = await sdk.work.create(conversationId, failed.task_id, baseline.task_id);
          onCreated(detail.work_id);
        });
      }}>
        <Title tabIndex={-1} data-initial-focus>创建跨设备只读 Work</Title>
        <Description>Work 仅核验两台设备上已确认终态的任务，读取获授权的状态、结果及有界日志。</Description>
        <label className="field-label">失败源任务
          <select value={failed?.task_id ?? ""} onChange={event => { setFailed(event.target.value); setBaseline(""); }}>
            <option value="">选择失败任务</option>
            {failures.map(task => <option key={task.task_id} value={task.task_id}>{displayText(`${task.hand_id} · ${task.tool} · ${task.task_id}`)}</option>)}
          </select>
        </label>
        <label className="field-label">成功基线任务
          <select value={baseline?.task_id ?? ""} disabled={!failed} onChange={event => setBaseline(event.target.value)}>
            <option value="">选择另一台 Hand 上的成功任务</option>
            {baselines.map(task => <option key={task.task_id} value={task.task_id}>{displayText(`${task.hand_id} · ${task.tool} · ${task.task_id}`)}</option>)}
          </select>
        </label>
        {failed && baselines.length === 0 && <p className="evidence-caption">当前页没有另一台 Hand 上的已确认成功任务。</p>}
        {cursor && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || paging.busy} onClick={() => void paging.run(async () => {
          const page = await sdk.executions.listTasks(conversationId, { cursor, statuses: ["failed", "succeeded"] });
          setCursor(page.next_cursor);
        })}>加载更多候选任务</Button>}
        {(submit.issue || paging.issue || issue) && <p className="form-error" role="status">{submit.issue ?? paging.issue ?? issue}</p>}
        <div className="evidence-actions">
          <Button size="sm" className="justify-self-start whitespace-normal" onClick={onClose} disabled={submit.busy}>返回</Button>
          <Button type="submit" variant="primary" disabled={!failed || !baseline || !available || submit.busy}>
            {submit.busy ? "等待 Mind 确认…" : "提交只读 Work"}
          </Button>
        </div>
      </form>
    </Content>
  </Modal>;
}

const conflictNotice = "Work 状态已更新，请核对最新可用动作";
type Work = NonNullable<FaceSDKState["work"][string]>["detail"];

function workActions(state: FaceSDKState, detail?: Work) {
  const active = detail?.status === "running" || detail?.status === "queued";
  const operator = can(state, "face:chat") && state.capabilities?.identity.profile !== "observer";
  const eligible = workAllowed(state) && operator && active;
  const control = eligible && state.detailMode === "transparent" && detail.control_allowed && supports(state, FaceFeature.WorkControl);
  return {
    takeover: Boolean(control && !detail.control_state),
    resume: Boolean(control && detail.control_state === "paused"),
    cancel: Boolean(eligible && detail.cancel_allowed && supports(state, FaceFeature.WorkCancel) && detail.control_state !== "cancelling"),
  };
}

export function WorkDetail({ target, onOpen, visible = true, currentReportId }: {
  target: ActivityTarget; onOpen: OpenActivity; visible?: boolean; currentReportId?: string;
}) {
  const { id, conversationId } = target;
  const sdk = useSDK();
  const state = useFaceState();
  const operation = useOperation();
  const [confirming, setConfirming] = useState(false);
  const [localAction, setLocalAction] = useState<"takeover" | "resume" | "cancel">();
  const [issue, setIssue] = useState<string>();
  const allowed = workAllowed(state);
  const available = ready(state);
  const view = state.work[id]?.conversationId === conversationId ? state.work[id] : undefined;
  const detail = view?.detail;
  useEffect(() => {
    if (!allowed || !available || !visible) return;
    let current = true;
    let stop: (() => void) | undefined;
    function syncVisibility() {
      stop?.();
      stop = undefined;
      if (document.visibilityState === "hidden") return;
      setIssue(undefined);
      void sdk.work.get(conversationId, id).catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
      const latest = sdk.getState().work[id]?.detail;
      if (!latest || latest.status === "running" || latest.status === "queued") {
        stop = sdk.work.watchWork(id, { conversationId, intervalMs: 2000, maxPolls: 60 });
      }
    }
    syncVisibility();
    document.addEventListener("visibilitychange", syncVisibility);
    return () => {
      current = false;
      document.removeEventListener("visibilitychange", syncVisibility);
      stop?.();
    };
  }, [allowed, available, conversationId, id, sdk, visible]);

  const actor = can(state, "face:chat") && state.capabilities?.identity.profile !== "observer";
  const actions = workActions(state, detail);
  const pending = operation.busy || view?.submitting;
  const settling = localAction === "takeover" || (view?.submitting && view.phase === "pausing");
  const terminal = detail && detail.status !== "running" && detail.status !== "queued";
  const status = terminal ? outcome(detail.status) :
    detail?.control_state === "cancelling" ? "取消中…" :
      localAction === "cancel" ? "等待 Mind 确认取消…" :
      detail?.control_state === "paused" ? "已接管" :
        settling || detail?.control_state === "stopping" ? "正在收束…" :
          detail ? outcome(detail.status) : "正在读取 Work…";

  function control(action: "takeover" | "resume" | "cancel") {
    const current = sdk.getState();
    const latest = current.work[id];
    if (!ready(current) || pending || latest?.submitting) return;
    if (!latest || latest.conversationId !== conversationId || !workActions(current, latest.detail)[action]) {
      setConfirming(false);
      setIssue(conflictNotice);
      return;
    }
    setConfirming(false);
    setIssue(undefined);
    const version = latest.detail.version;
    void operation.run(async () => {
      setLocalAction(action);
      try {
        await sdk.work[action](conversationId, id, version);
      } catch (error) {
        const code = errorCode(error);
        if ((code === "request_conflict" || code === "conflict") && sdk.getState().work[id]?.detail.version === version) {
          await sdk.work.get(conversationId, id).catch(() => {});
        }
        throw error;
      } finally {
        setLocalAction(undefined);
      }
    }, code => code === "request_conflict" || code === "conflict" ? conflictNotice : errorMessage(code));
  }

  if (!allowed) return <p>当前身份没有查看 Work 的权限。</p>;
  return <div className="detail-stack">
    <p className="evidence-caption">Work <code>{displayText(id)}</code></p>
    <p role="status"><Badge variant="secondary">{status}</Badge>{detail && <span className="numeric"> · 版本 {detail.version}</span>}</p>
    {(operation.issue || issue) && <p className="form-error" role="status">{operation.issue ?? issue}</p>}
    {detail?.steps.map(step => <section key={step.ordinal} className="grid min-w-0 gap-2.5 rounded-md border border-border bg-card p-2.5 shadow-xs wrap-anywhere">
      <h3>{step.ordinal === 1 ? "步骤 A · 失败诊断" : "步骤 B · 基线对照"}</h3>
      <dl className="evidence-meta">
        <dt>状态</dt><dd><Badge variant="secondary">{outcome(step.status)}</Badge></dd><dt>Hand</dt><dd>{displayText(step.hand_id)}</dd>
        {step.attempt_id && <><dt>当前尝试</dt><dd><code>{displayText(step.attempt_id)}</code></dd></>}
      </dl>
      {actor && state.detailMode === "transparent" && step.conclusion && <>
        <h4>已保存结论</h4><p className="projection-value">{displayText(step.conclusion)}</p>
      </>}
      <div className="evidence-actions">
        <Button size="sm" className="justify-self-start whitespace-normal" data-activity-link={`log:${step.task_id}`} onClick={event =>
          onOpen({ kind: "task", id: step.task_id, conversationId, evidence: "log" }, event.currentTarget)}>查看任务日志</Button>
        {reportsAllowed(state) && [...new Map((state.reports[conversationId]?.items ?? [])
          .filter(report => report.subject_kind === "task" && report.subject_id === step.task_id)
          .map(report => [report.report_id, report])).values()].map(report => <Button key={report.report_id} size="sm" data-activity-link={report.report_id}
            onClick={event => onOpen({ kind: "report", id: report.report_id, conversationId }, event.currentTarget)}>查看任务报告</Button>)}
        {actor && state.detailMode === "transparent" && step.evidence?.filter(ref => ref.kind !== "task_log").map(ref => {
          const next = evidenceTarget(state, conversationId, ref);
          return next && <Button key={`${ref.kind}:${ref.id}`} size="sm"
            data-activity-link={`${ref.kind}:${ref.id}`} onClick={event => onOpen(next, event.currentTarget)}>{ref.kind === "task_result" ? "查看任务结果" : "查看证据"}</Button>;
        })}
      </div>
    </section>)}
    {detail?.report_id && detail.report_id !== currentReportId && reportsAllowed(state) && <Button size="sm" className="justify-self-start whitespace-normal" data-activity-link="work-report" onClick={event =>
      onOpen({ kind: "report", id: detail.report_id!, conversationId }, event.currentTarget)}>查看 Work 报告</Button>}
    {actions.resume && <p className="evidence-caption">仅续办未完成步骤，保留已完成步骤。</p>}
    <div className="evidence-actions">
      {actions.takeover && <Button size="sm" className="justify-self-start whitespace-normal"
        disabled={pending || !available} onClick={() => control("takeover")}>接管</Button>}
      {actions.resume && <Button size="sm" className="justify-self-start whitespace-normal"
        disabled={pending || !available} onClick={() => control("resume")}>交还</Button>}
      {actions.cancel && <Button variant="destructive"
        disabled={pending || !available} onClick={() => setConfirming(true)}>永久取消</Button>}
    </div>
    {confirming && actions.cancel && <Dialog open onOpenChange={open => { if (!open) setConfirming(false); }}>
      <DialogContent aria-label="永久取消 Work" aria-labelledby={undefined} className="grid gap-3">
        <DialogTitle>永久取消此 Work？</DialogTitle>
        <DialogDescription>Mind 将收束此 Work 的执行并停止剩余步骤。已完成步骤、源任务和已提交报告会保留。此 Work 无法再次交还。</DialogDescription>
        <DialogFooter>
          <Button data-initial-focus onClick={() => setConfirming(false)}>返回 Work</Button>
          <Button variant="destructive" disabled={!available || pending} onClick={() => control("cancel")}>确认永久取消</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>}
  </div>;
}
