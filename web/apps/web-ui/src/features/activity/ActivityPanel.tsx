import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ClipboardList, X } from "lucide-react";
import { useEffect, useState } from "react";
import { type FaceSDKState } from "@half-pi/face-web-sdk";
import { Slot } from "../../extensions/slots";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, pendingApprovals, ready, relativeTimestamp } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { WorkPanel } from "../work/WorkPanel";
import { ActivityInspector, useActivityInspector } from "./ActivityInspector";
import { ArtifactsPanelView } from "./ArtifactsPanelView";
import { ReportRows, ReportsView } from "./ReportsView";
import { outcome, reportsAllowed, showActivity, taskStatus, type ActivityTabKind, type DetailKind, type ActivityTarget, type OpenActivity } from "./activityModel";

const tabs = [
  { id: "approval", label: "审批" }, { id: "run", label: "执行" }, { id: "task", label: "任务" },
  { id: "work", label: "Work" }, { id: "report", label: "报告" }, { id: "files", label: "文件" },
] as const;

export function ActivityPanel({ conversationId, mobile = false, onClose, onOpenConversation, initialTarget }: {
  conversationId?: string;
  mobile?: boolean;
  onClose: () => void;
  onOpenConversation?: (id: string) => void;
  initialTarget?: ActivityTarget;
}) {
  const state = useFaceState();
  const [requested, setRequested] = useState<ActivityTabKind>(initialTarget?.kind ?? "approval");
  const navigation = useActivityInspector(initialTarget);
  const visible = tabs.filter(({ id }) => showActivity(state, id));
  const tab = visible.find(item => item.id === requested) ?? visible[0];
  const count = pendingApprovals(state, conversationId).length;

  return <section className="activity-panel" aria-label="活动">
    <header className="panel-header"><h2>活动</h2>
      <Button variant="quiet" size="icon" aria-label="关闭活动" data-initial-focus onClick={onClose}><X size={18} aria-hidden="true" /></Button>
    </header>
    <div className="activity-index" hidden={Boolean(navigation.active && !mobile)}>
      {tab ? <Tabs value={tab.id} onValueChange={value => setRequested(value as ActivityTabKind)}
        className="flex min-h-0 flex-1 flex-col">
        <TabsList aria-label="活动分类" className="shrink-0 px-2">
          {visible.map(({ id, label }) => <TabsTrigger key={id} value={id} className="gap-1 px-1.5 text-[13px]">
            {label}{id === "approval" && count > 0 && <Badge variant="warning">{count}</Badge>}
          </TabsTrigger>)}
        </TabsList>
        <Slot name="activity-tabs" context={{ conversationId }} />
        {visible.map(({ id }) => <TabsContent key={id} value={id} className="panel-body" data-scroll-anchor>
          {tab.id === id && (id === "files"
            ? <ArtifactsPanelView key={conversationId ?? "__none__"} conversationId={conversationId} />
            : conversationId
              ? <ActivityList key={conversationId} id={conversationId} tab={id} mobile={mobile} onOpen={navigation.open} />
              : <p className="panel-empty">打开已有对话后查看活动。</p>)}
        </TabsContent>)}
      </Tabs> : <p className="panel-empty">当前身份没有可查看的活动。</p>}
    </div>
    <ActivityInspector navigation={navigation} mobile={mobile} onOpenConversation={onOpenConversation} />
  </section>;
}

function ActivityList({ id, tab, mobile, onOpen }: { id: string; tab: DetailKind; mobile: boolean; onOpen: OpenActivity }) {
  const state = useFaceState();
  if (tab === "approval") return <ApprovalList state={state} id={id} onOpen={onOpen} />;
  if (tab === "task") return <TaskList id={id} onOpen={onOpen} />;
  if (tab === "work") return <WorkPanel conversationId={id} onOpen={onOpen} mobile={mobile} />;
  if (tab === "report") return <ReportsView conversationId={id} onOpen={onOpen} />;
  const runs = Object.values(state.runs).flatMap(item => {
    const run = item?.change ?? item?.summary;
    return item?.conversationId === id && run ? [run] : [];
  });
  return runs.length ? <ul className="activity-list">{runs.map(run => <li key={run.run_id}>
    <Button variant="quiet" className="activity-row" onClick={event => onOpen({ kind: "run", id: run.run_id, conversationId: id }, event.currentTarget)}>
      <strong><code>{displayText(run.tool)}</code></strong><Badge variant="secondary">{outcome(run.status)}</Badge>
      <span className="item-detail">{displayText(run.hand_id)} · <span className="numeric">{run.duration_ms} ms</span></span>
    </Button>
  </li>)}</ul> : <p className="panel-empty">暂无已同步执行。</p>;
}

function TaskList({ id, onOpen }: { id: string; onOpen: OpenActivity }) {
  const sdk = useSDK();
  const state = useFaceState();
  const operation = useOperation();
  const [issue, setIssue] = useState<string>();
  const [cursor, setCursor] = useState<string>();
  const available = ready(state);
  useEffect(() => {
    if (!available) return;
    let current = true;
    setIssue(undefined);
    void sdk.executions.listTasks(id).then(page => { if (current) setCursor(page.next_cursor); })
      .catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [available, id, sdk]);
  const tasks = Object.values(state.tasks).filter(task => task?.conversation_id === id);
  return <div className="detail-stack">
    {(issue || operation.issue) && <p className="form-error" role="status">{operation.issue ?? issue}</p>}
    {tasks.length ? <ul className="activity-list">{tasks.map(task => task && <li key={task.task_id}>
      <Button variant="quiet" className="activity-row" onClick={event => onOpen({ kind: "task", id: task.task_id, conversationId: id }, event.currentTarget)}>
        <strong><code>{displayText(task.tool)}</code></strong><Badge variant="secondary">{taskStatus(task)}</Badge>
        <span className="item-detail">{displayText(task.hand_id)} · <time dateTime={task.updated_at}>{relativeTimestamp(task.updated_at)}</time></span>
      </Button>
    </li>)}</ul> : <p className="panel-empty">暂无已同步任务。</p>}
    {cursor && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || operation.busy}
      onClick={() => void operation.run(async () => {
        const page = await sdk.executions.listTasks(id, { cursor });
        setCursor(page.next_cursor);
      })}>加载更多任务</Button>}
  </div>;
}

function ApprovalList({ state, id, onOpen }: { state: FaceSDKState; id?: string; onOpen: OpenActivity }) {
  const approvals = pendingApprovals(state, id).sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at));
  const resolved = id && can(state, "face:approve") ? Object.values(state.approvals).flatMap(card =>
    card?.conversationId === id && card.resolution ? [{ resolution: card.resolution, request: card.request }] : []) : [];
  return <div className="detail-stack">
    {approvals.length ? <ul className="activity-list">{approvals.map(approval => <li key={approval.approval_id}>
      <Button variant="quiet" className="activity-row" onClick={event =>
        onOpen({ kind: "approval", id: approval.approval_id, conversationId: approval.conversation_id }, event.currentTarget)}>
        <strong><code>{displayText(approval.tool)}</code></strong>
        <Badge variant="warning">{approval.delegation ? "委派证据单次审批" : "待单次审批"}</Badge>
        <span className="item-detail">{displayText(state.conversations.find(item =>
          item.conversation_id === approval.conversation_id)?.name || "对话")}</span>
      </Button>
    </li>)}</ul> : <p className="panel-empty">暂无已同步的待审批事项。</p>}
    {id && resolved.length > 0 && <><h3>已裁决审批</h3>
      <ul className="activity-list">{resolved.map(({ resolution, request }) => <li key={resolution.approval_id}>
        <Button variant="quiet" className="activity-row" onClick={event =>
          onOpen({ kind: "approval", id: resolution.approval_id, conversationId: id }, event.currentTarget)}>
          <strong>{displayText(request?.tool ?? resolution.approval_id)}</strong>
          <Badge variant="secondary">{resolution.decision.startsWith("allow") ? "已允许" : "已拒绝"}</Badge>
        </Button>
      </li>)}</ul></>}
  </div>;
}

export function PendingView({ onOpen }: { onOpen: (id: string) => void }) {
  const state = useFaceState();
  const navigation = useActivityInspector();
  const allowed = can(state, "face:approve");
  const currentSynced = state.approvalConversationIds.includes(state.selection.id);
  const recent = state.approvalConversationIds.length - Number(currentSynced);
  const reports = reportsAllowed(state) ? Object.entries(state.reports).flatMap(([conversationId, feed]) =>
    feed?.items.filter(report => report.needs_action).map(report => ({ conversationId, report })) ?? []) : [];
  return <section className="activity-panel" aria-label="待处理">
    <header className="panel-header"><h2><ClipboardList size={19} />待处理</h2>
      {can(state, "face:sessions:read") && state.conversations.length > 0 && <label className="pending-switch">
        <span className="sr-only">切换对话</span>
        <select disabled={!ready(state)} value=""
          onChange={event => { if (event.target.value) onOpen(event.target.value); }}>
          <option value="">选择最近对话</option>
          {state.conversations.map(item => <option key={item.conversation_id} value={item.conversation_id}>
            {displayText(item.name || "未命名对话")}
          </option>)}
        </select>
      </label>}
    </header>
    <div className="panel-body pending-body" data-scroll-anchor tabIndex={-1}>
      {allowed && <>
        <p className="sync-scope">审批范围 · 已同步{currentSynced ? "当前及最近" : "最近"} <span className="numeric">{recent}</span> 个可读会话</p>
        <ApprovalList state={state} onOpen={navigation.open} />
      </>}
      {reports.length > 0 && <><h3>需关注的报告</h3><ReportRows rows={reports} onOpen={navigation.open} /></>}
      {!allowed && !reports.length && <p className="panel-empty">暂无可见的待处理事项。</p>}
    </div>
    <ActivityInspector navigation={navigation} mobile onOpenConversation={onOpen} />
  </section>;
}
