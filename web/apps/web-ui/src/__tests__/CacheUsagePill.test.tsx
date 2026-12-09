import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { CacheUsagePill } from "../components/agent/CacheUsagePill";
import { usageFixture } from "./fixture";

test.each([
  [70, "text-hp-success", "bg-hp-success-soft"],
  [69, "text-hp-text-secondary", "bg-secondary"],
  [30, "text-hp-text-secondary", "bg-secondary"],
  [29, "text-hp-text-muted", "bg-hp-sidebar"],
  [0, "text-hp-text-muted", "bg-hp-sidebar"],
])("renders the %i%% cache hit band and formats an unknown context window", (percent, textColor, background) => {
  render(<CacheUsagePill usage={{ ...usageFixture, last_turn: {
    input_tokens: 1000, cache_read_tokens: 10 * percent, output_tokens: 100,
  } }} />);
  expect(screen.getByRole("button", { name: `缓存 ${percent}% · 1K` })).toHaveClass(textColor, background, "tabular-nums");
});

test("shows latest and cumulative token counts, context occupancy, and opens usage settings", async () => {
  const onOpenUsage = vi.fn();
  const user = userEvent.setup();
  render(<CacheUsagePill usage={usageFixture} onOpenUsage={onOpenUsage} />);
  const trigger = screen.getByRole("button", { name: "缓存 94% · 18.2K / 1M" });
  await user.click(trigger);
  const popover = screen.getByRole("dialog", { name: "缓存与上下文" });
  const latest = within(popover.querySelector("section")!);
  expect(latest.getByRole("heading", { name: "本轮（最新响应）" })).toBeVisible();
  expect(latest.getByText("18,200 Token")).toBeVisible();
  expect(latest.getByText("17,108 Token (94%)")).toBeVisible();
  expect(latest.getByText("204 Token")).toBeVisible();
  expect(latest.getByText("800 Token")).toBeVisible();
  const totals = within(popover.querySelectorAll("section")[1]!);
  expect(totals.getByRole("heading", { name: "会话累计（2 轮）" })).toBeVisible();
  expect(totals.getByText("18,000 Token (60%)")).toBeVisible();
  expect(totals.queryByText("总缓存写入")).toBeNull();
  expect(within(popover).getByRole("progressbar", { name: "上下文占用" })).toHaveAttribute("aria-valuenow", "2");
  expect(popover).not.toHaveTextContent(/[\p{Sc}]|价格|费用|成本/u);
  await user.click(within(popover).getByRole("button", { name: "查看用量详情" }));
  expect(onOpenUsage).toHaveBeenCalledOnce();
  expect(popover).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});
