import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { FaceFeature, type FaceMessage, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { access, deferred, modelCatalog, sdkFixture } from "./fixture";

const online = {
  authenticated: true, serverUrl: "https://mind.example:15707", label: "desk", browserStatus: "connected", mindStatus: "ready",
  capabilities: access(),
} as const;
const conversation = {
  conversation_id: "conv-1", name: "发布检查", mode: "normal", message_count: 0, updated_at: "2026-12-08T10:19:00Z",
};

test("重连显示上次同步且保留草稿", async () => {
  const { sdk, patch } = sdkFixture({ ...online, lastSyncedAt: Date.now() });
  render(<App sdk={sdk} />);
  await userEvent.type(screen.getByRole("textbox", { name: "消息" }), "保留这条草稿");
  act(() => patch({ mindStatus: "reconnecting", browserStatus: "reconnecting" }));
  expect(screen.getByText(/草稿和可读内容已保留/)).toBeInTheDocument();
  expect(screen.getByText(/上次同步/)).toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("保留这条草稿");
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
});

test("主题切换只持久化主题偏好，扩展位随能力协商开启和卸载", async () => {
  const { sdk, patch } = sdkFixture(online);
  render(<App sdk={sdk} slots={{
    "conversation-header-role": { capability: "roles.v1", component: () => <span>当前助理</span> },
  }} />);
  expect(screen.queryByText("当前助理")).not.toBeInTheDocument();
  act(() => patch({ capabilities: access(undefined, ["roles.v1"]) }));
  expect(screen.getByText("当前助理")).toBeInTheDocument();
  act(() => patch({ capabilities: access() }));
  expect(screen.queryByText("当前助理")).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "切换主题" }));
  const first = document.documentElement.dataset.theme;
  expect(["dark", "light"]).toContain(first);
  await userEvent.click(screen.getByRole("button", { name: "切换主题" }));
  expect(document.documentElement.dataset.theme).not.toBe(first);
  expect(window.localStorage.getItem("half-pi.theme")).toBe(document.documentElement.dataset.theme);
  expect(window.localStorage).toHaveLength(1);
  expect(window.sessionStorage).toHaveLength(0);
});

test("认证并同步授权会话后才打开 URL 深链接", async () => {
  history.replaceState(null, "", "/conversations/conv-1?ignored=discard#hash");
  const { sdk, patch, select } = sdkFixture();
  render(<App sdk={sdk} />);
  await screen.findByRole("heading", { name: "登录工作台" });
  expect(select).not.toHaveBeenCalled();
  act(() => patch({ ...online, conversations: [conversation], mindStatus: "reconciling" }));
  expect(select).not.toHaveBeenCalled();
  act(() => patch({ mindStatus: "ready" }));
  await waitFor(() => expect(select).toHaveBeenCalledWith("conv-1"));
  expect(screen.getByRole("heading", { name: "发布检查" })).toBeInTheDocument();
  expect(location.pathname + location.search + location.hash).toBe("/?conversation=conv-1");
  act(() => patch({ capabilities: access([]) }));
  expect(screen.queryByRole("heading", { name: "发布检查" })).not.toBeInTheDocument();
  expect(location.search).toBe("");
});

test("未知会话 ID 不会触发快照请求", () => {
  history.replaceState(null, "", "/?conversation=unknown");
  const { sdk, select } = sdkFixture({ ...online, conversations: [conversation] });
  render(<App sdk={sdk} />);
  expect(select).not.toHaveBeenCalled();
  expect(screen.getByText(/无法打开此对话/)).toBeInTheDocument();
  expect(location.search).toBe("");
});

test("中屏活动抽屉关闭后归还焦点", async () => {
  const { sdk } = sdkFixture({ ...online, capabilities: access(["face:sessions:read", "face:approve"]) });
  render(<App sdk={sdk} />);
  const toggle = screen.getByRole("button", { name: "活动" });
  const user = userEvent.setup();
  await user.click(toggle);
  const dialog = screen.getByRole("dialog", { name: "会话活动" });
  expect(within(dialog).getByRole("button", { name: "关闭活动" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(dialog).not.toBeInTheDocument();
  await waitFor(() => expect(toggle).toHaveFocus());
});

test("活动分类支持方向键以及 Home 和 End", async () => {
  const { sdk } = sdkFixture({ ...online, capabilities: access(["face:sessions:read", "face:approve", "face:runs:read", "face:tasks:read"]) });
  const user = userEvent.setup();
  render(<App sdk={sdk} />);
  await user.click(screen.getByRole("button", { name: "活动" }));
  const tabs = within(screen.getByRole("tablist", { name: "活动分类" }));
  const approval = tabs.getByRole("tab", { name: "审批" });
  await user.click(approval);
  await user.keyboard("{ArrowRight}");
  expect(tabs.getByRole("tab", { name: "执行", selected: true })).toHaveFocus();
  await user.keyboard("{End}");
  const task = tabs.getByRole("tab", { name: "任务", selected: true });
  expect(task).toHaveFocus();
  expect(screen.getByRole("tabpanel", { name: "任务" })).toHaveAttribute("id", task.getAttribute("aria-controls"));
  await user.keyboard("{Home}{ArrowLeft}");
  expect(task).toHaveFocus();
  await user.keyboard("{ArrowRight}");
  expect(approval).toHaveFocus();
});

test.each([768, 1280])("从 %d px 缩到手机时关闭活动区，手机可主动重新打开", async startWidth => {
  const originalWidth = window.innerWidth;
  window.innerWidth = startWidth;
  const { sdk } = sdkFixture({ ...online, conversations: [conversation], capabilities: access(["face:sessions:read", "face:approve"]) });
  try {
    render(<App sdk={sdk} />);
    await userEvent.click(screen.getByRole("button", { name: "活动" }));
    expect(screen.getByRole("button", { name: "关闭活动" })).toBeInTheDocument();
    act(() => {
      window.innerWidth = 390;
      window.dispatchEvent(new Event("resize"));
    });
    expect(screen.queryByRole("button", { name: "关闭活动" })).not.toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "工作台导航" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "待处理" }));
    expect(screen.getByRole("combobox", { name: "切换对话" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "对话" }));
    await userEvent.click(screen.getByRole("button", { name: /^发布检查/ }));
    await userEvent.click(screen.getByRole("button", { name: "活动" }));
    expect(screen.getByRole("dialog", { name: "会话活动" })).toBeInTheDocument();
  } finally {
    window.innerWidth = originalWidth;
  }
});

test("手机先显示最近对话，打开键盘收起底栏，返回恢复列表", async () => {
  const width = window.innerWidth;
  const visualViewport = Object.getOwnPropertyDescriptor(window, "visualViewport");
  const visual = Object.assign(new EventTarget(), { height: window.innerHeight, offsetTop: 0, scale: 1 });
  window.innerWidth = 320;
  Object.defineProperty(window, "visualViewport", { configurable: true, value: visual });
  const { sdk, select } = sdkFixture({ ...online, conversations: [conversation] });
  const user = userEvent.setup();
  try {
    render(<App sdk={sdk} />);
    expect(screen.queryByRole("textbox", { name: "消息" })).not.toBeInTheDocument();
    const conversationButton = () => screen.getByRole("button", { name: /^发布检查/ });
    const list = conversationButton().closest(".conversation-list")!;
    list.scrollTop = 63;
    act(() => { list.dispatchEvent(new Event("scroll")); });
    await user.click(conversationButton());
    expect(select).toHaveBeenCalledWith("conv-1");
    const composer = screen.getByRole("textbox", { name: "消息" });
    await user.click(composer);
    act(() => {
      visual.height -= 230;
      visual.dispatchEvent(new Event("resize"));
    });
    expect(screen.queryByRole("navigation", { name: "工作台导航" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "发送" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "返回最近对话" }));
    const restored = conversationButton().closest(".conversation-list");
    expect(restored?.scrollTop).toBe(63);
    expect(screen.getByRole("navigation", { name: "工作台导航" })).toBeInTheDocument();
  } finally {
    window.innerWidth = width;
    if (visualViewport) Object.defineProperty(window, "visualViewport", visualViewport);
    else Reflect.deleteProperty(window, "visualViewport");
  }
});

test("流式内容原地增长，权威历史替换流式暂态", async () => {
  const timeline = {
    messages: [], toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 1,
    stream: { requestId: "req", phase: "streaming", httpAccepted: true, cancelling: false,
      responses: [{ response_index: 1, content: "流式", complete: false }], lastSeq: 1, gap: false },
  } as const;
  const { sdk, patch } = sdkFixture({
    ...online, selection: { id: "conv-1", isDraftNew: false }, conversations: [conversation],
    timelines: { "conv-1": timeline },
  });
  render(<App sdk={sdk} />);
  const original = screen.getByText("流式").closest("article");
  act(() => patch({ timelines: { "conv-1": { ...timeline, stream: { ...timeline.stream, lastSeq: 2,
    responses: [{ response_index: 1, content: "流式增量", complete: true }],
  } } } }));
  expect(screen.getByText("流式增量").closest("article")).toBe(original);
  act(() => patch({ timelines: { "conv-1": { ...timeline, stream: undefined, lastChatStatus: "succeeded",
    messages: [{ id: 1, seq: 1, role: "assistant", request_id: "req", content: "**最终回复**", created_at: conversation.updated_at }],
  } } }));
  expect(screen.queryByText("流式增量")).not.toBeInTheDocument();
  expect(screen.getByText("最终回复").tagName).toBe("STRONG");
  expect(screen.getByText("回复已完成")).toHaveAttribute("aria-live", "polite");
});

test("长对话仅挂载视口附近的消息，跳转栏仍索引全部已加载的用户消息", async () => {
  const messages = Array.from({ length: 120 }, (_, index): FaceMessage => ({
    id: index + 1, seq: index + 1, role: index % 2 === 0 ? "user" : "assistant",
    content: `消息正文 ${index + 1}`, created_at: conversation.updated_at,
  }));
  const timeline = { messages, toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 1 };
  const { sdk, patch } = sdkFixture({
    ...online, selection: { id: "conv-1", isDraftNew: false }, conversations: [conversation],
    timelines: { "conv-1": timeline },
  });
  render(<App sdk={sdk} />);

  const pane = screen.getByRole("region", { name: "消息历史" });
  await waitFor(() => expect(pane.querySelector('[data-message-seq="120"]')).toBeInTheDocument());
  expect(pane.querySelectorAll("[data-message-seq]").length).toBeLessThan(messages.length);
  expect(pane.querySelector('[data-message-seq="1"]')).not.toBeInTheDocument();
  const rail = screen.getByRole("navigation", { name: "跳转到用户消息" });
  expect(within(rail).getAllByRole("button")).toHaveLength(60);

  const latest = { id: 121, seq: 121, role: "assistant", content: "最新消息", created_at: conversation.updated_at } as const;
  act(() => patch({ timelines: { "conv-1": { ...timeline, messages: [...messages, latest] } } }));
  await waitFor(() => expect(pane.querySelector('[data-message-seq="121"]')).toBeInTheDocument());

  await userEvent.click(within(rail).getByRole("button", { name: "第 1 条用户消息" }));
  await waitFor(() => expect(pane.querySelector('[data-message-seq="1"]')).toBeInTheDocument());
});

test("在时间线内审阅并裁决当前对话的待处理审批", async () => {
  const request = {
    approval_id: "approval-1", conversation_id: "conv-1", tool: "exec_command", reason: "需要确认工作目录",
    args_digest: "sha256:inline", expires_at: "2099-01-01T00:00:00Z", projection_version: "tool-display.v1",
    args: { projection_version: "tool-display.v1", bytes: 43, truncated: false, warnings: [], fields: {
      command: { state: "show", value: "pwd" }, hand_id: { state: "show", value: "build-hand" },
    } },
  } as const;
  const pending = { request, conversationId: "conv-1", submitting: false };
  const foreign = { ...pending, conversationId: "conv-2", request: { ...request, approval_id: "other",
    conversation_id: "conv-2", reason: "另一段对话的审批" } };
  const approvals = { "approval-1": pending, other: foreign };
  const { sdk, patch } = sdkFixture({ ...online, detailMode: "transparent",
    capabilities: access(["face:approve", "face:sessions:read"]), conversations: [conversation],
    selection: { id: "conv-1", isDraftNew: false }, approvals,
  });
  sdk.approvals.resolve = vi.fn<typeof sdk.approvals.resolve>(async () => {
    patch({ approvals: { ...approvals, "approval-1": { ...pending,
      resolution: { approval_id: "approval-1", decision: "deny_once", actor: "user-1" },
    } } });
    return { request_id: "decision", status: "succeeded" };
  });
  render(<App sdk={sdk} />);
  const timeline = within(screen.getByRole("region", { name: "消息历史" }));
  const pendingRegion = within(timeline.getByRole("region", { name: "待处理审批" }));
  expect(pendingRegion.getByRole("heading", { name: "待单次审批" })).toHaveFocus();
  expect(pendingRegion.getByText("exec_command")).toBeVisible();
  expect(pendingRegion.getByText("需要确认工作目录")).toBeVisible();
  expect(pendingRegion.getByText("目标 Hand").nextElementSibling).toHaveTextContent("build-hand");
  expect(pendingRegion.getByText("pwd")).toBeVisible();
  expect(timeline.queryByText("另一段对话的审批")).not.toBeInTheDocument();
  expect(pendingRegion.getByRole("button", { name: "仅允许本次" })).not.toHaveFocus();
  await userEvent.click(pendingRegion.getByRole("button", { name: "拒绝本次" }));
  expect(sdk.approvals.resolve).toHaveBeenCalledExactlyOnceWith("approval-1", "deny_once");
  expect(timeline.queryByRole("region", { name: "待处理审批" })).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

test("终态失败只在对应时间线内显示，下一轮开始后移除提示", () => {
  const timeline = { messages: [], toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 1 };
  const failed = { ...timeline, lastChatStatus: "failed", lastChatFailure: {
    requestId: "failed-req", code: "context_limit", message: "模型上下文超限 <b>详细原因</b>",
  } } as const;
  const { sdk, patch } = sdkFixture({ ...online, conversations: [conversation], selection: { id: "conv-1", isDraftNew: false },
    timelines: { "conv-1": timeline, "conv-2": failed },
  });
  render(<App sdk={sdk} />);
  const history = within(screen.getByRole("region", { name: "消息历史" }));
  expect(history.queryByRole("alert")).not.toBeInTheDocument();
  act(() => patch({ timelines: { "conv-1": failed } }));
  expect(history.getByRole("alert")).toHaveTextContent("本轮对话已中止：模型上下文超限 <b>详细原因</b>");
  expect(history.getByRole("alert").querySelector("b")).toBeNull();
  act(() => patch({ timelines: { "conv-1": { ...failed, stream: {
    requestId: "next-req", phase: "streaming", httpAccepted: true, cancelling: false, responses: [], lastSeq: 0, gap: false,
  } } } }));
  expect(history.queryByRole("alert")).not.toBeInTheDocument();
  act(() => patch({ timelines: { "conv-1": { ...timeline, lastChatStatus: "timed_out" } } }));
  expect(history.getByRole("alert")).toHaveTextContent("本轮对话已中止：等待 Mind 完成对话超时。");
});

test("会话模型切换一起清除不兼容的覆盖值，保存期间停用控制项", async () => {
  const { sdk, patch } = sdkFixture({
    ...online, capabilities: access(undefined, [FaceFeature.Models]),
    selection: { id: "conv-1", isDraftNew: false }, conversations: [conversation], modelCatalog,
    conversationSettings: { "conv-1": { model_id: "", reasoning_effort: "high", context_window: 45056 } },
  });
  const save = deferred<void>();
  const setConversationSettings = vi.fn<FaceWebSDK["models"]["setConversationSettings"]>(async (id, changes) => {
    const current = sdk.getState().conversationSettings[id]!;
    const updated = { ...current, ...changes };
    await save.promise;
    patch({ conversationSettings: { [id]: updated } });
    return updated;
  });
  const user = userEvent.setup();
  render(<App sdk={{ ...sdk, models: { ...sdk.models, setConversationSettings } }} />);
  const modelSelect = screen.getByRole("combobox", { name: "模型" });
  expect(screen.getByRole("combobox", { name: "思考强度" })).toHaveTextContent(/^高$/);
  const context = screen.getByRole("combobox", { name: "上下文大小" });
  await user.click(context);
  expect(screen.getAllByRole("option").map(option => option.textContent)).toEqual(["默认 (128K)", "40K", "44K", "64K"]);
  expect(screen.getByRole("option", { name: "44K" })).toHaveAttribute("aria-selected", "true");
  await user.keyboard("{Escape}");
  await user.click(modelSelect);
  expect(screen.getByRole("option", { name: "默认 · Reasoner" })).toHaveAttribute("aria-selected", "true");
  await user.click(screen.getByRole("option", { name: "Fast" }));
  expect(setConversationSettings).toHaveBeenCalledWith("conv-1", { model_id: "fast", reasoning_effort: "", context_window: 0 });
  expect(modelSelect).toBeDisabled();
  await act(async () => save.resolve());
  expect(modelSelect).toBeEnabled();
  expect(screen.queryByRole("combobox", { name: "思考强度" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "思考: 未启用" }));
  const dialog = screen.getByRole("dialog", { name: "设置" });
  const form = within(dialog).getByRole("form", { name: "编辑模型" });
  expect(within(form).getByLabelText("模型 ID")).toHaveValue("fast");
  expect(within(form).getByLabelText("支持思考")).not.toBeChecked();
  await user.click(within(dialog).getByRole("button", { name: "关闭设置" }));
  await user.click(context);
  expect(screen.getAllByRole("option").map(option => option.textContent)).toEqual(["默认 (32K)"]);
  await user.keyboard("{Escape}");
  act(() => patch({ mindStatus: "reconnecting" }));
  expect(modelSelect).toBeDisabled();
});

test("本地草稿将设置交给首次发送并在创建新草稿时重置", async () => {
  const { sdk, patch } = sdkFixture({ ...online, capabilities: access(undefined, [FaceFeature.Models]), modelCatalog });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "sent", status: "succeeded" }));
  const setConversationSettings = vi.fn(sdk.models.setConversationSettings);
  const user = userEvent.setup();
  render(<App sdk={{ ...sdk, chat: { ...sdk.chat, send }, models: { ...sdk.models, setConversationSettings } }} />);
  const reasoning = screen.getByRole("combobox", { name: "思考强度" });
  await user.click(reasoning);
  expect(screen.getByRole("option", { name: "默认 (高)" })).toHaveAttribute("aria-selected", "true");
  await user.click(screen.getByRole("option", { name: "最高" }));
  await user.click(screen.getByRole("combobox", { name: "上下文大小" }));
  await user.click(screen.getByRole("option", { name: "64K" }));
  await user.type(screen.getByRole("textbox", { name: "消息" }), "试运行");
  await user.click(screen.getByRole("button", { name: "发送" }));
  expect(send).toHaveBeenCalledWith(undefined, { settings: { model_id: "", reasoning_effort: "max", context_window: 65536 } });
  expect(setConversationSettings).not.toHaveBeenCalled();
  act(() => patch({ selection: { id: "new-draft", isDraftNew: true } }));
  expect(screen.getByRole("combobox", { name: "思考强度" })).toHaveTextContent("默认 (高)");
  expect(screen.getByRole("combobox", { name: "上下文大小" })).toHaveTextContent("默认 (128K)");
});

test("手机导航和空目录提示能打开模型配置", async () => {
  const width = window.innerWidth;
  window.innerWidth = 390;
  const { sdk } = sdkFixture({
    ...online, capabilities: access(undefined, [FaceFeature.Models]), conversations: [conversation],
    modelCatalog: { ...modelCatalog, models: [], providers: [], default_model_id: "" },
  });
  const user = userEvent.setup();
  try {
    render(<App sdk={sdk} />);
    const nav = within(screen.getByRole("navigation", { name: "工作台导航" }));
    const models = nav.getByRole("button", { name: "设置" });
    await user.click(models);
    expect(screen.getByRole("dialog", { name: "设置" })).toBeVisible();
    expect(screen.getByRole("tab", { name: "通用与交互", selected: true })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "关闭设置" }));
    expect(models).toHaveFocus();
    await user.click(screen.getByRole("button", { name: /^发布检查/ }));
    expect(screen.getByText("尚未配置可用模型")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "前往模型配置" }));
    expect(screen.getByRole("dialog", { name: "设置" })).toBeVisible();
    expect(screen.getByRole("tab", { name: "模型与提供商", selected: true })).toBeVisible();
  } finally {
    window.innerWidth = width;
  }
});

test("思考专用增量替换等待提示，历史思考过程默认折叠", async () => {
  const { sdk } = sdkFixture({
    ...online, capabilities: access(undefined, [FaceFeature.ChatThinking]), conversations: [conversation],
    selection: { id: "conv-1", isDraftNew: false },
    timelines: { "conv-1": {
      messages: [{ id: 1, seq: 1, role: "assistant", content: "历史回复", reasoning_content: "历史推理", created_at: conversation.updated_at }],
      toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 1,
      stream: {
        requestId: "req", phase: "streaming", httpAccepted: true, cancelling: false, lastSeq: 1, gap: false,
        responses: [{ response_index: 1, content: "", thinking: "当前推理", complete: false }],
      },
    } },
  });
  render(<App sdk={sdk} />);
  expect(screen.queryByText("正在等待回复…")).not.toBeInTheDocument();
  expect(screen.getByText("当前推理")).toBeVisible();
  const disclosure = screen.getByRole("button", { name: "思考过程" });
  expect(disclosure).toHaveAttribute("aria-expanded", "false");
  await userEvent.click(disclosure);
  expect(screen.getByText("历史推理")).toBeVisible();
});
