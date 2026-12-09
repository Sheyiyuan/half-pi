import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, FaceCommandError, type FaceWork, type TaskSummary } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { WorkDetail, WorkPanel } from "../features/work/WorkPanel";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, phaseNow, phaseOnline, sdkFixture } from "./fixture";

const features = [FaceFeature.Work, FaceFeature.WorkControl, FaceFeature.WorkCancel, FaceFeature.Reports];
const capabilities = access(["face:sessions:read", "face:tasks:read", "face:chat"], features);
const target = { kind: "work", id: "work-1", conversationId: "conv-1" } as const;
const initial: FaceWork = {
  work_id: "work-1", version: 3, status: "running", control_allowed: true, cancel_allowed: true,
  steps: [{ ordinal: 1, hand_id: "hand-a", task_id: "failed-1", status: "succeeded", conclusion: "失败原因已保存" },
    { ordinal: 2, hand_id: "hand-b", task_id: "good-1", status: "running", attempt_id: "attempt-2" }],
};

function source(task_id: string, hand_id: string, status: TaskSummary["status"], extra: Partial<TaskSummary> = {}): TaskSummary {
  return { task_id, hand_id, status, conversation_id: "conv-1", tool: "build", args_digest: "sha256:args",
    detail_mode: "transparent", created_at: phaseNow, updated_at: phaseNow, finished_at: phaseNow,
    stale: false, truncated: false, log_bytes: 0, ...extra };
}

function detailFixture(detail = initial) {
  const fixture = sdkFixture({ ...phaseOnline, capabilities, work: { "work-1": { conversationId: "conv-1", detail } } });
  const { sdk, patch } = fixture;
  function update(next: FaceWork) {
    patch({ work: { "work-1": { conversationId: "conv-1", detail: next } } });
    return next;
  }
  sdk.work.get = vi.fn().mockResolvedValue(detail);
  const stop = vi.fn();
  sdk.work.watchWork = vi.fn(() => stop);
  return { ...fixture, update, stop };
}

test("创建 Work 只接受同会话已确认终态的失败任务和不同 Hand 上的成功基线", async () => {
  const user = userEvent.setup();
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities, tasks: {
    failed: source("failed-1", "hand-a", "failed"),
    stale: source("stale-1", "hand-b", "failed", { stale: true }),
    pending: source("recent-1", "hand-b", "pending", { finished_at: undefined }),
    same: source("same-1", "hand-a", "succeeded"),
    foreign: source("foreign-1", "hand-b", "succeeded", { conversation_id: "other" }),
    unverified: source("unknown-1", "hand-b", "succeeded", { finished_at: undefined }),
    restricted: source("restricted-1", "hand-b", "succeeded", { detail_mode: "summary" }),
    good: source("good-1", "hand-b", "succeeded"),
  } });
  sdk.work.list = vi.fn().mockResolvedValue({ works: [] });
  sdk.executions.listTasks = vi.fn().mockResolvedValue({ tasks: [] });
  sdk.work.create = vi.fn().mockResolvedValue(initial);
  const onOpen = vi.fn();
  render(<SDKProvider sdk={sdk}><WorkPanel conversationId="conv-1" mobile onOpen={onOpen} /></SDKProvider>);
  await user.click(screen.getByRole("button", { name: "创建 Work" }));
  const dialog = screen.getByRole("dialog", { name: "创建 Work" });
  const failure = within(dialog).getByRole("combobox", { name: "失败源任务" });
  const baseline = within(dialog).getByRole("combobox", { name: "成功基线任务" });
  expect(baseline).toBeDisabled();
  expect(within(failure).getAllByRole("option")).toHaveLength(2);
  await user.selectOptions(failure, "failed-1");
  expect(within(baseline).getAllByRole("option")).toHaveLength(2);
  const submit = within(dialog).getByRole("button", { name: "提交只读 Work" });
  expect(submit).toBeDisabled();
  await user.selectOptions(baseline, "good-1");
  expect(within(dialog).getByText(/仅读取|仅核验/)).toBeInTheDocument();
  await user.click(submit);
  expect(sdk.work.create).toHaveBeenCalledExactlyOnceWith("conv-1", "failed-1", "good-1");
  expect(onOpen).toHaveBeenCalledWith(target);
});

test("接管等待 paused、交还保留已完成步骤，永久取消需要显式确认与权威终态", async () => {
  const user = userEvent.setup();
  const { sdk, update } = detailFixture();
  const takeover = deferred<FaceWork>();
  sdk.work.takeover = vi.fn(() => takeover.promise);
  sdk.work.resume = vi.fn(async () => update({ ...initial, version: 6 }));
  const cancel = deferred<FaceWork>();
  sdk.work.cancel = vi.fn(() => cancel.promise);
  const onOpen = vi.fn();
  render(<SDKProvider sdk={sdk}><WorkDetail target={target} onOpen={onOpen} /></SDKProvider>);

  await user.click(screen.getByRole("button", { name: "接管" }));
  expect(sdk.work.takeover).toHaveBeenCalledExactlyOnceWith("conv-1", "work-1", 3);
  expect(screen.getByText("正在收束…")).toBeInTheDocument();
  expect(screen.queryByText("已接管")).not.toBeInTheDocument();
  await act(async () => takeover.resolve(update({ ...initial, version: 4, control_state: "stopping" })));
  expect(screen.getByText("正在收束…")).toBeInTheDocument();
  act(() => { update({ ...initial, version: 5, control_state: "paused" }); });
  expect(screen.getByText("已接管")).toBeInTheDocument();
  expect(screen.getByText("仅续办未完成步骤，保留已完成步骤。")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "交还" }));
  expect(sdk.work.resume).toHaveBeenCalledExactlyOnceWith("conv-1", "work-1", 5);
  expect(screen.getByText("失败原因已保存")).toBeInTheDocument();
  expect(screen.getByText("attempt-2")).toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: "永久取消" }));
  const modal = screen.getByRole("dialog", { name: "永久取消 Work" });
  expect(within(modal).getByRole("button", { name: "返回 Work" })).toHaveFocus();
  expect(within(modal).getByText(/停止剩余步骤/)).toBeInTheDocument();
  expect(sdk.work.cancel).not.toHaveBeenCalled();
  act(() => { update({ ...initial, version: 7 }); });
  await user.click(within(modal).getByRole("button", { name: "确认永久取消" }));
  expect(sdk.work.cancel).toHaveBeenCalledExactlyOnceWith("conv-1", "work-1", 7);
  expect(screen.getByText("等待 Mind 确认取消…")).toBeInTheDocument();
  expect(screen.queryByText("已取消")).not.toBeInTheDocument();
  await act(async () => cancel.resolve(update({ ...initial, version: 8, control_state: "cancelling", cancel_allowed: false })));
  expect(screen.getByText("取消中…")).toBeInTheDocument();
  act(() => { update({ ...initial, version: 9, status: "cancelled", report_id: "report-9" }); });
  expect(screen.getByText("已取消")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "查看 Work 报告" }));
  expect(onOpen).toHaveBeenCalledWith({ kind: "report", id: "report-9", conversationId: "conv-1" }, expect.any(HTMLButtonElement));
  expect(screen.queryByRole("button", { name: "永久取消" })).not.toBeInTheDocument();
});

test("版本冲突自动刷新，服务端禁止控制时非发起者只读", async () => {
  const { sdk, update } = detailFixture();
  sdk.work.takeover = vi.fn().mockRejectedValue(new FaceCommandError("request_conflict"));
  vi.mocked(sdk.work.get).mockResolvedValueOnce(initial).mockImplementationOnce(async () =>
    update({ ...initial, version: 4, control_allowed: false, cancel_allowed: false,
      steps: initial.steps.map(({ conclusion: _conclusion, ...step }) => step) }));
  render(<SDKProvider sdk={sdk}><WorkDetail target={target} onOpen={vi.fn()} /></SDKProvider>);
  await userEvent.click(screen.getByRole("button", { name: "接管" }));
  expect(await screen.findByText("Work 状态已更新，请核对最新可用动作")).toBeInTheDocument();
  expect(sdk.work.get).toHaveBeenCalledTimes(2);
  expect(screen.getByText(/版本 4/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "接管" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "永久取消" })).not.toBeInTheDocument();
  expect(screen.queryByText("失败原因已保存")).not.toBeInTheDocument();
});

test("Work 可见且文档在前台时才启动有界轮询，隐藏、关闭立即停止", () => {
  const { sdk, stop } = detailFixture();
  let visibility: DocumentVisibilityState = "visible";
  const property = vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  try {
    const onOpen = vi.fn();
    const { rerender, unmount } = render(<SDKProvider sdk={sdk}><WorkDetail target={target} onOpen={onOpen} /></SDKProvider>);
    expect(sdk.work.watchWork).toHaveBeenCalledExactlyOnceWith("work-1", { conversationId: "conv-1", intervalMs: 2000, maxPolls: 60 });
    act(() => { visibility = "hidden"; document.dispatchEvent(new Event("visibilitychange")); });
    expect(stop).toHaveBeenCalledTimes(1);
    expect(sdk.work.watchWork).toHaveBeenCalledTimes(1);
    act(() => { visibility = "visible"; document.dispatchEvent(new Event("visibilitychange")); });
    expect(sdk.work.watchWork).toHaveBeenCalledTimes(2);
    rerender(<SDKProvider sdk={sdk}><WorkDetail target={target} onOpen={onOpen} visible={false} /></SDKProvider>);
    expect(stop).toHaveBeenCalledTimes(2);
    unmount();
    expect(stop).toHaveBeenCalledTimes(2);
  } finally {
    property.mockRestore();
  }
});

test("老 Mind 和只读身份没有无法执行的 Work 控件", () => {
  const { sdk, patch } = detailFixture();
  act(() => patch({ capabilities: access(["face:sessions:read", "face:tasks:read"], features), detailMode: "summary" }));
  sdk.work.list = vi.fn().mockResolvedValue({ works: [] });
  render(<SDKProvider sdk={sdk}><WorkPanel conversationId="conv-1" mobile={false} onOpen={vi.fn()} />
    <WorkDetail target={target} onOpen={vi.fn()} /></SDKProvider>);
  expect(screen.queryByRole("button", { name: "创建 Work" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "接管" })).not.toBeInTheDocument();
  expect(screen.queryByText("失败原因已保存")).not.toBeInTheDocument();
  act(() => patch({ capabilities: access(["face:sessions:read", "face:tasks:read", "face:chat"]) }));
  expect(screen.queryByRole("button", { name: "创建 Work" })).not.toBeInTheDocument();
});
