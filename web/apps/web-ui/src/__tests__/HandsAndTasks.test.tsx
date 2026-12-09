import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, FaceCommandError, type FaceReport, type TaskLogResult, type TaskSummary } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { ActivityPanel } from "../features/activity/ActivityPanel";
import { RunDetail, TaskDetail } from "../features/activity/ExecutionDetails";
import { App } from "../App";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, phaseConversation, phaseNow, phaseOnline, sdkFixture } from "./fixture";

const task: TaskSummary = {
  task_id: "task-1", conversation_id: "conv-1", hand_id: "offline", status: "succeeded", tool: "compile",
  args_digest: "sha256:args", created_at: phaseNow, finished_at: phaseNow, updated_at: phaseNow,
  detail_mode: "transparent", stale: false, truncated: false, log_bytes: 9,
};
const target = { kind: "task", id: "task-1", conversationId: "conv-1" } as const;
const report: FaceReport = {
  report_id: "report-1", subject_id: "task-1", subject_kind: "task", report_kind: "task_terminal",
  outcome: "succeeded", needs_action: true, evidence: [{ kind: "task_log", id: "task-1" }],
  created_at: phaseNow, finished_at: phaseNow,
};

test("Hand picker 保留已确认设备和草稿，busy 后可重试，Esc 归还焦点", async () => {
  const user = userEvent.setup();
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(
    ["face:hands:read", "face:tasks:read", "face:sessions:read", "face:sessions:write", "face:chat"], [FaceFeature.HandSelection]),
    hands: {
      "hand-a": { hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64" },
      "hand-b": { hand_id: "hand-b", connected: true, hostname: "B", os: "linux", arch: "amd64" },
    },
    tasks: { "task-1": task }, drafts: { "conv-1": { text: "构建草稿" } },
  });
  const response = deferred<Awaited<ReturnType<typeof sdk.hands.select>>>();
  sdk.hands.select = vi.fn()
    .mockImplementationOnce(() => response.promise)
    .mockImplementationOnce(async () => {
      patch({ conversations: [{ ...phaseConversation, active_hand: "hand-b" }] });
      return { conversation_id: "conv-1", active_hand: "hand-b" };
    });
  render(<App sdk={sdk} />);
  const pill = screen.getByRole("button", { name: /设备 hand-a/ });
  await user.click(pill);
  const picker = screen.getByRole("dialog", { name: "切换设备" });
  expect(within(picker).getByText("离线")).toBeInTheDocument();
  const switcher = within(picker).getByRole("button", { name: "切换到 hand-b" });
  expect(switcher).toHaveAttribute("type", "button");
  expect(within(switcher).getByText("hand-b")).toBeInTheDocument();
  switcher.focus();
  await user.keyboard("{Enter}");
  expect(pill).toHaveAccessibleName(/设备 hand-a/);
  expect(switcher).toBeDisabled();
  await act(async () => response.reject(new FaceCommandError("busy")));
  expect(await within(picker).findByText(/请在回复结束后切换/)).toBeInTheDocument();
  expect(pill).toHaveAccessibleName(/设备 hand-a/);
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("构建草稿");
  await user.click(switcher);
  expect(pill).toHaveAccessibleName(/设备 hand-b/);
  act(() => { picker.dispatchEvent(new Event("cancel", { cancelable: true })); });
  expect(pill).toHaveFocus();
});

function taskFixture(summary = false) {
  const fixture = sdkFixture({ ...phaseOnline, detailMode: summary ? "summary" : "transparent",
    capabilities: access(["face:sessions:read", "face:tasks:read"], [FaceFeature.Reports, FaceFeature.TaskResults]),
    tasks: { "task-1": task },
  });
  const { sdk, patch } = fixture;
  sdk.executions.getTask = vi.fn(async () => task);
  sdk.executions.readTaskLog = vi.fn(async (_conversation, id, offset = 0) => {
    const page: TaskLogResult = { task_id: id, offset, next_offset: offset === 0 ? 6 : 9,
      data: offset === 0 ? "5pys5paH" : "ZW5k", data_bytes: offset === 0 ? 6 : 3,
      digest: "sha256:log", eof: offset > 0, truncated: true };
    patch({ taskLogs: { [id]: { ...sdk.getState().taskLogs[id], [offset]: page } } });
    return page;
  });
  return fixture;
}

test("任务按服务端字节偏移向前向后分页，切到摘要模式立即隐藏正文", async () => {
  const { sdk, patch } = taskFixture();
  const user = userEvent.setup();
  render(<SDKProvider sdk={sdk}><TaskDetail target={target} /></SDKProvider>);
  expect(screen.getByText("已确认终态 · 已完成")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "任务日志" }));
  expect(await screen.findByText("本文")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "下一页日志" }));
  expect(sdk.executions.readTaskLog).toHaveBeenLastCalledWith("conv-1", "task-1", 6);
  expect(screen.getByText(/偏移 6 B.*EOF 是/)).toBeInTheDocument();
  expect(screen.getByText("end")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "上一页日志" }));
  expect(screen.getByText("本文")).toBeInTheDocument();
  act(() => patch({ detailMode: "summary" }));
  expect(screen.queryByText("本文")).not.toBeInTheDocument();
  expect(screen.getByText("摘要模式：仅可查看元数据")).toBeInTheDocument();
  expect(screen.getByText("sha256:log")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "取消任务" })).not.toBeInTheDocument();
});

test("报告按 ID 去重、支持游标继续读取，来源直达任务日志并恢复列表位置", async () => {
  const { sdk, patch } = taskFixture(true);
  const user = userEvent.setup();
  sdk.reports.loadMore = vi.fn().mockResolvedValue(undefined);
  patch({ reports: { "conv-1": { items: [report, report], olderCursor: "older" } } });
  render(<SDKProvider sdk={sdk}><ActivityPanel conversationId="conv-1" mobile onClose={vi.fn()} /></SDKProvider>);
  await user.click(screen.getByRole("tab", { name: "报告" }));
  await user.click(screen.getByRole("button", { name: "加载更多报告" }));
  expect(sdk.reports.loadMore).toHaveBeenCalledWith("conv-1");
  const pane = screen.getByRole("tabpanel");
  pane.scrollTop = 77;
  const row = screen.getByRole("button", { name: /任务终态报告/ });
  await user.click(row);
  expect(screen.getByText("报告事实（已提交）")).toBeInTheDocument();
  expect(screen.getByText("底层证据可读性")).toBeInTheDocument();
  expect(await within(screen.getByRole("region", { name: "来源详情" })).findByText(/偏移 0 B/)).toBeInTheDocument();
  expect(sdk.executions.readTaskLog).toHaveBeenCalledTimes(1);
  const sourceLink = screen.getByRole("button", { name: "打开来源任务" });
  const detailPane = sourceLink.closest<HTMLElement>("[data-scroll-anchor]")!;
  detailPane.scrollTop = 42;
  await user.click(sourceLink);
  expect(await screen.findByText("摘要模式：仅可查看元数据")).toBeInTheDocument();
  expect(await screen.findByText(/偏移 0 B/)).toBeInTheDocument();
  expect(screen.queryByText("本文")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "← 返回" }));
  expect(detailPane.scrollTop).toBe(42);
  expect(screen.getByRole("button", { name: "打开来源任务" })).toHaveFocus();
  await user.click(screen.getByRole("button", { name: "← 返回" }));
  expect(pane.scrollTop).toBe(77);
  expect(row).toHaveFocus();
});

test("前台执行仅在 cancel scope 下可取消，输出单独按权限显示", async () => {
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(["face:runs:read", "face:runs:output"]),
    runs: { "run-1": { conversationId: "conv-1", change: { run_id: "run-1", hand_id: "hand-a", tool: "compile",
      status: "running", duration_ms: 0 }, progress: [{ conversation_id: "conv-1", run_id: "run-1", seq: 2,
      kind: "stdout", data: "compile output", gap: true }], gap: true } },
  });
  sdk.executions.getRun = vi.fn().mockResolvedValue(undefined);
  render(<SDKProvider sdk={sdk}><RunDetail target={{ kind: "run", id: "run-1", conversationId: "conv-1" }} /></SDKProvider>);
  expect(screen.getByText("存在进度缺口")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "取消执行" })).not.toBeInTheDocument();
  act(() => patch({ capabilities: access(["face:runs:read", "face:runs:cancel"]) }));
  expect(screen.getByRole("button", { name: "取消执行" })).toBeEnabled();
  expect(screen.queryByText(/compile output/)).not.toBeInTheDocument();
});

test("任务取消等待 Hand 对账，收到确认终态才停止等待", async () => {
  const { sdk, patch } = taskFixture();
  const running = { ...task, status: "running", finished_at: undefined } as const;
  patch({ tasks: { "task-1": running }, capabilities: access(["face:tasks:read", "face:tasks:cancel"]) });
  sdk.executions.getTask = vi.fn().mockResolvedValue(running);
  const cancelled = { ...task, status: "cancelled" } as const;
  const response = deferred<Awaited<ReturnType<typeof sdk.executions.cancelTask>>>();
  sdk.executions.cancelTask = vi.fn(() => response.promise);
  render(<SDKProvider sdk={sdk}><TaskDetail target={target} /></SDKProvider>);
  expect(screen.getByText("运行中")).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "取消任务" }));
  expect(sdk.executions.cancelTask).toHaveBeenCalledExactlyOnceWith("conv-1", "task-1");
  expect(screen.getByRole("button", { name: "取消任务" })).toBeDisabled();
  await act(async () => {
    const stale = { ...running, stale: true };
    patch({ tasks: { "task-1": stale } });
    response.reject(new FaceCommandError("task_stale"));
  });
  expect(screen.getByText("待对账")).toBeInTheDocument();
  expect(screen.getByText("等待 Hand 对账确认")).toBeInTheDocument();
  expect(screen.getByText("暂未收到 Hand 确认，请查看任务状态。")).toBeInTheDocument();
  act(() => patch({ tasks: { "task-1": cancelled } }));
  expect(screen.getByText("已确认终态 · 已取消")).toBeInTheDocument();
  expect(screen.queryByText("等待 Hand 对账确认")).not.toBeInTheDocument();
});

test("桌面设备入口可打开完整设备能力和工作目录投影", async () => {
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(["face:hands:read", "face:sessions:read"]),
    hands: { "hand-a": { hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64" } },
  });
  sdk.hands.get = vi.fn(async id => {
    const device = { ...sdk.getState().hands[id]!, work_dir: "/build/workspace",
      tools: [{ name: "compile", description: "构建设备工具", parameters: null }] };
    patch({ hands: { [id]: device } });
    return device;
  });
  render(<App sdk={sdk} />);
  await userEvent.click(screen.getByRole("button", { name: /设备 hand-a/ }));
  await userEvent.click(screen.getByRole("button", { name: "查看全部设备" }));
  await userEvent.click(screen.getByRole("button", { name: "查看能力" }));
  expect(sdk.hands.get).toHaveBeenCalledWith("hand-a");
  expect(screen.getByText("/build/workspace")).toBeInTheDocument();
  expect(screen.getByText(/构建设备工具/)).toBeInTheDocument();
});
