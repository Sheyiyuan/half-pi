import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { SafeMarkdown } from "../components/SafeMarkdown";

test("滤除原始 HTML 和危险链接，只输出受控的 Markdown", () => {
  const { container } = render(<SafeMarkdown content={[
    "<script>alert(1)</script>", '<img src=x onerror="alert(1)">',
    "[坏链接](javascript:alert%281%29) [相对地址](/private) [其他协议](ftp://example.com/file)",
    "[安全链接](https://example.com) [邮件](mailto:team@example.com)", "",
    '<a href="https://raw.example" onerror="alert(1)">原始链接</a>',
  ].join("\n\n")} />);
  expect(container.querySelector("script, img, [onerror], [href^='javascript:']")).toBeNull();
  expect(screen.getAllByRole("link")).toHaveLength(2);
  expect(screen.getByRole("link", { name: "安全链接" })).toHaveAttribute("href", "https://example.com");
  expect(screen.getByRole("link", { name: "安全链接" })).toHaveAttribute("target", "_blank");
  expect(screen.getByRole("link", { name: "安全链接" })).toHaveAttribute("rel", "noopener noreferrer");
});

test("渲染 Markdown 表格时不产生 React 控制台错误", () => {
  const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
  try {
    render(<SafeMarkdown content={"| 名称 |\n| --- |\n| 半派 |"} />);
    expect(screen.getByRole("columnheader", { name: "名称" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "半派" })).toBeInTheDocument();
    expect(consoleError).not.toHaveBeenCalled();
  } finally {
    consoleError.mockRestore();
  }
});

test("代码块保留文本并只复制可见代码", async () => {
  const user = userEvent.setup();
  render(<SafeMarkdown content={'```html\n<img onerror="x">\n```'} />);
  expect(screen.getByText("html")).toBeInTheDocument();
  expect(screen.getByText('<img onerror="x">')).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "复制代码" }));
  expect(await navigator.clipboard.readText()).toBe('<img onerror="x">\n');
});
