import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useEffect, useState } from "react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { ResultBlocks } from "../tools/ResultBlocks";
import { SafeLogView } from "../tools/SafeLogView";
import { confirmedTerminal, outcome, taskStatus, type ActivityTarget } from "./activityModel";

const activeRun = new Set(["created", "approved", "sent", "accepted", "running"]);
const cancelUnconfirmed = new Set(["task_stale", "hand_offline", "timeout", "command_timeout", "disconnected"]);

export function RunDetail({ target }: { target: ActivityTarget }) {
  const { conversationId, id } = target;
  const sdk = useSDK();
  const state = useFaceState();
  const cancel = useOperation();
  const [requested, setRequested] = useState(false);
  const [issue, setIssue] = useState<string>();
  const allowed = can(state, "face:runs:read");
  const available = ready(state);
  useEffect(() => {
    if (!allowed || !available) return;
    let current = true;
    setIssue(undefined);
    void sdk.executions.getRun(conversationId, id).catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [allowed, available, conversationId, id, sdk]);
  if (!allowed) return <p>当前身份没有查看执行的权限。</p>;
  const view = state.runs[id]?.conversationId === conversationId ? state.runs[id] : undefined;
  const run = view?.change ?? view?.summary;
  const showOutput = can(state, "face:runs:output") && state.detailMode === "transparent";
  const progress = view?.progress ?? [];
  return <div className="detail-stack">
    <p className="evidence-caption">前台执行 <code>{displayText(id)}</code></p>
    {run && <dl className="evidence-meta">
      <dt>状态</dt><dd><Badge variant="secondary">{outcome(run.status)}</Badge></dd><dt>Hand</dt><dd>{displayText(run.hand_id)}</dd>
      <dt>工具</dt><dd><code>{displayText(run.tool)}</code></dd><dt>耗时</dt><dd className="numeric">{run.duration_ms} ms</dd>
    </dl>}
    {(can(state, "face:runs:output") && (progress.length > 0 || view?.gap)) && <SafeLogView label="前台进度"
      text={progress.map(chunk => `[${chunk.kind}] ${chunk.data}`).join("")} gap={view?.gap} summary={!showOutput} />}
    {run && activeRun.has(run.status) && can(state, "face:runs:cancel") && <Button size="sm" className="justify-self-start whitespace-normal"
      disabled={cancel.busy || requested || !available} onClick={() => void cancel.run(async () => {
        await sdk.executions.cancelRun(conversationId, id);
        setRequested(true);
        await sdk.executions.getRun(conversationId, id);
      })}>取消执行</Button>}
    {run && (run.status === "cancel_requested" || (requested && activeRun.has(run.status)) || cancel.busy) &&
      <p role="status">等待取消确认…</p>}
    {(issue || cancel.issue) && <p className="form-error" role="status">{issue ?? cancel.issue}</p>}
  </div>;
}

function decodeLog(data: string): string {
  return new TextDecoder().decode(Uint8Array.from(atob(data), char => char.charCodeAt(0)));
}

export function TaskDetail({ target, openLog = target.evidence === "log", openResult = target.evidence === "result" }: {
  target: ActivityTarget; openLog?: boolean; openResult?: boolean;
}) {
  const { conversationId, id } = target;
  const sdk = useSDK();
  const state = useFaceState();
  const update = useOperation();
  const taskCancel = useOperation();
  const logRead = useOperation();
  const resultRead = useOperation();
  const [offsets, setOffsets] = useState([0]);
  const [showLog, setShowLog] = useState(openLog);
  const [showResult, setShowResult] = useState(openResult);
  const [waiting, setWaiting] = useState(false);
  const [issue, setIssue] = useState<string>();
  const [logIssue, setLogIssue] = useState<string>();
  const [resultIssue, setResultIssue] = useState<string>();
  const task = state.tasks[id]?.conversation_id === conversationId ? state.tasks[id] : undefined;
  const allowed = can(state, "face:tasks:read");
  const available = ready(state);
  const summary = state.detailMode !== "transparent" || task?.detail_mode !== "transparent";
  const resultAllowed = Boolean(task && allowed && !summary && confirmedTerminal(task) && supports(state, FaceFeature.TaskResults));
  const terminal = task && confirmedTerminal(task);
  const offset = offsets.at(-1) ?? 0;
  const page = state.taskLogs[id]?.[offset];
  const result = state.taskResults[id];

  useEffect(() => {
    if (!allowed || !available) return;
    let current = true;
    setIssue(undefined);
    void sdk.executions.getTask(conversationId, id).catch(error => { if (current) setIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [allowed, available, conversationId, id, sdk]);

  useEffect(() => {
    if (!allowed || !available || !showLog || page || offset !== 0) return;
    let current = true;
    setLogIssue(undefined);
    void sdk.executions.readTaskLog(conversationId, id).catch(error => { if (current) setLogIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [allowed, available, conversationId, id, offset, page, sdk, showLog]);

  useEffect(() => {
    if (!available || !resultAllowed || !showResult || result) return;
    let current = true;
    setResultIssue(undefined);
    void sdk.executions.getTaskResult(conversationId, id).catch(error => { if (current) setResultIssue(errorMessage(errorCode(error))); });
    return () => { current = false; };
  }, [available, conversationId, id, result, resultAllowed, sdk, showResult]);

  useEffect(() => {
    if (!waiting || terminal || !allowed || !available) return;
    let remaining = 15;
    let stopped = false;
    let timer: number;
    async function check() {
      if (document.visibilityState !== "hidden") {
        const latest = await sdk.executions.getTask(conversationId, id).catch(() => undefined);
        if (latest && confirmedTerminal(latest)) return;
      }
      if (!stopped && --remaining > 0) timer = window.setTimeout(() => void check(), 2000);
    }
    timer = window.setTimeout(() => void check(), 2000);
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [allowed, available, conversationId, id, sdk, terminal, waiting]);

  if (!allowed) return <p>当前身份没有查看任务的权限。</p>;
  return <div className="detail-stack">
    <p className="evidence-caption">后台任务 <code>{displayText(id)}</code></p>
    {task && <dl className="evidence-meta">
      <dt>状态</dt><dd><Badge variant="secondary">{taskStatus(task)}</Badge></dd><dt>Hand</dt><dd>{displayText(task.hand_id)}</dd>
      <dt>工具</dt><dd><code>{displayText(task.tool)}</code></dd>
      <dt>日志大小</dt><dd className="numeric">{task.log_bytes} B {task.truncated && <Badge variant="warning">已截断</Badge>}</dd>
    </dl>}
    <div className="evidence-actions">
      <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || update.busy}
        onClick={() => void update.run(() => sdk.executions.getTask(conversationId, id))}>刷新任务状态</Button>
      {task && !terminal && can(state, "face:tasks:cancel") && <Button size="sm" className="justify-self-start whitespace-normal"
        disabled={!available || taskCancel.busy || waiting} onClick={() => void taskCancel.run(async () => {
          try {
            await sdk.executions.cancelTask(conversationId, id);
            setWaiting(true);
          } catch (error) {
            if (cancelUnconfirmed.has(errorCode(error))) setWaiting(true);
            throw error;
          }
        }, code => cancelUnconfirmed.has(code) ? "暂未收到 Hand 确认，请查看任务状态。" : errorMessage(code))}>取消任务</Button>}
    </div>
    {(waiting || taskCancel.busy) && !terminal && <p role="status">等待 Hand 对账确认</p>}
    {(!terminal && taskCancel.issue || update.issue || issue) &&
      <p className="form-error" role="status">{(!terminal && taskCancel.issue) || update.issue || issue}</p>}
    <section className="evidence-section">
      <Button size="sm" className="justify-self-start whitespace-normal" aria-expanded={showLog} onClick={() => setShowLog(!showLog)}>任务日志</Button>
      {showLog && <>
        {summary && !page && <p className="evidence-banner">摘要模式：仅可查看元数据</p>}
        {page && <>
          <p className="numeric evidence-caption">偏移 {page.offset} B · 下一偏移 {page.next_offset} B · EOF {page.eof ? "是" : "否"}</p>
          <SafeLogView label="后台日志" text={summary ? undefined : decodeLog(page.data)}
            bytes={page.data_bytes ?? page.next_offset - page.offset} digest={page.digest} truncated={page.truncated} summary={summary} />
        </>}
        <div className="evidence-actions">
          {offsets.length > 1 && <Button size="sm" className="justify-self-start whitespace-normal" disabled={logRead.busy}
            onClick={() => setOffsets(offsets.slice(0, -1))}>上一页日志</Button>}
          {page && !page.eof && page.next_offset > page.offset && <Button size="sm" className="justify-self-start whitespace-normal"
            disabled={logRead.busy || !available} onClick={() => void logRead.run(async () => {
              await sdk.executions.readTaskLog(conversationId, id, page.next_offset);
              setOffsets([...offsets, page.next_offset]);
            })}>下一页日志</Button>}
          {(!page || (page.eof && !terminal)) && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || logRead.busy}
            onClick={() => void logRead.run(async () => {
              setLogIssue(undefined);
              await sdk.executions.readTaskLog(conversationId, id, offset);
            })}>{page ? "刷新当前日志页" : "读取日志"}</Button>}
        </div>
        {(logRead.issue || logIssue) && <p className="form-error" role="status">{logRead.issue ?? logIssue}</p>}
      </>}
    </section>
    {resultAllowed && <section className="evidence-section">
      <Button size="sm" className="justify-self-start whitespace-normal" aria-expanded={showResult} onClick={() => setShowResult(!showResult)}>结构化任务结果</Button>
      {showResult && <>
        {result && (result.length ? <ResultBlocks blocks={result} conversationId={conversationId} /> : <p className="evidence-caption">没有结构化结果。</p>)}
        {!result && resultIssue && <Button size="sm" className="justify-self-start whitespace-normal" disabled={!available || resultRead.busy}
          onClick={() => void resultRead.run(async () => {
            await sdk.executions.getTaskResult(conversationId, id);
            setResultIssue(undefined);
          })}>重试读取任务结果</Button>}
        {(resultRead.issue || resultIssue) && <p className="form-error" role="status">{resultRead.issue ?? resultIssue}</p>}
      </>}
    </section>}
  </div>;
}
