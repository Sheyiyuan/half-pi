import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, FaceCommandError, type FaceProject, type FaceReport, type FaceWebSDK, type TaskLogResult, type TaskSummary } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { ActivityPanel } from "../features/activity/ActivityPanel";
import { RunDetail, TaskDetail } from "../features/activity/ExecutionDetails";
import { App } from "../App";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, modelCatalog, phaseConversation, phaseNow, phaseOnline, projectFixture, sdkFixture } from "./fixture";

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

test("工作区切换器保留已确认工作区和草稿，busy 后可重试，Esc 归还焦点", async () => {
  const user = userEvent.setup();
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(
    ["face:hands:read", "face:tasks:read", "face:sessions:read", "face:sessions:write", "face:chat"], [FaceFeature.HandSelection]),
    hands: {
      "hand-a": { hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64", work_dir: "/workspace/a" },
      "hand-b": { hand_id: "hand-b", connected: true, hostname: "B", os: "linux", arch: "amd64", work_dir: "/workspace/b" },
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
  const pill = screen.getByRole("button", { name: "切换工作区" });
  expect(pill).toHaveTextContent("hand-a");
  expect(pill).toHaveTextContent("/workspace/a");
  await user.click(pill);
  const picker = screen.getByRole("dialog", { name: "切换工作区" });
  expect(within(picker).getByText("离线")).toBeInTheDocument();
  expect(within(picker).getByRole("list", { name: "设备默认工作区" })).toBeInTheDocument();
  const switcher = within(picker).getByRole("button", { name: "切换到 hand-b" });
  expect(switcher).toHaveAttribute("type", "button");
  expect(within(switcher).getByText("hand-b")).toBeInTheDocument();
  expect(within(switcher).getByText("/workspace/b")).toBeInTheDocument();
  switcher.focus();
  await user.keyboard("{Enter}");
  expect(pill).toHaveAccessibleName("切换工作区");
  expect(pill).toHaveTextContent("hand-a");
  expect(switcher).toBeDisabled();
  await act(async () => response.reject(new FaceCommandError("busy")));
  expect(await within(picker).findByText(/请在回复结束后切换/)).toBeInTheDocument();
  expect(pill).toHaveTextContent("hand-a");
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("构建草稿");
  await user.click(switcher);
  expect(pill).toHaveTextContent("hand-b");
  expect(pill).toHaveTextContent("/workspace/b");
  expect(screen.queryByRole("dialog", { name: "切换工作区" })).toBeNull();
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

test("工作区入口可打开完整设备能力和工作目录投影，并支持返回工作区面板", async () => {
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
  await userEvent.click(screen.getByRole("button", { name: "切换工作区" }));
  await userEvent.click(screen.getByRole("button", { name: "查看全部设备" }));
  const handsDialog = screen.getByRole("dialog", { name: "设备" });
  await userEvent.click(within(handsDialog).getByRole("button", { name: "查看能力" }));
  expect(sdk.hands.get).toHaveBeenCalledWith("hand-a");
  expect(within(handsDialog).getByText("/build/workspace")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "切换工作区" })).toHaveTextContent("/build/workspace");
  expect(within(handsDialog).getByText(/构建设备工具/)).toBeInTheDocument();
  await userEvent.click(within(handsDialog).getByRole("button", { name: "返回工作区" }));
  expect(screen.getByRole("dialog", { name: "切换工作区" })).toBeVisible();
});

test("统一工作区面板将多设备项目聚合为单张项目卡片，点击激活默认/首个在线设备并支持跳转项目管理", async () => {
  const user = userEvent.setup();
  const multiHandProject: FaceProject = {
    id: "ops-project",
    name: "容器集群",
    workspaces: [
      { hand_id: "offline-hand", work_dir: "/srv/staging", label: "预发" },
      { hand_id: "docker-hand", work_dir: "/srv/deploy", label: "生产" },
    ],
    // Even if default_hand_id is offline, clicking the single project card falls back to the first online bound Hand.
    default_hand_id: "offline-hand",
    created_at: phaseNow,
    updated_at: phaseNow,
  };
  const allOfflineProject: FaceProject = {
    id: "archived-project",
    name: "归档项目",
    workspaces: [{ hand_id: "offline-hand", work_dir: "/srv/archive" }],
    default_hand_id: "offline-hand",
    created_at: phaseNow,
    updated_at: phaseNow,
  };
  const { sdk, patch, setConversationSettings } = sdkFixture({
    ...phaseOnline,
    capabilities: access(
      ["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"],
      [FaceFeature.HandSelection, FaceFeature.Projects, FaceFeature.Models],
    ),
    modelCatalog,
    projects: [projectFixture, multiHandProject, allOfflineProject],
    hands: {
      "hand-a": { hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64", work_dir: "/home/dev/default-a" },
      "docker-hand": { hand_id: "docker-hand", connected: true, hostname: "D", os: "linux", arch: "arm64", work_dir: "/workspace" },
      "offline-hand": { hand_id: "offline-hand", connected: false, hostname: "S", os: "linux", arch: "amd64", work_dir: "/srv" },
    },
  });
  sdk.hands.select = vi.fn(async (_conversationId, handId) => {
    patch({ conversations: [{ ...sdk.getState().conversations[0]!, active_hand: handId }] });
    return { conversation_id: "conv-1", active_hand: handId };
  });

  render(<App sdk={sdk} />);
  const pill = screen.getByRole("button", { name: "切换工作区" });
  expect(pill).toHaveTextContent("hand-a");
  expect(pill).toHaveTextContent("/home/dev/default-a");

  await user.click(pill);
  const picker = screen.getByRole("dialog", { name: "切换工作区" });
  const projectList = within(picker).getByRole("list", { name: "项目工作区" });
  const handList = within(picker).getByRole("list", { name: "设备默认工作区" });

  // Exactly ONE card per project (3 projects -> 3 listitems, NOT 4 split cards!).
  expect(within(projectList).getAllByRole("listitem")).toHaveLength(3);

  const multiCard = within(projectList).getByRole("button", { name: "切换到项目工作区 容器集群" });
  expect(within(multiCard).getByText("1/2 在线")).toBeVisible();
  expect(within(multiCard).getByText("offline-hand")).toBeVisible();
  expect(within(multiCard).getByText("/srv/staging")).toBeVisible();
  expect(within(multiCard).getByText("默认")).toBeVisible();
  expect(within(multiCard).getByText("docker-hand")).toBeVisible();
  expect(within(multiCard).getByText("/srv/deploy")).toBeVisible();

  expect(within(handList).getByText("/workspace")).toBeVisible();
  expect(within(handList).getByText("linux / arm64")).toBeVisible();

  // Project whose bound Hands are all offline cannot be selected when switching Hand is required.
  expect(within(projectList).queryByRole("button", { name: "切换到项目工作区 归档项目" })).toBeNull();

  // Clicking the single multi-Hand project card activates first online bound Hand (docker-hand), sets project_id & active_workspace_dir, and AUTO-CLOSES the picker.
  await user.click(multiCard);
  expect(sdk.hands.select).toHaveBeenCalledWith("conv-1", "docker-hand");
  expect(setConversationSettings).toHaveBeenCalledWith("conv-1", {
    project_id: "ops-project",
    active_workspace_dir: "/srv/deploy",
  });
  expect(pill).toHaveTextContent("容器集群");
  expect(pill).toHaveTextContent("/srv/deploy · 2 设备");
  expect(screen.queryByRole("dialog", { name: "切换工作区" })).toBeNull();
  expect(pill).toHaveFocus();

  // Reopen picker -> selecting docker-hand's standalone default workspace detaches project_id & active_workspace_dir and auto-closes.
  await user.click(pill);
  const reopenedForHand = screen.getByRole("dialog", { name: "切换工作区" });
  await user.click(within(reopenedForHand).getByRole("button", { name: "切换到 docker-hand" }));
  expect(sdk.hands.select).toHaveBeenCalledTimes(1);
  expect(setConversationSettings).toHaveBeenLastCalledWith("conv-1", {
    project_id: "",
    active_workspace_dir: "",
  });
  expect(pill).toHaveTextContent("docker-hand");
  expect(pill).toHaveTextContent("/workspace");
  expect(screen.queryByRole("dialog", { name: "切换工作区" })).toBeNull();

  // Reopen picker -> footer button jumps straight to Settings -> 项目管理, where removing offline-hand also hides it from the picker.
  window.localStorage.clear();
  try {
    await user.click(pill);
    const reopenedForManage = screen.getByRole("dialog", { name: "切换工作区" });
    await user.click(within(reopenedForManage).getByRole("button", { name: "管理项目与工作区" }));
    expect(screen.getByRole("tab", { name: "项目管理", selected: true })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "移除默认工作区 offline-hand" }));
    await user.keyboard("{Escape}");
    expect(pill).toHaveFocus();

    await user.click(pill);
    const reopenedHandList = within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("list", { name: "设备默认工作区" });
    expect(within(reopenedHandList).queryByText("offline-hand")).toBeNull();
  } finally {
    window.localStorage.clear();
  }
});

test("新对话草稿支持从切换工作区面板绑定项目工作区，自动关闭弹层后可直接点击发送并携带 projectId", async () => {
  const user = userEvent.setup();
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "sent", status: "succeeded" }));
  const { sdk } = sdkFixture({
    ...phaseOnline,
    selection: { id: "draft-new", isDraftNew: true },
    conversations: [],
    drafts: { "draft-new": { text: "初始化项目" } },
    capabilities: access(
      ["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"],
      [FaceFeature.Projects, FaceFeature.HandSelection],
    ),
    projects: [projectFixture],
    hands: {
      "hand-a": { hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64", work_dir: "/workspace" },
    },
  });

  render(<App sdk={{ ...sdk, chat: { ...sdk.chat, send } }} />);
  const pill = screen.getByRole("button", { name: "切换工作区" });
  expect(pill).toHaveTextContent("未选工作区");

  await user.click(pill);
  const picker = screen.getByRole("dialog", { name: "切换工作区" });
  await user.click(within(picker).getByRole("button", { name: "切换到项目工作区 发布项目" }));
  expect(screen.queryByRole("dialog", { name: "切换工作区" })).toBeNull();
  expect(pill).toHaveTextContent("发布项目");
  expect(pill).toHaveTextContent("/work/release");

  await user.click(screen.getByRole("button", { name: "发送" }));
  expect(send).toHaveBeenCalledWith("初始化项目", { projectId: projectFixture.id, settings: undefined });
});

test("工作区切换器与设备列表展示 OS 沙箱徽章及断网提示，查看能力显示沙箱详情", async () => {
  const user = userEvent.setup();
  const hands = {
    "hand-a": {
      hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64", work_dir: "/workspace/a",
      sandbox: { mode: "workspace-write" as const, backend: "bwrap" as const, allow_network: true, available: true },
    },
    "hand-ro": {
      hand_id: "hand-ro", connected: true, hostname: "RO", os: "darwin", arch: "arm64", work_dir: "/workspace/ro",
      sandbox: { mode: "read-only" as const, backend: "seatbelt" as const, allow_network: false, available: true },
    },
    "hand-raw": {
      hand_id: "hand-raw", connected: true, hostname: "RAW", os: "windows", arch: "amd64", work_dir: "C:\\work",
      sandbox: { mode: "danger-full-access" as const, backend: "none" as const, allow_network: true, available: false },
    },
  };
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: access(["face:hands:read", "face:sessions:read"]),
    hands,
  });
  sdk.hands.get = vi.fn(async id => hands[id as keyof typeof hands]);

  render(<App sdk={sdk} />);
  await user.click(screen.getByRole("button", { name: "切换工作区" }));
  const picker = screen.getByRole("dialog", { name: "切换工作区" });
  const handList = within(picker).getByRole("list", { name: "设备默认工作区" });
  expect(within(handList).getByText("沙箱: workspace-write")).toBeVisible();
  expect(within(handList).getByText("沙箱: 只读 · 断网")).toBeVisible();
  expect(within(handList).getByText("无沙箱")).toBeVisible();

  await user.click(within(picker).getByRole("button", { name: "查看全部设备" }));
  const handsDialog = screen.getByRole("dialog", { name: "设备" });
  expect(within(handsDialog).getByText("沙箱: workspace-write")).toBeVisible();
  expect(within(handsDialog).getByText("沙箱: 只读 · 断网")).toBeVisible();
  expect(within(handsDialog).getByText("无沙箱")).toBeVisible();

  const inspectButtons = within(handsDialog).getAllByRole("button", { name: "查看能力" });
  await user.click(inspectButtons[2]!);
  expect(within(handsDialog).getByText("OS 沙箱")).toBeVisible();
  expect(within(handsDialog).getByText("OS 沙箱 · read-only (seatbelt, 断网)")).toBeVisible();
});
