import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, TransportError, type ArtifactRef, type ArtifactStatus, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { ArtifactPreviewPanel } from "../components/agent/ArtifactPreviewPanel";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, phaseNow, phaseOnline, sdkFixture } from "./fixture";

type DownloadedArtifact = Awaited<ReturnType<FaceWebSDK["artifacts"]["fetchBlob"]>>;
const genericType = "application/octet-stream";

function sample(filename: string, mediaType: string, contents: string, responseType = genericType, id = "art_preview") {
  const blob = new Blob([contents], { type: responseType });
  const artifact: ArtifactRef = {
    artifact_id: id, conversation_id: "conv-1", direction: "hand_to_face", filename,
    media_type: mediaType, size_bytes: blob.size, sha256: "ad".repeat(32), previewable: mediaType === "image/png",
    created_at: phaseNow, expires_at: "2099-12-09T10:19:00Z",
  };
  return { artifact, file: { blob, filename, mediaType: responseType, sha256: artifact.sha256 } };
}

function panelFixture(file?: DownloadedArtifact) {
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.Artifacts]) });
  const fetchBlob = vi.fn<FaceWebSDK["artifacts"]["fetchBlob"]>();
  const download = vi.fn<FaceWebSDK["artifacts"]["download"]>().mockResolvedValue(undefined);
  const onClose = vi.fn();
  if (file) fetchBlob.mockResolvedValue(file);
  const panelSDK = { ...sdk, artifacts: { ...sdk.artifacts, fetchBlob, download } };
  const view = (artifact: ArtifactRef, options?: { returnToActivity?: boolean; status?: ArtifactStatus }) =>
    <SDKProvider sdk={panelSDK}><ArtifactPreviewPanel artifact={artifact} onClose={onClose} {...options} /></SDKProvider>;
  return { fetchBlob, download, onClose, view };
}

const createObjectURL = vi.fn<(blob: Blob) => string>();
const revokeObjectURL = vi.fn<(url: string) => void>();

beforeEach(() => {
  createObjectURL.mockReset().mockReturnValue("blob:preview");
  revokeObjectURL.mockReset();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = createObjectURL;
    static revokeObjectURL = revokeObjectURL;
  });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test("显示加载状态，通过 SafeMarkdown 预览并支持复制、下载和返回活动", async () => {
  const contents = '# 工作报告\n\n**完成**\n\n<img src=x onerror="alert(1)">\n\n[坏链接](javascript:alert%281%29)';
  // The reference MIME identifies extensionless text when the attachment endpoint returns octet-stream.
  const { artifact, file } = sample("report", "text/markdown", contents);
  const { view, fetchBlob, download, onClose } = panelFixture();
  const response = deferred<DownloadedArtifact>();
  fetchBlob.mockReturnValue(response.promise);
  const user = userEvent.setup();
  const { container } = render(view(artifact, { returnToActivity: true }));

  expect(screen.getByRole("status")).toHaveTextContent("正在加载预览");
  expect(fetchBlob).toHaveBeenCalledExactlyOnceWith(artifact.artifact_id, expect.any(AbortSignal));
  response.resolve(file);
  expect(await screen.findByRole("heading", { name: "工作报告" })).toBeVisible();
  expect(screen.getByText("完成").tagName).toBe("STRONG");
  expect(container.querySelector("img, [onerror], [href^='javascript:']")).toBeNull();
  expect(screen.queryByText("正在加载预览…")).toBeNull();
  expect(createObjectURL).not.toHaveBeenCalled();

  await user.click(screen.getByRole("button", { name: "复制预览内容" }));
  expect(await navigator.clipboard.readText()).toBe(contents);
  expect(screen.getByText("已复制")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "下载" }));
  expect(download).toHaveBeenCalledExactlyOnceWith(artifact.artifact_id);
  await user.click(screen.getByRole("button", { name: "返回活动" }));
  expect(onClose).toHaveBeenCalledTimes(1);
});

test.each(["notes.md", "notes.markdown"])("Markdown 默认显示预览，可切换到高亮源码 %s", async filename => {
  const contents = "# 工作报告\n\n**完成**\n\n<img src=x onerror=alert(1)>";
  const { artifact, file } = sample(filename, "text/plain", contents);
  const { fetchBlob, view } = panelFixture(file);
  const user = userEvent.setup();
  const { container } = render(view(artifact));
  const heading = await screen.findByRole("heading", { name: "工作报告" });
  const modes = within(screen.getByRole("group", { name: "文件显示模式" }));
  const source = modes.getByRole("button", { name: "源码" });
  const preview = modes.getByRole("button", { name: "预览" });
  expect(preview).toHaveAttribute("aria-pressed", "true");
  expect(source).toHaveAttribute("aria-pressed", "false");
  expect(container.querySelector("code.hljs, iframe, img")).toBeNull();

  await user.click(source);
  expect(source).toHaveAttribute("aria-pressed", "true");
  expect(heading).not.toBeInTheDocument();
  await waitFor(() => expect(container.querySelector("code.language-markdown .hljs-section")?.textContent).toBe("# 工作报告"));
  expect(container.querySelector("code.language-markdown")?.textContent).toBe(contents);
  expect(container.querySelector("iframe, img, [onerror]")).toBeNull();

  await user.click(preview);
  expect(await screen.findByRole("heading", { name: "工作报告" })).toBeVisible();
  expect(preview).toHaveAttribute("aria-pressed", "true");
  expect(container.querySelector("code.hljs, iframe, img")).toBeNull();
  expect(fetchBlob).toHaveBeenCalledTimes(1);
});

test("加载代码语言的高亮模块，并以纯文本保留代码中的标签", async () => {
  const contents = 'package main\nconst markup = `<script>alert(1)</script>`';
  const { artifact, file } = sample("main.go", genericType, contents);
  const { container } = render(panelFixture(file).view(artifact));
  await waitFor(() => expect(container.querySelector("code.language-go .hljs-keyword")?.textContent).toBe("package"));
  expect(container.querySelector("code.language-go")?.textContent).toBe(contents);
  expect(container.querySelector("script")).toBeNull();
  expect(screen.queryByRole("group", { name: "文件显示模式" })).toBeNull();
});

test.each([
  ['{"ok":true,"count":[1,2]}', '{\n  "ok": true,\n  "count": [\n    1,\n    2\n  ]\n}'],
  ['{"invalid":}', '{"invalid":}'],
])("以代码显示 JSON，解析失败时保留原文 %s", async (contents, expected) => {
  const { artifact, file } = sample("result.JSON", genericType, contents);
  const { container } = render(panelFixture(file).view(artifact));
  await waitFor(() => expect(container.querySelector("pre > code")?.textContent).toBe(expected));
});

test.each([
  ["report.csv", "text/csv", 'name,value\r\n"a,b","line 1\nline 2"', "a,b", "line 1\nline 2"],
  ["report.tsv", "text/tab-separated-values", 'name\tvalue\n"a\tb"\tplain', "a\tb", "plain"],
])("将分隔文本显示为带固定表头的表格 %s", async (filename, type, contents, first, second) => {
  const { artifact, file } = sample(filename, type, contents);
  render(panelFixture(file).view(artifact));
  const table = await screen.findByRole("table", { name: filename });
  const header = within(table).getByRole("columnheader", { name: "name" });
  expect(header.closest("thead")).toHaveClass("sticky", "top-0");
  expect(within(table).getAllByRole("cell").map(cell => cell.textContent)).toEqual([first, second]);
});

test("截断超限表格并显示行列上限", async () => {
  const body = Array.from({ length: 200 }, (_, i) => `row ${i}`).join("\n");
  const { artifact, file } = sample("report.csv", "text/csv", `name\n${body}`);
  render(panelFixture(file).view(artifact));
  const table = await screen.findByRole("table");
  expect(within(table).getAllByRole("row")).toHaveLength(200);
  expect(within(table).queryByText("row 199")).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent("200 行和 50 列");
});

test("显示文本 UTF-8 截断提示，且不会输出被截断的字符", async () => {
  const contents = `${"a".repeat(2 * 1024 * 1024 - 1)}汉`;
  const { artifact, file } = sample("output.log", "text/plain", contents);
  const { container } = render(panelFixture(file).view(artifact));
  expect(await screen.findByText("文件超过 2 MiB，仅显示开头内容。")).toBeVisible();
  const text = container.querySelector("pre > code")?.textContent;
  expect(text?.length).toBe(2 * 1024 * 1024 - 1);
  expect(text?.charAt(text.length - 1)).toBe("a");
});

test("拒绝含 NUL 的伪装文本，同时允许下载原文件", async () => {
  const { artifact, file } = sample("binary.log", "text/plain", "message\x00disguised payload");
  const { container } = render(panelFixture(file).view(artifact));
  expect(await screen.findByRole("alert")).toHaveTextContent("二进制数据");
  expect(screen.queryByRole("button", { name: "复制预览内容" })).toBeNull();
  expect(screen.getByRole("button", { name: "下载" })).toBeEnabled();
  expect(container.querySelector("pre, iframe, img")).toBeNull();
  expect(createObjectURL).not.toHaveBeenCalled();
});

test.each([
  ["active.html", "text/html", '<img src=x onerror="alert(1)"><script>alert(2)</script>', genericType, false],
  ["active.htm", "text/plain", "<h1>HTML report</h1>", genericType, false],
  ["active.svg", "image/svg+xml", '<svg onload="alert(1)"><script>alert(2)</script></svg>', genericType, true],
  ["misnamed.md", "text/markdown", '<svg onload="alert(1)"></svg>', "image/svg+xml", true],
] as const)("活动标记默认显示源码，在空 sandbox 内预览 %s", async (filename, type, contents, responseType, svg) => {
  const { artifact, file } = sample(filename, type, contents, responseType);
  const { fetchBlob, view } = panelFixture(file);
  const user = userEvent.setup();
  const { container } = render(view(artifact));
  const modes = within(await screen.findByRole("group", { name: "文件显示模式" }));
  const source = modes.getByRole("button", { name: "源码" });
  const preview = modes.getByRole("button", { name: "预览" });
  expect(source).toHaveAttribute("aria-pressed", "true");
  expect(preview).toHaveAttribute("aria-pressed", "false");
  await waitFor(() => expect(container.querySelector("code.language-xml .hljs-tag")).toBeInTheDocument());
  expect(container.querySelector("code.language-xml")?.textContent).toBe(contents);
  expect(screen.getByRole("button", { name: "复制预览内容" })).toBeEnabled();
  expect(container.querySelector("code svg, img, script, iframe, [onload], [onerror]")).toBeNull();

  await user.click(preview);
  const frame = container.querySelector("iframe");
  expect(frame).toHaveAttribute("title", filename);
  expect(frame).toHaveAttribute("sandbox", "");
  const srcDoc = frame?.getAttribute("srcdoc");
  if (svg) {
    expect(srcDoc).toContain("<!doctype html>");
    expect(srcDoc).toContain("place-items: center");
    expect(srcDoc).toContain(`<body>${contents}</body>`);
  } else {
    expect(srcDoc).toBe(contents);
  }
  expect(preview).toHaveAttribute("aria-pressed", "true");
  expect(container.querySelector("pre, img, script, [onload], [onerror]")).toBeNull();

  await user.click(source);
  expect(frame).not.toBeInTheDocument();
  expect(source).toHaveAttribute("aria-pressed", "true");
  expect(container.querySelector("code.language-xml")?.textContent).toBe(contents);
  expect(fetchBlob).toHaveBeenCalledTimes(1);
  expect(createObjectURL).not.toHaveBeenCalled();
});

test("以 PDF MIME 打开经校验的附件并提供下载提示", async () => {
  const { artifact, file } = sample("report.pdf", genericType, "%PDF-1.7\n");
  const { container, unmount } = render(panelFixture(file).view(artifact));
  expect(await screen.findByText(/如果浏览器无法显示 PDF/)).toBeVisible();
  expect(container.querySelector('iframe[title="report.pdf"]')).toHaveAttribute("src", "blob:preview");
  expect(createObjectURL.mock.calls[0]?.[0].type).toBe("application/pdf");
  unmount();
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:preview");
});

test("拒绝伪装成 PDF 的 HTML 文件", async () => {
  const { artifact, file } = sample("script.pdf", "application/pdf", "<html><script>alert(1)</script></html>");
  const { container } = render(panelFixture(file).view(artifact));
  expect(await screen.findByRole("alert")).toHaveTextContent("无法预览此文件");
  expect(container.querySelector("iframe, script")).toBeNull();
  expect(createObjectURL).not.toHaveBeenCalled();
});

test.each([
  ["voice.mp3", "audio/mpeg", "audio"],
  ["demo.webm", "video/webm", "video"],
])("使用原生媒体控件和正确的 Blob 类型 %s", async (filename, type, tag) => {
  const { artifact, file } = sample(filename, type, "media data");
  const { container, unmount } = render(panelFixture(file).view(artifact));
  await waitFor(() => expect(container.querySelector(tag)).toHaveAttribute("src", "blob:preview"));
  expect(container.querySelector(tag)).toHaveAttribute("controls");
  expect(container.querySelector(tag)).toHaveAttribute("preload", "metadata");
  expect(createObjectURL.mock.calls[0]?.[0].type).toBe(type);
  expect(screen.queryByRole("button", { name: "复制预览内容" })).toBeNull();
  unmount();
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:preview");
});

test.each([
  [410, "文件已过期或删除。"],
  [404, "文件不可用。"],
])("区分文件访问错误 HTTP %i", async (status, message) => {
  const { artifact } = sample("report.txt", "text/plain", "report");
  const { fetchBlob, view } = panelFixture();
  fetchBlob.mockRejectedValue(new TransportError("http_error", status));
  render(view(artifact));
  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expect(screen.getByRole("button", { name: "下载" })).toBeDisabled();
});

test("401 交给 SDK 的登录失效处理", async () => {
  const { artifact } = sample("report.txt", "text/plain", "report");
  const { fetchBlob, view } = panelFixture();
  fetchBlob.mockRejectedValue(new TransportError("unauthorized", 401));
  render(view(artifact));
  await waitFor(() => expect(screen.getByRole("button", { name: "下载" })).toBeDisabled());
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("status")).toBeNull();
});

test("解析真实位图时要求响应 MIME 和 Blob 类型一致", async () => {
  const { artifact, file } = sample("chart.png", "image/png", "image", genericType);
  const { container } = render(panelFixture(file).view(artifact));
  expect(await screen.findByRole("alert")).toHaveTextContent("无法预览此文件");
  expect(container.querySelector("img")).toBeNull();
  expect(createObjectURL).not.toHaveBeenCalled();
});

test("切换文件和卸载会取消请求、撤销 ObjectURL 并忽略迟到的响应", async () => {
  const image = (id: string) => sample(`${id}.png`, "image/png", "image", "image/png", id);
  const first = image("art_first");
  const slow = image("art_slow");
  const last = image("art_last");
  const pending = deferred<DownloadedArtifact>();
  const { view, fetchBlob } = panelFixture();
  fetchBlob.mockResolvedValueOnce(first.file).mockReturnValueOnce(pending.promise).mockResolvedValueOnce(last.file);
  createObjectURL.mockReturnValueOnce("blob:first").mockReturnValueOnce("blob:last");
  const { rerender, unmount } = render(view(first.artifact));
  expect(await screen.findByRole("img", { name: first.artifact.filename })).toHaveAttribute("src", "blob:first");

  rerender(view(slow.artifact));
  expect((fetchBlob.mock.calls[0]?.[1] as AbortSignal | undefined)?.aborted).toBe(true);
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:first");
  expect(screen.queryByRole("img")).toBeNull();
  rerender(view(last.artifact));
  expect((fetchBlob.mock.calls[1]?.[1] as AbortSignal | undefined)?.aborted).toBe(true);
  expect(await screen.findByRole("img", { name: last.artifact.filename })).toHaveAttribute("src", "blob:last");
  await act(async () => pending.resolve(slow.file));
  expect(screen.getByRole("img", { name: last.artifact.filename })).toBeVisible();
  expect(createObjectURL).toHaveBeenCalledTimes(2);

  unmount();
  expect((fetchBlob.mock.calls[2]?.[1] as AbortSignal | undefined)?.aborted).toBe(true);
  expect(revokeObjectURL.mock.calls).toEqual([["blob:first"], ["blob:last"]]);
});

test("已删除的文件撤销当前预览且不重复下载", async () => {
  const { artifact, file } = sample("chart.png", "image/png", "image", "image/png");
  const { view, fetchBlob } = panelFixture(file);
  const { rerender } = render(view(artifact));
  expect(await screen.findByRole("img")).toBeVisible();
  rerender(view(artifact, { status: "deleted" }));
  expect(screen.getByRole("alert")).toHaveTextContent("文件已过期或删除。");
  expect(screen.queryByRole("img")).toBeNull();
  expect(fetchBlob).toHaveBeenCalledTimes(1);
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:preview");
});
