import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { useState } from "react";
import { WorkbenchDock } from "../components/agent/WorkbenchDock";

const base = {
  keyboard: false, height: 700, top: 0, workspace: <button>对话操作</button>,
  onCloseActivity: vi.fn(), mobileTab: "conversations", onMobileTab: vi.fn(), pendingCount: 0,
} as const;

test.each([true, false])("宽屏停靠文件预览并保留主区最小宽度（侧栏 %s）", sidebar => {
  const { rerender } = render(<WorkbenchDock {...base} layout="wide" sidebar={sidebar && <nav>最近对话</nav>}
    activity={<button>活动操作</button>} preview={<p>文件内容</p>} />);
  const main = screen.getByRole("main");
  const preview = screen.getByRole("complementary", { name: "文件预览" });
  const grid = main.parentElement;
  expect(preview.parentElement).toBe(grid);
  expect(grid).toHaveClass(sidebar
    ? "grid-cols-[248px_minmax(360px,1fr)_clamp(420px,42vw,680px)]"
    : "grid-cols-[minmax(360px,1fr)_clamp(420px,42vw,680px)]");
  expect(within(main).getByRole("button", { name: "对话操作" })).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("button", { name: "活动操作" })).toBeNull();

  rerender(<WorkbenchDock {...base} layout="wide" sidebar={sidebar && <nav>最近对话</nav>}
    activity={<button>活动操作</button>} />);
  expect(screen.getByRole("button", { name: "活动操作" })).toBeVisible();
  expect(grid).toHaveClass(sidebar ? "grid-cols-[248px_minmax(0,1fr)_352px]" : "grid-cols-[minmax(0,1fr)_352px]");
});

test.each(["medium", "mobile"] as const)("%s 使用右侧 Sheet，关闭后恢复聊天焦点", async layout => {
  const onClosePreview = vi.fn();
  function Dock() {
    const [open, setOpen] = useState(false);
    const close = () => { onClosePreview(); setOpen(false); };
    return <WorkbenchDock {...base} layout={layout} keyboard={layout === "mobile"} top={24}
      workspace={<button onClick={() => setOpen(true)}>打开预览</button>} onClosePreview={close}
      preview={open && <button data-initial-focus onClick={close}>关闭预览</button>} />;
  }
  render(<Dock />);
  const user = userEvent.setup();
  const trigger = screen.getByRole("button", { name: "打开预览" });
  await user.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "文件预览" });
  expect(dialog).toHaveAttribute("data-side", "right");
  expect(dialog).toHaveClass("h-[var(--hp-viewport-height,100dvh)]");
  expect(screen.queryByRole("complementary", { name: "文件预览" })).toBeNull();
  if (layout === "mobile") {
    expect(dialog).toHaveClass("w-full", "pt-[env(safe-area-inset-top)]", "pb-[env(safe-area-inset-bottom)]",
      "pl-[env(safe-area-inset-left)]", "pr-[env(safe-area-inset-right)]");
    expect(dialog.closest(".workbench")).toHaveStyle("--hp-viewport-top: 24px");
  } else {
    expect(dialog).toHaveClass("w-[min(680px,85vw)]");
    expect(dialog).not.toHaveClass("w-full");
  }
  expect(within(dialog).getByRole("button", { name: "关闭预览" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(onClosePreview).toHaveBeenCalledTimes(1);
  expect(dialog).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});

test("从活动抽屉打开文件后，Escape 只关闭预览并回到原活动", async () => {
  const onCloseActivity = vi.fn();
  function Dock() {
    const [open, setOpen] = useState(false);
    return <WorkbenchDock {...base} layout="mobile" onCloseActivity={onCloseActivity} onClosePreview={() => setOpen(false)}
      activity={<button data-initial-focus onClick={() => setOpen(true)}>活动中的文件</button>}
      preview={open && <button data-initial-focus onClick={() => setOpen(false)}>返回活动</button>} />;
  }
  render(<Dock />);
  const user = userEvent.setup();
  const trigger = screen.getByRole("button", { name: "活动中的文件" });
  await user.click(trigger);
  expect(screen.getByRole("button", { name: "返回活动" })).toHaveFocus();
  expect(screen.queryByRole("dialog", { name: "会话活动" })).toBeNull();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog", { name: "文件预览" })).toBeNull();
  expect(within(screen.getByRole("dialog", { name: "会话活动" })).getByRole("button", { name: "活动中的文件" })).toBe(trigger);
  expect(trigger).toHaveFocus();
  expect(onCloseActivity).not.toHaveBeenCalled();
});
