import { FaceFeature, type FaceReportEvidenceRef, type FaceSDKState, type TaskSummary } from "@half-pi/face-web-sdk";
import { can, displayText, supports } from "../../sdk/presentation";

export type DetailKind = "approval" | "run" | "task" | "work" | "report";
export type ActivityTabKind = DetailKind | "files";
export interface ActivityTarget {
  kind: DetailKind;
  id: string;
  conversationId: string;
  evidence?: "log" | "result";
  expiredApproval?: boolean;
}
export type OpenActivity = (target: ActivityTarget, opener?: HTMLElement) => void;
export type Report = NonNullable<FaceSDKState["reports"][string]>["items"][number];

export function reportsAllowed(state: FaceSDKState) {
  return supports(state, FaceFeature.Reports) && can(state, "face:sessions:read") &&
    (can(state, "face:tasks:read") || can(state, "face:approve"));
}

export function workAllowed(state: FaceSDKState) {
  return supports(state, FaceFeature.Work) && can(state, "face:sessions:read") && can(state, "face:tasks:read");
}

export function filesAllowed(state: FaceSDKState) {
  return can(state, "face:sessions:read") && supports(state, FaceFeature.Artifacts);
}

export function showActivity(state: FaceSDKState, kind: ActivityTabKind): boolean {
  switch (kind) {
    case "approval": return can(state, "face:approve");
    case "run": return can(state, "face:runs:read");
    case "task": return can(state, "face:tasks:read");
    case "work": return workAllowed(state);
    case "report": return reportsAllowed(state);
    case "files": return filesAllowed(state);
  }
}

export function evidenceTarget(state: FaceSDKState, conversationId: string, evidence: Readonly<FaceReportEvidenceRef>): ActivityTarget | undefined {
  if (evidence.kind === "run" && can(state, "face:runs:read")) {
    return { kind: "run", id: evidence.id, conversationId };
  }
  if (can(state, "face:tasks:read")) {
    if (evidence.kind === "task_log") return { kind: "task", id: evidence.id, conversationId, evidence: "log" };
    if (evidence.kind === "task_result" && supports(state, FaceFeature.TaskResults) && state.detailMode === "transparent") {
      return { kind: "task", id: evidence.id, conversationId, evidence: "result" };
    }
    if (evidence.kind === "task_status") return { kind: "task", id: evidence.id, conversationId };
  }
}

export function confirmedTerminal(task: Readonly<TaskSummary>) {
  return !task.stale && Boolean(task.finished_at) && task.status !== "pending" && task.status !== "running";
}

export function taskStatus(task: Readonly<TaskSummary>): string {
  if (task.stale) return "待对账";
  if (task.status === "pending") return "启动中";
  if (task.status === "running") return "运行中";
  return confirmedTerminal(task) ? `已确认终态 · ${outcome(task.status)}` : "待对账";
}

const labels: Record<string, string> = {
  succeeded: "已完成", pending: "待处理", running: "运行中", failed: "失败", cancelled: "已取消",
  timed_out: "超时", accepted: "已接纳", sent: "已派发", lost: "已丢失", paused: "已接管",
  stopping: "正在收束…", cancelling: "取消中…", cancel_requested: "等待取消确认",
  created: "已创建", approved: "已批准", rejected: "已拒绝", queued: "排队中", interrupted: "已中断",
  expired: "已过期", skipped: "已跳过", start_not_admitted: "启动未接纳",
};

export function outcome(value: string) {
  return Object.hasOwn(labels, value) ? labels[value] : displayText(value);
}
