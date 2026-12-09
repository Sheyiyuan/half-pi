import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { ThinkingBlock } from "../features/chat/ThinkingBlock";

test("shows elapsed thinking time and automatically collapses when the answer starts", async () => {
  const user = userEvent.setup();
  vi.useFakeTimers();
  try {
    vi.setSystemTime(1000);
    const { rerender } = render(<ThinkingBlock content={"第一步\n第二步"} streaming startedAt={1000} />);
    expect(screen.getByRole("button", { name: "正在思考… 0.0s" })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText(/第一步/)).toBeVisible();
    act(() => vi.advanceTimersByTime(2400));
    expect(screen.getByRole("button", { name: "正在思考… 2.4s" })).toBeVisible();
    rerender(<ThinkingBlock content={"第一步\n第二步"} streaming={false} startedAt={1000} endedAt={3400} />);
    expect(screen.getByRole("button", { name: "已思考 2.4s" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(/第一步/)).not.toBeInTheDocument();
  } finally {
    vi.useRealTimers();
  }
  const button = screen.getByRole("button", { name: "已思考 2.4s" });
  await user.click(button);
  expect(button).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByText(/第一步/)).toBeVisible();
  await user.click(button);
  expect(button).toHaveAttribute("aria-expanded", "false");
});

test("respects an explicit toggle when thinking ends", async () => {
  const { rerender } = render(<ThinkingBlock content="思考中" streaming />);
  const button = screen.getByRole("button", { name: "正在思考…" });
  await userEvent.click(button);
  await userEvent.click(button);
  rerender(<ThinkingBlock content="思考中" streaming={false} />);
  expect(screen.getByRole("button", { name: "思考过程" })).toHaveAttribute("aria-expanded", "true");
});

test("history starts collapsed and displays escaped plain text", async () => {
  const content = "<img src=x onerror=alert(1)>";
  const { container } = render(<ThinkingBlock content={content} streaming={false} />);
  const button = screen.getByRole("button", { name: "思考过程" });
  expect(button).toHaveAttribute("aria-expanded", "false");
  await userEvent.click(button);
  expect(screen.getByText(content)).toBeVisible();
  expect(container.querySelector("img")).toBeNull();
});
