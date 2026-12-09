import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { expect, test, vi } from "vitest";
import { ComposerModelControls } from "../features/chat/ComposerModelControls";
import { ChatComposer, type ComposerProps } from "../features/chat/ChatComposer";
import { SDKProvider } from "../sdk/SDKProvider";
import { modelCatalog, sdkFixture } from "./fixture";

function renderComposer(overrides: Partial<ComposerProps> = {}) {
  const { sdk } = sdkFixture();
  const send = vi.fn();
  const stop = vi.fn();
  function Harness() {
    const [text, setText] = useState("你好");
    const [stopping, setStopping] = useState(false);
    return <ChatComposer conversationId="local" isDraft text={text} canChat available mobile={false} canStop
      stopping={stopping} onChange={setText} onSend={send} onStop={() => { stop(); setStopping(true); }}
      {...overrides} />;
  }
  render(<SDKProvider sdk={sdk}><Harness /></SDKProvider>);
  return { send, stop };
}

test("桌面 Enter 发送，Shift+Enter 换行", async () => {
  const { send } = renderComposer();
  const user = userEvent.setup();
  const input = screen.getByRole("textbox", { name: "消息" });
  await user.click(input);
  await user.keyboard("{Shift>}{Enter}{/Shift}");
  expect(input).toHaveValue("你好\n");
  expect(send).not.toHaveBeenCalled();
  await user.keyboard("{Enter}");
  expect(send).toHaveBeenCalledTimes(1);
});

test("组词、原生 isComposing 和 keyCode 229 阻止 Enter 提前发送", () => {
  const { send } = renderComposer();
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.compositionEnd(input);
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
  expect(send).not.toHaveBeenCalled();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(send).toHaveBeenCalledTimes(1);
});

test("observer 显示只读状态", () => {
  renderComposer({ canChat: false });
  expect(screen.getByText(/只读模式/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "发送" })).not.toBeInTheDocument();
});

test("停止后等待终态，仍可编辑下一条草稿", async () => {
  const { stop, send } = renderComposer({ active: true });
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "停止" }));
  expect(stop).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("button", { name: "停止确认中…" })).toBeDisabled();
  await user.type(screen.getByRole("textbox", { name: "消息" }), "，下一条");
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("你好，下一条");
  expect(send).not.toHaveBeenCalled();
});

test("shows provider-native reasoning defaults and legacy context presets", async () => {
  const models = modelCatalog.models.map(({ default_reasoning_effort, context_window_options, ...model }) => model);
  const onChange = vi.fn();
  const user = userEvent.setup();
  renderComposer({ controls: <ComposerModelControls catalog={{ ...modelCatalog, models }} disabled={false}
    onChange={onChange} onOpenModels={vi.fn()} /> });
  await user.click(screen.getByRole("combobox", { name: "思考强度" }));
  expect(screen.getByRole("option", { name: "默认 (模型自动)" })).toHaveAttribute("aria-selected", "true");
  await user.click(screen.getByRole("option", { name: "最高" }));
  expect(onChange).toHaveBeenCalledWith({ reasoning_effort: "max" });
  await user.click(screen.getByRole("combobox", { name: "上下文大小" }));
  expect(screen.getByRole("option", { name: "默认 (128K)" })).toHaveAttribute("aria-selected", "true");
  await user.click(screen.getByRole("option", { name: "32K" }));
  expect(onChange).toHaveBeenCalledWith({ context_window: 32768 });
});

test("shows a muted reasoning hint when model editing is unavailable", () => {
  renderComposer({ controls: <ComposerModelControls catalog={{ ...modelCatalog, can_manage: false, default_model_id: "fast" }}
    disabled={false} onChange={vi.fn()} onOpenModels={vi.fn()} /> });
  expect(screen.getByText("不支持思考")).toBeVisible();
  expect(screen.queryByRole("button", { name: "思考: 未启用" })).toBeNull();
});
