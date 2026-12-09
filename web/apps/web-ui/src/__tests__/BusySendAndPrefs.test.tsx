import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, SDKError, type FaceSDKState, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { ReasoningBlock } from "../components/agent/ReasoningBlock";
import { ToolCallCard } from "../features/tools/ToolCallCard";
import { SDKProvider } from "../sdk/SDKProvider";
import { UIPrefsProvider, type UIPrefs } from "../sdk/uiPrefs";
import { access, emptyTimeline, phaseConversation, phaseNow, phaseOnline, projectFixture, projectedArgs, sdkFixture, usageFixture } from "./fixture";

const prefsKey = "half-pi.ui.prefs.v1";
const conv = phaseConversation.conversation_id;
const stream = {
  requestId: "req-active", phase: "streaming", httpAccepted: true, cancelling: false, responses: [], lastSeq: 0, gap: false,
} as const;
const other = { ...phaseConversation, conversation_id: "conv-2", name: "独立对话" };

function busySetup(mode?: UIPrefs["busySendBehavior"]) {
  if (mode) window.localStorage.setItem(prefsKey, JSON.stringify({ busySendBehavior: mode }));
  const fixture = sdkFixture({
    ...phaseOnline, capabilities: access(), conversations: [phaseConversation, other],
    timelines: { [conv]: { ...emptyTimeline, stream }, [other.conversation_id]: emptyTimeline },
    drafts: { [conv]: { text: "  后续问题  " } },
  });
  const { sdk, patch } = fixture;
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async text => {
    if (text !== undefined) sdk.chat.updateDraft(text);
    return { request_id: "sent", status: "succeeded" };
  });
  const cancel = vi.fn<FaceWebSDK["chat"]["cancel"]>(async () => {
    patch({ timelines: { ...sdk.getState().timelines, [conv]: { ...emptyTimeline, stream: { ...stream, cancelling: true } } } });
    return { request_id: "cancel", status: "succeeded" };
  });
  render(<App sdk={{ ...sdk, chat: { ...sdk.chat, send, cancel } }} />);
  function finish(status: "succeeded" | "cancelled" | "failed") {
    act(() => patch({ timelines: { ...sdk.getState().timelines, [conv]: { ...emptyTimeline, lastChatStatus: status } } }));
  }
  return { ...fixture, input: screen.getByRole("textbox", { name: "消息" }), user: userEvent.setup(), send, cancel, finish };
}

test("follow-up queues trimmed messages, edits or cancels them, and sends once after success", async () => {
  const { user, input, send, cancel, finish } = busySetup();
  expect(window.localStorage).toHaveLength(0);
  await user.click(input);
  await user.keyboard("{Enter}");
  expect(screen.getByText("已排队，本轮结束后自动发送")).toBeVisible();
  expect(screen.getByText("后续问题")).toBeVisible();
  expect(input).toHaveValue("");
  expect(send).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "编辑" }));
  expect(input).toHaveValue("后续问题");
  expect(input).toHaveFocus();
  await user.click(screen.getByRole("button", { name: "排队发送" }));
  await user.click(screen.getByRole("button", { name: "取消排队" }));
  expect(screen.queryByText("后续问题")).toBeNull();
  expect(input).toHaveValue("");
  await user.type(input, "再次追问");
  await user.click(screen.getByRole("button", { name: "排队发送" }));
  await user.type(input, "下一份草稿");
  finish("succeeded");
  expect(send).toHaveBeenCalledExactlyOnceWith("再次追问");
  expect(cancel).not.toHaveBeenCalled();
  expect(input).toHaveValue("下一份草稿");
  expect(screen.queryByRole("button", { name: "取消排队" })).toBeNull();
});

test("interrupt requests cancellation immediately and waits for cancellation before sending", async () => {
  const { user, input, send, cancel, finish } = busySetup("interrupt");
  expect(screen.getByRole("button", { name: "停止并发送" })).toBeEnabled();
  await user.click(input);
  await user.keyboard("{Enter}");
  expect(cancel).toHaveBeenCalledExactlyOnceWith(conv);
  expect(input).toHaveValue("");
  expect(screen.getByText("正在停止当前回复，结束后自动发送")).toBeVisible();
  expect(send).not.toHaveBeenCalled();
  finish("cancelled");
  expect(send).toHaveBeenCalledExactlyOnceWith("后续问题");
});

test("block keeps the draft editable and Enter cannot enqueue or submit while busy", async () => {
  const { user, input, send, cancel, finish } = busySetup("block");
  await user.click(input);
  await user.keyboard("{Enter}");
  expect(screen.queryByRole("button", { name: "排队发送" })).toBeNull();
  expect(screen.queryByRole("button", { name: "停止并发送" })).toBeNull();
  expect(screen.getByRole("button", { name: "停止" })).toBeEnabled();
  expect(input).toHaveValue("  后续问题  ");
  finish("succeeded");
  expect(send).not.toHaveBeenCalled();
  expect(cancel).not.toHaveBeenCalled();
});

test("preserves a queue after failure, with no automatic retry", async () => {
  const { user, input, send, finish } = busySetup();
  await user.click(screen.getByRole("button", { name: "排队发送" }));
  finish("failed");
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByText("自动发送已暂停，可编辑后重新发送")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "编辑" }));
  expect(input).toHaveValue("后续问题");
});

test("keeps the queued text and the newer draft if automatic send is rejected before dispatch", async () => {
  const { user, input, send, finish } = busySetup();
  send.mockRejectedValueOnce(new SDKError("operation_pending"));
  await user.click(screen.getByRole("button", { name: "排队发送" }));
  await user.type(input, "另一份草稿");
  finish("succeeded");
  expect(await screen.findByText("自动发送已暂停，可编辑后重新发送")).toBeVisible();
  expect(screen.getByText("后续问题")).toBeVisible();
  expect(input).toHaveValue("另一份草稿");
  expect(send).toHaveBeenCalledExactlyOnceWith("后续问题");
});

test("keeps a queue with its conversation when the user navigates away", async () => {
  const { user, send, finish, patch } = busySetup();
  await user.click(screen.getByRole("button", { name: "排队发送" }));
  act(() => patch({ selection: { id: other.conversation_id, isDraftNew: false } }));
  expect(screen.queryByRole("button", { name: "取消排队" })).toBeNull();
  finish("succeeded");
  expect(send).not.toHaveBeenCalled();
  act(() => patch({ selection: { id: conv, isDraftNew: false } }));
  expect(send).toHaveBeenCalledExactlyOnceWith("后续问题");
});

test.each([
  ["collapsed", true, false],
  ["expand_active", true, true],
  ["compact", false, false],
] as const)("toolDisplay %s defaults and local overrides", async (toolDisplay, activeOpen, completeOpen) => {
  window.localStorage.setItem(prefsKey, JSON.stringify({ toolDisplay }));
  const { sdk } = sdkFixture(phaseOnline);
  const tool = {
    request_id: "req", ordinal: 1, tool: "read_file", created_at: phaseNow, complete: true, success: true,
    detail_mode: "transparent", args_digest: "sha256:arguments", args: projectedArgs(),
  } as const satisfies NonNullable<FaceSDKState["timelines"][string]>["toolHistory"][number];
  render(<UIPrefsProvider><SDKProvider sdk={sdk}>
    <ToolCallCard conversationId={conv} live={{ requestId: "req", tool: "active_tool", progress: [], gap: false }} />
    <ToolCallCard conversationId={conv} tool={tool} />
  </SDKProvider></UIPrefsProvider>);
  const active = screen.getByRole("button", { name: /active_tool/ });
  const complete = screen.getByRole("button", { name: /read_file/ });
  expect(active).toHaveAttribute("aria-expanded", String(activeOpen));
  expect(complete).toHaveAttribute("aria-expanded", String(completeOpen));
  if (toolDisplay === "compact") {
    expect(complete).toHaveClass("rounded-full");
    expect(complete).not.toHaveTextContent("src/main.go");
  }
  await userEvent.click(complete);
  expect(complete).toHaveAttribute("aria-expanded", String(!completeOpen));
  if (!completeOpen) expect(screen.getAllByText("src/main.go").length).toBeGreaterThan(0);
});

test.each([
  ["auto_collapse", true, false],
  ["always_collapsed", false, false],
  ["always_expanded", true, true],
  ["hidden", false, false],
] as const)("thinkingDisplay %s applies to streaming and committed reasoning", async (thinkingDisplay, streamingOpen, committedOpen) => {
  window.localStorage.setItem(prefsKey, JSON.stringify({ thinkingDisplay }));
  const { rerender } = render(<UIPrefsProvider><ReasoningBlock content="思考正文" streaming /></UIPrefsProvider>);
  if (thinkingDisplay === "hidden") {
    expect(screen.queryByRole("button", { name: /思考/ })).toBeNull();
    expect(screen.queryByText("思考正文")).toBeNull();
  } else {
    expect(screen.getByRole("button", { name: "正在思考…" })).toHaveAttribute("aria-expanded", String(streamingOpen));
  }
  rerender(<UIPrefsProvider><ReasoningBlock content="思考正文" streaming={false} /></UIPrefsProvider>);
  if (thinkingDisplay === "hidden") {
    expect(screen.queryByRole("button", { name: /思考/ })).toBeNull();
    return;
  }
  const button = screen.getByRole("button", { name: "思考过程" });
  expect(button).toHaveAttribute("aria-expanded", String(committedOpen));
  await userEvent.click(button);
  expect(button).toHaveAttribute("aria-expanded", String(!committedOpen));
});

test("theme and UI preferences write only after changes and restore system theme", async () => {
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: access() });
  const user = userEvent.setup();
  render(<App sdk={sdk} />);
  const settings = screen.getByRole("button", { name: "设置" });
  await user.click(settings);
  expect(window.localStorage).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "深色" }));
  expect(document.documentElement.dataset.theme).toBe("dark");
  expect(window.localStorage.getItem("half-pi.theme")).toBe("dark");
  expect(window.localStorage.getItem(prefsKey)).toBeNull();
  await user.click(screen.getByRole("button", { name: "跟随系统" }));
  expect(document.documentElement.dataset.theme).toBeUndefined();
  expect(window.localStorage).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "仅编辑草稿" }));
  expect(JSON.parse(window.localStorage.getItem(prefsKey)!)).toEqual({
    toolDisplay: "collapsed", thinkingDisplay: "auto_collapse", busySendBehavior: "block",
  });
  expect(window.sessionStorage).toHaveLength(0);
});

test("filters projects, binds a new draft to its project and opens project and security settings from badges", async () => {
  const { sdk, startNewDraft } = sdkFixture({
    ...phaseOnline, capabilities: access(undefined, [FaceFeature.Projects]), projects: [projectFixture],
    conversations: [{ ...phaseConversation, project_id: projectFixture.id }, other],
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "sent", status: "succeeded" }));
  const user = userEvent.setup();
  render(<App sdk={{ ...sdk, chat: { ...sdk.chat, send } }} />);
  const nav = within(screen.getByRole("complementary", { name: "对话导航" }));
  expect(within(nav.getByRole("button", { name: /^发布检查/ })).getByText(projectFixture.name)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "安全模式 标准" }));
  expect(screen.getByRole("tab", { name: "安全与默认权限", selected: true })).toBeVisible();
  await user.keyboard("{Escape}");
  const filter = nav.getByRole("combobox", { name: "筛选项目" });
  await user.click(filter);
  await user.click(screen.getByRole("option", { name: "未归类" }));
  expect(nav.getByRole("button", { name: /^独立对话/ })).toBeVisible();
  expect(nav.queryByRole("button", { name: /^发布检查/ })).toBeNull();
  await user.click(filter);
  const projectOption = screen.getByRole("option", { name: /发布项目/ });
  expect(within(projectOption).getByLabelText("1 个对话")).toBeVisible();
  await user.click(projectOption);
  expect(nav.queryByRole("button", { name: /^独立对话/ })).toBeNull();
  expect(nav.getByText(/1 个工作目录.*新对话将归属此项目/)).toBeVisible();
  await user.click(nav.getByRole("button", { name: "新对话" }));
  expect(startNewDraft).toHaveBeenCalledOnce();
  await user.click(screen.getByRole("button", { name: `项目 ${projectFixture.name}` }));
  expect(screen.getByRole("tab", { name: "项目管理", selected: true })).toBeVisible();
  await user.keyboard("{Escape}");
  await user.click(filter);
  await user.click(screen.getByRole("option", { name: "全部项目" }));
  fireEvent.change(screen.getByRole("textbox", { name: "消息" }), { target: { value: "项目首条消息" } });
  await user.click(screen.getByRole("button", { name: "发送" }));
  expect(send).toHaveBeenCalledWith("项目首条消息", { projectId: projectFixture.id, settings: undefined });
});

test("composer shows usage without models.v1 and opens the usage category", async () => {
  const { sdk } = sdkFixture({
    ...phaseOnline, capabilities: access(undefined, [FaceFeature.ChatUsage]),
    timelines: { [conv]: { ...emptyTimeline, usage: usageFixture } },
  });
  const user = userEvent.setup();
  render(<App sdk={sdk} />);
  const pill = screen.getByRole("button", { name: "缓存 94% · 18.2K / 1M" });
  await user.click(pill);
  await user.click(screen.getByRole("button", { name: "查看用量详情" }));
  expect(screen.getByRole("tab", { name: "用量与缓存", selected: true })).toBeVisible();
  expect(screen.getByRole("button", { name: "关闭设置" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(pill).toHaveFocus();
});

test("automatic mobile tool expansion stays inline without stealing focus", async () => {
  const { sdk } = sdkFixture(phaseOnline);
  const user = userEvent.setup();
  render(<SDKProvider sdk={sdk}>
    <input aria-label="草稿焦点" autoFocus />
    <ToolCallCard conversationId={conv} mobile
      live={{ requestId: "req", tool: "active_tool", progress: [], gap: true }} />
  </SDKProvider>);
  expect(screen.getByRole("textbox", { name: "草稿焦点" })).toHaveFocus();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByText("存在进度缺口")).toBeVisible();
  const tool = screen.getByRole("button", { name: /active_tool/ });
  await user.click(tool);
  expect(tool).toHaveAttribute("aria-expanded", "false");
  await user.click(tool);
  expect(screen.getByRole("dialog")).toBeVisible();
});
