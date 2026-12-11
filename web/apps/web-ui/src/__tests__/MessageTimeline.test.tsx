import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, SDKError, type FaceMessage, type FaceWebSDK } from "@half-pi/face-web-sdk";
import type { VirtuosoHandle, VirtuosoProps } from "react-virtuoso";
import { beforeEach, expect, test, vi } from "vitest";
import { MessageTimeline } from "../features/chat/MessageTimeline";
import { SDKProvider, useFaceState } from "../sdk/SDKProvider";
import { access, deferred, emptyTimeline, phaseNow, phaseOnline, sdkFixture } from "./fixture";

const list = vi.hoisted(() => ({
  props: undefined as VirtuosoProps<unknown, unknown> | undefined,
  scrollToIndex: vi.fn<VirtuosoHandle["scrollToIndex"]>(),
}));

vi.mock("react-virtuoso", async () => {
  const { forwardRef, useImperativeHandle } = await import("react");
  return {
    Virtuoso: forwardRef(function TestList(props: VirtuosoProps<unknown, unknown>, ref) {
      list.props = props;
      useImperativeHandle(ref, () => ({ scrollToIndex: list.scrollToIndex }));
      const { Header, Footer } = props.components ?? {};
      const firstIndex = props.firstItemIndex ?? 0;
      return <div ref={props.scrollerRef} onScroll={props.onScroll} role={props.role} aria-label={props["aria-label"]}>
        {Header && <Header context={props.context} />}
        {props.data?.map((item, i) => <div key={props.computeItemKey?.(i + firstIndex, item, props.context) ?? i}>
          {props.itemContent?.(i + firstIndex, item, props.context)}
        </div>)}
        {Footer && <Footer context={props.context} />}
      </div>;
    }),
  };
});

beforeEach(() => {
  list.props = undefined;
  list.scrollToIndex.mockClear();
});

const id = phaseOnline.selection.id;
const earlierTool = {
  request_id: "earlier-request", ordinal: 1, tool: "list_hands", detail_mode: "transparent",
  args_digest: "sha256:earlier", success: true, complete: true, created_at: "2026-12-07T10:19:00Z",
} as const;

function message(seq: number, role: FaceMessage["role"], content: string): FaceMessage {
  return { id: seq, seq, role, content, created_at: phaseNow };
}

function Timeline({ onError }: { onError: (code: string) => void }) {
  return <MessageTimeline state={useFaceState()} onError={onError} />;
}

function renderTimeline(sdk: FaceWebSDK, onError = vi.fn()) {
  render(<SDKProvider sdk={sdk}><Timeline onError={onError} /></SDKProvider>);
  return { onError, pane: screen.getByRole("region", { name: "消息历史" }) };
}

function scroll(pane: HTMLElement, top: number, scrollHeight = 1_000) {
  Object.defineProperties(pane, {
    clientHeight: { configurable: true, value: 200 },
    scrollHeight: { configurable: true, value: scrollHeight },
  });
  pane.scrollTop = top;
  fireEvent.scroll(pane);
}

function reachedStart() {
  act(() => list.props!.startReached?.(list.props!.firstItemIndex ?? 0));
}

test("自动加载更早的消息再加载工具记录，前插时保留已有行的绝对索引", async () => {
  const current = {
    ...emptyTimeline,
    messages: [message(6, "user", "最近提问"), message(7, "assistant", "最近回复")],
    messageBefore: 6,
    toolCursor: "older-tools",
  };
  const { sdk, patch } = sdkFixture({ ...phaseOnline,
    capabilities: access(["face:sessions:read", "face:runs:output"], [FaceFeature.MessagePaging, FaceFeature.HistoryPaging, FaceFeature.ToolOutput]),
    timelines: { [id]: current },
  });
  const page = deferred<Awaited<ReturnType<FaceWebSDK["conversations"]["loadOlderMessages"]>>>();
  const toolPage = deferred<Awaited<ReturnType<FaceWebSDK["conversations"]["loadOlderToolHistory"]>>>();
  sdk.conversations.loadOlderMessages = vi.fn(() => page.promise);
  sdk.conversations.loadOlderToolHistory = vi.fn(() => toolPage.promise);
  const { pane } = renderTimeline(sdk);
  const startingIndex = list.props!.firstItemIndex!;
  const currentRow = pane.querySelector('[data-message-seq="6"]');

  expect(currentRow).toHaveTextContent("最近提问");
  expect(screen.getByRole("button", { name: "保留工具输出" })).toBeInTheDocument();
  scroll(pane, 0, 200);
  reachedStart();
  scroll(pane, 800);
  reachedStart();
  expect(sdk.conversations.loadOlderMessages).not.toHaveBeenCalled();

  scroll(pane, 0);
  reachedStart();
  scroll(pane, 300);
  act(() => list.props!.atTopStateChange?.(false));
  scroll(pane, 0);
  reachedStart();
  expect(sdk.conversations.loadOlderMessages).toHaveBeenCalledExactlyOnceWith(id);
  expect(sdk.conversations.loadOlderToolHistory).not.toHaveBeenCalled();

  const earlier = [message(3, "user", "早期提问"), message(4, "tool", "原始工具正文"), message(5, "assistant", "早期回复")];
  await act(async () => {
    patch({ timelines: { [id]: { ...current, messages: [...earlier, ...current.messages], messageBefore: undefined } } });
    page.resolve({ messages: earlier, has_more: false });
  });
  expect(list.props!.firstItemIndex).toBe(startingIndex - 2);
  expect(pane.querySelector('[data-message-seq="6"]')).toBe(currentRow);
  expect(pane.querySelector('[data-message-seq="4"]')).toBeNull();
  expect(screen.queryByText("原始工具正文")).not.toBeInTheDocument();

  // A fresh visit to the top uses the next available history source.
  scroll(pane, 300);
  act(() => list.props!.atTopStateChange?.(false));
  scroll(pane, 0);
  await act(async () => list.props!.atTopStateChange?.(true));
  expect(sdk.conversations.loadOlderToolHistory).toHaveBeenCalledExactlyOnceWith(id);
  expect(sdk.conversations.loadOlderMessages).toHaveBeenCalledTimes(1);

  await act(async () => {
    patch({ timelines: { [id]: { ...current, messages: [...earlier, ...current.messages],
      messageBefore: undefined, toolCursor: undefined, toolHistory: [earlierTool] } } });
    toolPage.resolve({ tool_history: [earlierTool] });
  });
  expect(list.props!.firstItemIndex).toBe(startingIndex - 3);
  expect(pane.querySelector('[data-message-seq="6"]')).toBe(currentRow);
  expect(screen.getByRole("button", { name: /list_hands/ })).toBeInTheDocument();
});

test("工具记录插入历史中间时，按可见行和偏移保留滚动位置", async () => {
  const timeline = { ...emptyTimeline, toolCursor: "tools", messages: [
    { ...message(1, "user", "之前的提问"), created_at: "2026-12-06T10:19:00Z" },
    message(2, "assistant", "当前可见的回复"),
  ] };
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.HistoryPaging]),
    timelines: { [id]: timeline },
  });
  sdk.conversations.loadOlderToolHistory = vi.fn(async () => {
    patch({ timelines: { [id]: { ...timeline, toolHistory: [earlierTool], toolCursor: undefined } } });
    return { tool_history: [earlierTool] };
  });
  const { pane } = renderTimeline(sdk);
  const startingIndex = list.props!.firstItemIndex;
  vi.spyOn(pane, "getBoundingClientRect").mockReturnValue(DOMRect.fromRect({ y: 100, height: 200 }));
  const row = pane.querySelector('[data-message-seq="2"]')!.closest("[data-timeline-row]")!;
  vi.spyOn(row, "getBoundingClientRect").mockReturnValue(DOMRect.fromRect({ y: 90, height: 50 }));
  scroll(pane, 300);

  await userEvent.click(screen.getByRole("button", { name: "加载更早工具记录" }));
  expect(list.props!.firstItemIndex).toBe(startingIndex);
  expect(list.scrollToIndex).toHaveBeenCalledExactlyOnceWith({ index: 2, align: "start", offset: 10 });
});

test("报告自动分页错误，停留顶部时不自动重试", async () => {
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.HistoryPaging]),
    timelines: { [id]: { ...emptyTimeline, messages: [message(1, "user", "测试")], toolCursor: "older-tools" } },
  });
  sdk.conversations.loadOlderToolHistory = vi.fn().mockRejectedValue(new SDKError("command_timeout"));
  const { pane, onError } = renderTimeline(sdk);
  scroll(pane, 0);
  await act(async () => list.props!.startReached?.(list.props!.firstItemIndex!));
  reachedStart();
  expect(onError).toHaveBeenCalledExactlyOnceWith("command_timeout");
  expect(sdk.conversations.loadOlderToolHistory).toHaveBeenCalledTimes(1);
});

test("跳转栏随可视范围高亮，通过鼠标和键盘跳转到用户消息", async () => {
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: access(),
    timelines: { [id]: { ...emptyTimeline, messages: [
      message(20, "user", "第一条"), message(21, "assistant", "回复"), message(22, "user", "第二\u202e条 <例子>"),
      message(23, "assistant", "另一个回复"), message(24, "user", "第三条"),
    ] } },
  });
  renderTimeline(sdk);
  const rail = screen.getByRole("navigation", { name: "跳转到用户消息" });
  const [first, second, third] = within(rail).getAllByRole("button");
  expect(within(rail).getAllByRole("button")).toHaveLength(3);
  const firstIndex = list.props!.firstItemIndex!;
  act(() => list.props!.rangeChanged?.({ startIndex: firstIndex + 2, endIndex: firstIndex + 3 }));
  expect(second).toHaveAttribute("aria-current", "location");
  expect(first).not.toHaveAttribute("aria-current");

  const user = userEvent.setup();
  await user.hover(second!);
  const tooltip = await screen.findByRole("tooltip");
  expect(tooltip).toHaveTextContent("#2");
  expect(tooltip).toHaveTextContent("第二条 <例子>");
  expect(tooltip).toHaveTextContent("另一个回复");
  expect(tooltip).not.toHaveTextContent("第 2 条用户消息");
  expect(tooltip).not.toHaveTextContent("\u202e");
  await user.click(second!);
  expect(list.scrollToIndex).toHaveBeenLastCalledWith({ index: 2, align: "start", behavior: "smooth" });
  await user.tab();
  expect(third).toHaveFocus();
  const thirdTooltip = await screen.findByRole("tooltip");
  expect(thirdTooltip).toHaveTextContent("#3");
  expect(thirdTooltip).toHaveTextContent("第三条");
  await user.keyboard("{Enter}");
  expect(list.scrollToIndex).toHaveBeenLastCalledWith({ index: 4, align: "start", behavior: "smooth" });
});

test("切换对话时保存可见消息及偏移，返回时恢复原位置", () => {
  const nextId = "conv-2";
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(), timelines: {
    [id]: { ...emptyTimeline, messages: [message(2, "user", "较早"), message(3, "assistant", "锚点")] },
    [nextId]: { ...emptyTimeline, messages: [message(1, "user", "另一段对话")] },
  } });
  const { pane } = renderTimeline(sdk);
  vi.spyOn(pane, "getBoundingClientRect").mockReturnValue(DOMRect.fromRect({ y: 120, height: 200 }));
  vi.spyOn(pane.querySelector('[data-message-seq="2"]')!, "getBoundingClientRect")
    .mockReturnValue(DOMRect.fromRect({ y: 30, height: 40 }));
  vi.spyOn(pane.querySelector('[data-message-seq="3"]')!, "getBoundingClientRect")
    .mockReturnValue(DOMRect.fromRect({ y: 106, height: 90 }));
  scroll(pane, 300);
  expect(screen.getByRole("button", { name: "返回最新" })).toBeInTheDocument();

  act(() => patch({ selection: { id: nextId, isDraftNew: false } }));
  const anchor = { messageSeq: 3, offset: -14 };
  expect(sdk.chat.saveScrollAnchor).toHaveBeenCalledWith(anchor, id);
  expect(screen.getByText("另一段对话")).toBeInTheDocument();
  act(() => patch({ selection: phaseOnline.selection, drafts: { [id]: { text: "", scrollAnchor: anchor } } }));
  expect(list.props!.initialTopMostItemIndex).toEqual({ index: 1, align: "start", offset: 14 });
});

test("多步执行过程流式期间默认展开，最终回复完成后自动折叠并保留手动展开与轮次间距", async () => {
  const user = userEvent.setup();
  const secondTool = { ...earlierTool, ordinal: 2, tool: "exec_command" } as const;
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(), timelines: {
    [id]: {
      ...emptyTimeline,
      messages: [
        { ...message(1, "user", "首轮问题"), request_id: "req-turn-1", created_at: "2026-12-07T10:18:00Z" },
      ],
      liveTools: [
        { requestId: "req-turn-1", tool: "list_hands", progress: [], gap: false },
        { requestId: "req-turn-1", tool: "exec_command", progress: [], gap: false },
      ],
      stream: {
        requestId: "req-turn-1", phase: "streaming", httpAccepted: true, cancelling: false, lastSeq: 1, gap: false,
        responses: [{ response_index: 1, thinking: "先检查设备列表", content: "准备执行命令", complete: true }],
      },
    },
  } });
  const { pane } = renderTimeline(sdk);
  expect(list.props!.className).not.toContain("ms-6");

  // Streaming turn without final completed reply: process block is expanded by default.
  const activeToggle = screen.getByRole("button", { name: /正在执行 · 4 步（2 次工具调用）/ });
  expect(activeToggle).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByRole("button", { name: /list_hands/ })).toBeVisible();
  expect(screen.getByRole("button", { name: /exec_command/ })).toBeVisible();

  // Commit the turn's final assistant reply + a second plain Q&A turn.
  act(() => patch({
    timelines: {
      [id]: {
        ...emptyTimeline,
        messages: [
          { ...message(1, "user", "首轮问题"), request_id: "req-turn-1", created_at: "2026-12-07T10:18:00Z" },
          { ...message(2, "assistant", "中间说明"), request_id: "req-turn-1", reasoning_content: "先检查设备", created_at: "2026-12-07T10:19:30Z" },
          { ...message(3, "assistant", "首轮最终回复"), request_id: "req-turn-1", created_at: "2026-12-07T10:20:00Z" },
          { ...message(4, "user", "次轮纯文本问题"), request_id: "req-turn-2", created_at: "2026-12-07T10:21:00Z" },
          { ...message(5, "assistant", "次轮纯文本回复"), request_id: "req-turn-2", reasoning_content: "单步推理", created_at: "2026-12-07T10:22:00Z" },
        ],
        toolHistory: [
          { ...earlierTool, request_id: "req-turn-1" },
          { ...secondTool, request_id: "req-turn-1" },
        ],
      },
    },
  }));

  // Turn 1 auto-collapses its 4 intermediate steps while keeping the final reply visible outside.
  const collapsedToggle = screen.getByRole("button", { name: "执行过程 · 4 步（2 次工具调用）" });
  expect(collapsedToggle).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByRole("button", { name: /list_hands/ })).not.toBeInTheDocument();
  expect(screen.getByText("首轮最终回复")).toBeVisible();

  // Turn 2 is plain Q&A (0 tools, 1 thinking + reply) -> no second TurnProcessBlock wrapper.
  expect(screen.getAllByRole("region", { name: "执行过程" })).toHaveLength(1);
  expect(screen.getByText("次轮纯文本回复")).toBeVisible();
  expect(screen.getByRole("button", { name: "思考过程" })).toHaveAttribute("aria-expanded", "false");

  // Turn-aware spacing & right-aligned user bubble without shifting timeline center axis.
  const firstUser = pane.querySelector('[data-message-seq="1"]')!.closest("[data-timeline-row]")!;
  const secondUser = pane.querySelector('[data-message-seq="4"]')!.closest("[data-timeline-row]")!;
  expect(firstUser).toHaveClass("pt-3", "pb-4");
  expect(secondUser).toHaveClass("pt-5");
  expect(pane.querySelector('[data-message-seq="1"]')).toHaveClass("ms-auto");

  // Manual click opens the collapsed TurnProcessBlock and shows consecutive tool connector stem.
  await user.click(collapsedToggle);
  expect(collapsedToggle).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByText("中间说明")).toBeVisible();
  const firstToolBtn = screen.getByRole("button", { name: /list_hands/ });
  const secondToolBtn = screen.getByRole("button", { name: /exec_command/ });
  expect(firstToolBtn.parentElement?.querySelector("span.w-px")).not.toBeNull();
  expect(secondToolBtn.parentElement?.querySelector("span.w-px")).toBeNull();
});

test("执行过程折叠时待处理审批与交付文件卡始终保持在折叠区外可见且不重复渲染", async () => {
  const user = userEvent.setup();
  const publishedFile = {
    artifact_id: "art_report1", conversation_id: id, direction: "hand_to_face" as const,
    filename: "summary.csv", media_type: "text/csv", size_bytes: 512,
    sha256: "ab".repeat(32), previewable: false,
    created_at: phaseNow, expires_at: "2099-12-09T10:19:00Z",
  };
  const blockContent = JSON.stringify(publishedFile);
  const publishTool = {
    ...earlierTool, request_id: "req-pub", tool: "publish_file",
    result: {
      stdout: "", stdout_bytes: 0, stderr_bytes: 0, output_bytes: 0,
      digest: "sha256:" + publishedFile.sha256, truncated: false, warnings: [],
      blocks: [{ kind: "artifact" as const, content: blockContent, bytes: blockContent.length }],
    },
  };
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: access(["face:sessions:read", "face:approve"], [FaceFeature.Artifacts]),
    approvals: {
      "app-1": {
        conversationId: id, submitting: false,
        request: {
          approval_id: "app-1", conversation_id: id, request_id: "req-pub",
          tool: "exec_command", reason: "需要确认部署脚本", args_digest: "sha256:app", expires_at: "2099-01-01T00:00:00Z",
        },
      },
    },
    timelines: {
      [id]: {
        ...emptyTimeline,
        messages: [
          { ...message(1, "user", "导出报表"), created_at: "2026-12-07T10:18:00Z" },
          { ...message(2, "assistant", "报表已生成并附上。"), created_at: "2026-12-07T10:20:00Z" },
        ],
        toolHistory: [publishTool],
      },
    },
  });
  renderTimeline(sdk);

  const toggle = screen.getByRole("button", { name: "执行过程 · 1 步（1 次工具调用）" });
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByRole("button", { name: /publish_file/ })).not.toBeInTheDocument();

  // Both the published ArtifactCard and the pending ApprovalCard remain visible while collapsed.
  expect(screen.getByText("summary.csv")).toBeVisible();
  expect(screen.getAllByRole("button", { name: "下载" })).toHaveLength(1);
  expect(screen.getByRole("region", { name: "待处理审批" })).toBeVisible();
  expect(screen.getByText("需要确认部署脚本")).toBeVisible();

  // Expanding the process trace does not duplicate the ArtifactCard.
  await user.click(toggle);
  expect(screen.getByRole("button", { name: /publish_file/ })).toBeVisible();
  expect(screen.getAllByRole("button", { name: "下载" })).toHaveLength(1);
});

test("被中止后保留的部分助手回复展示已中止徽章与时间戳，正常回复不展示该徽章", () => {
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: access(),
    timelines: {
      [id]: {
        ...emptyTimeline,
        messages: [
          message(1, "user", "开始生成长文"),
          { ...message(2, "assistant", "这是中止前已流式输出的部分内容"), aborted: true },
          message(3, "user", "重新简短回答"),
          message(4, "assistant", "完整回复"),
          { ...message(5, "user", "继续下一步"), request_id: "interrupted-tools" },
          { ...message(6, "assistant", ""), request_id: "interrupted-tools", aborted: true },
          { ...message(7, "tool", ""), request_id: "interrupted-tools" },
        ],
        toolHistory: [{ ...earlierTool, request_id: "interrupted-tools", created_at: "2099-12-09T10:19:00Z" }],
      },
    },
  });
  const { pane } = renderTimeline(sdk);

  const partialRow = pane.querySelector<HTMLElement>('[data-message-seq="2"]')!;
  const normalRow = pane.querySelector<HTMLElement>('[data-message-seq="4"]')!;
  expect(within(partialRow).getByText("这是中止前已流式输出的部分内容")).toBeVisible();
  expect(within(partialRow).getByText("已中止")).toBeVisible();
  expect(partialRow.querySelector("time")).toHaveAttribute("datetime", phaseNow);
  expect(within(normalRow).getByText("完整回复")).toBeVisible();
  expect(within(normalRow).queryByText("已中止")).toBeNull();
  const reasoningOmittedRow = pane.querySelector<HTMLElement>('[data-message-seq="6"]')!;
  expect(within(reasoningOmittedRow).getByText("已中止")).toBeVisible();
});
