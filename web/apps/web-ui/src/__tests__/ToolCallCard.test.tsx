import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, type ToolOutputPage } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { MessageTimeline } from "../features/chat/MessageTimeline";
import { ToolCallCard } from "../features/tools/ToolCallCard";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, phaseNow, phaseOnline, projectedArgs, sdkFixture } from "./fixture";

const tool = {
  request_id: "req-1", ordinal: 1, tool: "edit_file", detail_mode: "transparent",
  args_digest: "sha256:abc", args: projectedArgs(), projection_version: "tool-display.v1", scan_warnings: ["需要核对"],
  success: true, complete: true, created_at: phaseNow, completed_at: "2026-12-08T10:19:00.053Z",
  result: {
    stdout: "可复制正文", stdout_bytes: 15, stderr_bytes: 0, output_bytes: 15, digest: "sha256:result",
    truncated: true, warnings: null, blocks: [{
      kind: "diff", content: "--- a/main\n+++ b/main\n-<script>alert(1)</script>\n+<img src=x onerror=alert(1)>\n 保留",
      bytes: 100,
    }],
  },
} as const;

test("工具卡默认折叠，展开显示投影、带可访问标记的纯文本 Diff 和截断元数据", async () => {
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.ToolResultBlocks]) });
  const { container } = render(<SDKProvider sdk={sdk}><ToolCallCard conversationId="conv-1" tool={tool} /></SDKProvider>);
  const toggle = screen.getByRole("button", { name: /edit_file.*已完成/ });
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  expect(within(toggle).getByText("53 ms")).toBeInTheDocument();
  expect(screen.queryByText("[masked]")).not.toBeInTheDocument();
  const user = userEvent.setup();
  await user.click(toggle);
  const parameters = screen.getByRole("heading", { name: "参数" });
  const output = screen.getByRole("heading", { name: "输出" });
  expect(parameters.compareDocumentPosition(output) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  const summary = screen.getByText("校验元数据");
  const metadata = summary.closest("details")!;
  expect(metadata).not.toHaveAttribute("open");
  for (const value of ["tool-display.v1", "sha256:abc", "1024 B", "sha256:result", "15 B"]) {
    expect(metadata).toContainElement(screen.getByText(value));
  }
  expect(output.parentElement).not.toHaveTextContent("sha256:");
  expect(parameters.parentElement).not.toHaveTextContent("sha256:");
  expect(screen.getByText("需要核对").closest("details")).toBeNull();
  const write = vi.spyOn(navigator.clipboard, "writeText");
  await user.click(within(output.parentElement!).getByRole("button", { name: "复制" }));
  expect(write).toHaveBeenLastCalledWith("可复制正文");
  await user.click(summary);
  expect(metadata).toHaveAttribute("open");
  await user.click(within(metadata).getByRole("button", { name: "复制参数摘要" }));
  expect(write).toHaveBeenLastCalledWith("sha256:abc");
  expect(screen.getByText("[masked]")).toBeInTheDocument();
  expect(screen.getByText("已隐藏")).toBeInTheDocument();
  expect(screen.getByText("已截断 · 原长 500 B")).toBeInTheDocument();
  const added = screen.getByLabelText("新增行");
  const removed = screen.getByLabelText("删除行");
  expect(added.parentElement).toHaveTextContent("+<img src=x onerror=alert(1)>");
  expect(removed.parentElement).toHaveTextContent("-<script>alert(1)</script>");
  expect(screen.getAllByLabelText("上下文行")).toHaveLength(3);
  expect(container.querySelector("img, script")).toBeNull();
  expect(screen.getByText("已截断")).toBeInTheDocument();
  act(() => patch({ detailMode: "summary" }));
  expect(screen.getByText("摘要模式：服务端已省略原始参数与正文")).toBeVisible();
  expect(screen.getByText("sha256:abc")).toBeVisible();
  expect(screen.getByText("sha256:result")).toBeVisible();
  expect(screen.getByText("15 B")).toBeVisible();
  expect(screen.queryByText("校验元数据")).not.toBeInTheDocument();
  expect(screen.queryByText("src/main.go")).not.toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "统一差异" })).not.toBeInTheDocument();
  expect(screen.queryByText("可复制正文")).not.toBeInTheDocument();
});

test("无参数工具的折叠行没有预览，展开后直接显示输出", async () => {
  const { sdk } = sdkFixture(phaseOnline);
  const zeroArgs = { ...tool, tool: "list_hands", scan_warnings: [], completed_at: "2026-12-08T10:19:00.011Z",
    args: { ...projectedArgs(), fields: {}, bytes: 2, truncated: false, warnings: [] } };
  render(<SDKProvider sdk={sdk}><ToolCallCard conversationId="conv-1" tool={zeroArgs} /></SDKProvider>);
  const row = screen.getByRole("button", { name: "list_hands 已完成 11 ms" });
  expect(row.querySelector(".tool-preview")).toBeNull();
  await userEvent.click(row);
  expect(screen.queryByRole("heading", { name: /^(冻结)?参数$/ })).not.toBeInTheDocument();
  expect(screen.getByRole("heading", { name: "输出" })).toBeVisible();
  expect(screen.getByText("2 B").closest("details")).toBe(screen.getByText("校验元数据").parentElement);
});

test("折叠行优先显示命令，并且回退时只使用 show 字段", () => {
  const { sdk } = sdkFixture(phaseOnline);
  const fields = {
    prefix: { state: "preview", preview: "跳过此前缀" },
    payload: { state: "show", value: "可见数据" },
    ...projectedArgs().fields,
    hand_id: { state: "show", value: "hand-a" },
    command: { state: "show", value: "go test ./..." },
  } as const;
  render(<SDKProvider sdk={sdk}>
    <ToolCallCard conversationId="conv-1" tool={{ ...tool, args: { ...tool.args, fields } }} />
    <ToolCallCard conversationId="conv-1" tool={{ ...tool, tool: "inspect", args: { ...tool.args,
      fields: { prefix: fields.prefix, payload: fields.payload } } }} />
  </SDKProvider>);
  expect(screen.getByRole("button", { name: /edit_file.*go test/ })).not.toHaveTextContent("src/main.go");
  expect(screen.getByRole("button", { name: /inspect.*可见数据/ })).not.toHaveTextContent("跳过此前缀");
});

test("工具输出按字节继续读取，复制只包含当前投影，进度缺口可见", async () => {
  const user = userEvent.setup();
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: access(["face:runs:output"], [FaceFeature.ToolOutput]),
    toolOutputs: { "conv-1": [{ output_id: "output-1", status: "available", total_bytes: 10, message_seq: 5 }] },
  });
  sdk.executions.readToolOutput = vi.fn(async (_conversation, outputId, offset = 0) => {
    const page: ToolOutputPage = { output_id: outputId, offset, status: "available", total_bytes: 10,
      data: offset === 0 ? "alpha" : "omega", next_offset: offset + 5, eof: offset === 5 };
    patch({ toolOutputPages: { [outputId]: { ...sdk.getState().toolOutputPages[outputId], [offset]: page } } });
    return page;
  });
  const write = vi.spyOn(navigator.clipboard, "writeText");
  render(<SDKProvider sdk={sdk}><ToolCallCard conversationId="conv-1" tool={tool} messageSeq={5}
    live={{ requestId: "req-1", tool: "edit_file", progress: [], gap: true }} /></SDKProvider>);
  await user.click(screen.getByRole("button", { name: /edit_file/ }));
  expect(screen.getByText("存在进度缺口")).toBeInTheDocument();
  const more = () => screen.getByRole("button", { name: "查看更多输出" });
  await user.click(more());
  await user.click(screen.getByRole("button", { name: "复制保留输出" }));
  expect(write).toHaveBeenLastCalledWith("alpha");
  await user.click(more());
  expect(sdk.executions.readToolOutput).toHaveBeenNthCalledWith(1, "conv-1", "output-1", 0);
  expect(sdk.executions.readToolOutput).toHaveBeenNthCalledWith(2, "conv-1", "output-1", 5);
  expect(screen.getByRole("region", { name: "保留输出" })).toHaveTextContent("alphaomega");
  expect(screen.queryByRole("button", { name: "查看更多输出" })).not.toBeInTheDocument();
  write.mockRestore();
});

test("移动工具详情返回时恢复时间线滚动位置与焦点，并可继续请求早期工具历史", async () => {
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.HistoryPaging]), timelines: {
    "conv-1": { messages: [], toolHistory: [tool], toolCursor: "tool-cursor", liveTools: [], pendingChats: [], snapshotVersion: 1 },
  } });
  sdk.conversations.loadOlderToolHistory = vi.fn().mockResolvedValue(undefined);
  render(<SDKProvider sdk={sdk}><MessageTimeline state={sdk.getState()} onError={vi.fn()} mobile /></SDKProvider>);
  await userEvent.click(screen.getByRole("button", { name: "加载更早工具记录" }));
  expect(sdk.conversations.loadOlderToolHistory).toHaveBeenCalledWith("conv-1");
  const region = screen.getByRole("region", { name: "消息历史" });
  region.scrollTop = 91;
  const button = screen.getByRole("button", { name: /edit_file/ });
  await userEvent.click(button);
  region.scrollTop = 200;
  await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "← 返回" }));
  expect(region.scrollTop).toBe(91);
  expect(button).toHaveFocus();
});

test("已拒绝与执行失败的实时及历史工具卡准确显示已拒绝或失败，绝不误标为已完成", async () => {
  const user = userEvent.setup();
  const remoteRejectedHistory = {
    ...tool,
    request_id: "req-turn",
    ordinal: 1,
    tool: "exec_command",
    scan_warnings: [],
    // device_call.go returns Success: true with [run=... status=rejected] when blocked at approval gate.
    success: true,
    complete: true,
    result: {
      stdout: "[run=run-denied hand=docker-hand status=rejected] 操作被拒绝: user denied",
      stdout_bytes: 72,
      stderr_bytes: 0,
      output_bytes: 72,
      digest: "sha256:rej",
      truncated: false,
      warnings: null,
    },
  } as const;
  const failedHistory = {
    ...tool,
    request_id: "req-turn",
    ordinal: 2,
    tool: "write_file",
    scan_warnings: [],
    success: false,
    error_category: "tool_error",
    complete: true,
    result: {
      stdout: "",
      stderr: "disk full",
      stdout_bytes: 0,
      stderr_bytes: 9,
      output_bytes: 9,
      digest: "sha256:err",
      truncated: false,
      warnings: null,
    },
  } as const;
  const normalReadWithKeyword = {
    ...tool,
    request_id: "req-ok",
    ordinal: 1,
    tool: "read_file",
    scan_warnings: [],
    success: true,
    complete: true,
    result: {
      stdout: "// 注释里提到 操作被拒绝 但工具本身读取成功",
      stdout_bytes: 58,
      stderr_bytes: 0,
      output_bytes: 58,
      digest: "sha256:ok",
      truncated: false,
      warnings: null,
    },
  } as const;

  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: access(),
    timelines: {
      "conv-1": {
        messages: [
          { id: 1, seq: 1, role: "user", content: "执行部署", request_id: "req-turn", created_at: "2026-12-08T10:18:59.000Z" },
          { id: 2, seq: 2, role: "assistant", content: "部分命令被拒绝或失败。", request_id: "req-turn", created_at: "2026-12-08T10:19:02.000Z" },
        ],
        toolHistory: [remoteRejectedHistory, failedHistory],
        liveTools: [],
        pendingChats: [],
        snapshotVersion: 1,
      },
    },
  });

  const { unmount } = render(<SDKProvider sdk={sdk}>
    <ToolCallCard conversationId="conv-1" tool={remoteRejectedHistory} />
    <ToolCallCard conversationId="conv-1" tool={failedHistory} />
    <ToolCallCard conversationId="conv-1" tool={normalReadWithKeyword} />
    <ToolCallCard conversationId="conv-1" live={{
      requestId: "req-live-rej",
      tool: "delete_file",
      completed: {
        request_id: "req-live-rej",
        tool: "delete_file",
        success: false,
        error_category: "user_denied",
        result: { stdout: "", stderr: "操作被拒绝: denied by user", stdout_bytes: 0, stderr_bytes: 29, output_bytes: 29, digest: "sha256:d", truncated: false, warnings: null },
      },
      progress: [],
      gap: false,
    }} />
    <ToolCallCard conversationId="conv-1" live={{
      requestId: "req-live-fail",
      tool: "compile",
      completed: {
        request_id: "req-live-fail",
        tool: "compile",
        success: false,
        error_category: "tool_error",
        result: { stdout: "", stderr: "exit status 1", stdout_bytes: 0, stderr_bytes: 13, output_bytes: 13, digest: "sha256:f", truncated: false, warnings: null },
      },
      progress: [],
      gap: false,
    }} />
  </SDKProvider>);

  expect(screen.getByRole("button", { name: /exec_command.*已拒绝/ })).not.toHaveTextContent("已完成");
  expect(screen.getByRole("button", { name: /write_file.*失败/ })).not.toHaveTextContent("已完成");
  expect(screen.getByRole("button", { name: /delete_file.*已拒绝/ })).not.toHaveTextContent("已完成");
  expect(screen.getByRole("button", { name: /compile.*失败/ })).not.toHaveTextContent("已完成");
  expect(screen.getByRole("button", { name: /read_file.*已完成/ })).toBeVisible();
  unmount();

  // Timeline TurnProcessBlock also counts rejected & failed tools accurately.
  render(<SDKProvider sdk={sdk}><MessageTimeline state={sdk.getState()} onError={vi.fn()} /></SDKProvider>);
  const processToggle = screen.getByRole("button", { name: /执行过程.*1 次已拒绝.*1 次失败/ });
  expect(processToggle).toBeVisible();
  await user.click(processToggle);
  expect(screen.getByRole("button", { name: /exec_command.*已拒绝/ })).toBeVisible();
  expect(screen.getByRole("button", { name: /write_file.*失败/ })).toBeVisible();
});
