import type { ReactNode } from "react";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, TransportError, type ArtifactRef, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { ArtifactCard } from "../components/agent/ArtifactCard";
import { ArtifactPreviewContext } from "../components/agent/ArtifactPreviewContext";
import { MessageTimeline } from "../features/chat/MessageTimeline";
import { SDKProvider, useFaceState } from "../sdk/SDKProvider";
import { access, deferred, emptyTimeline, phaseNow, phaseOnline, sdkFixture } from "./fixture";

const maxPreviewBytes = 10 * 1024 * 1024;
const artifact: ArtifactRef = {
  artifact_id: "art_chart", conversation_id: "conv-1", direction: "hand_to_face",
  filename: "chart.png", title: "发布图表", hand_id: "hand-a", media_type: "image/png",
  size_bytes: 1024, sha256: "af".repeat(32), previewable: true,
  created_at: phaseNow, expires_at: "2099-12-09T10:19:00Z",
};

type DownloadedArtifact = Awaited<ReturnType<FaceWebSDK["artifacts"]["fetchBlob"]>>;

function imageDownload(ref = artifact, mediaType = ref.media_type, size = ref.size_bytes): DownloadedArtifact {
  return {
    blob: new Blob([new Uint8Array(size)], { type: mediaType }),
    filename: ref.filename, mediaType, sha256: ref.sha256,
  };
}

function artifactSDK() {
  const fixture = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.Artifacts]) });
  const fetchBlob = vi.fn<FaceWebSDK["artifacts"]["fetchBlob"]>().mockResolvedValue(imageDownload());
  const download = vi.fn<FaceWebSDK["artifacts"]["download"]>().mockResolvedValue(undefined);
  const sdk: FaceWebSDK = { ...fixture.sdk, artifacts: { ...fixture.sdk.artifacts, fetchBlob, download } };
  return { ...fixture, sdk, fetchBlob, download };
}

function workbench(sdk: FaceWebSDK, content: ReactNode, openPreview = vi.fn<(artifact: ArtifactRef) => void>()) {
  return <SDKProvider sdk={sdk}>
    <ArtifactPreviewContext.Provider value={openPreview}>{content}</ArtifactPreviewContext.Provider>
  </SDKProvider>;
}

const createObjectURL = vi.fn<(blob: Blob) => string>();
const revokeObjectURL = vi.fn<(url: string) => void>();

beforeEach(() => {
  createObjectURL.mockReset().mockReturnValue("blob:artifact-preview");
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

test("文件卡显示附件元数据、可折叠校验值、预览和下载操作", async () => {
  const { sdk, download, fetchBlob } = artifactSDK();
  const file = { ...artifact, filename: "results.csv", media_type: "text/csv", previewable: false };
  const openPreview = vi.fn<(artifact: ArtifactRef) => void>();
  render(workbench(sdk, <ArtifactCard artifact={file} />, openPreview));
  const user = userEvent.setup();

  expect(screen.getByText("results.csv")).toBeVisible();
  expect(screen.getByText("发布图表")).toBeVisible();
  expect(screen.getByText("hand-a")).toBeVisible();
  expect(screen.getByText("1 KiB")).toBeVisible();
  const digestToggle = screen.getByText(/SHA-256/);
  const details = digestToggle.closest("details");
  expect(details).not.toHaveAttribute("open");
  await user.click(digestToggle);
  expect(details).toHaveAttribute("open");
  expect(within(details!).getByText(file.sha256)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "预览" }));
  expect(openPreview).toHaveBeenCalledExactlyOnceWith(file);
  await user.click(screen.getByRole("button", { name: "下载" }));
  expect(download).toHaveBeenCalledWith(file.artifact_id, expect.objectContaining({ onProgress: expect.any(Function) }));
  expect(fetchBlob).not.toHaveBeenCalled();
});

test("安全位图的缩略图和预览按钮打开工作台预览，卸载卡片时撤销缩略图 URL", async () => {
  const { sdk, fetchBlob } = artifactSDK();
  const openPreview = vi.fn<(artifact: ArtifactRef) => void>();
  const { unmount } = render(workbench(sdk, <ArtifactCard artifact={artifact} />, openPreview));
  const thumbnail = await screen.findByRole("button", { name: "放大预览 chart.png" });
  expect(within(thumbnail).getByRole("img")).toHaveAttribute("src", "blob:artifact-preview");
  expect(fetchBlob).toHaveBeenCalledWith(artifact.artifact_id, expect.any(AbortSignal));
  expect(createObjectURL).toHaveBeenCalledTimes(1);

  const user = userEvent.setup();
  await user.click(thumbnail);
  await user.click(screen.getByRole("button", { name: "预览" }));
  expect(openPreview.mock.calls).toEqual([[artifact], [artifact]]);
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(revokeObjectURL).not.toHaveBeenCalled();
  unmount();
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:artifact-preview");
});

test.each([
  ["notes.md", "text/plain"],
  ["results.json", "application/json"],
  ["results.tsv", "text/tab-separated-values"],
  ["script.py", "application/octet-stream"],
  ["document.pdf", "application/pdf"],
  ["audio.wav", "audio/wav"],
  ["video.mp4", "video/mp4"],
  ["<img src=x onerror=alert(1)>.svg", "image/svg+xml"],
  ["page.html", "text/html"],
])("%s 可以打开预览，文件卡不加载缩略图", async (filename, media_type) => {
  const { sdk, fetchBlob } = artifactSDK();
  const title = "<script>alert(1)</script>";
  const file = { ...artifact, filename, title, media_type, previewable: false };
  const openPreview = vi.fn<(artifact: ArtifactRef) => void>();
  const { container } = render(workbench(sdk, <ArtifactCard artifact={file} />, openPreview));
  expect(screen.getByText(filename)).toBeVisible();
  expect(screen.getByText(title)).toBeVisible();
  expect(container.querySelector("img, iframe, object, embed, script")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "预览" }));
  expect(openPreview).toHaveBeenCalledExactlyOnceWith(file);
  expect(fetchBlob).not.toHaveBeenCalled();
  expect(createObjectURL).not.toHaveBeenCalled();
});

test.each([
  { filename: "archive.zip", media_type: "application/zip", previewable: false },
  { filename: "chart.png", media_type: "image/png", previewable: false },
  { filename: "chart.png", media_type: "image/png", previewable: true, size_bytes: maxPreviewBytes + 1 },
])("不符合预览条件的附件仅提供下载 %j", async fields => {
  const { sdk, fetchBlob, download } = artifactSDK();
  const { container } = render(workbench(sdk, <ArtifactCard artifact={{ ...artifact, ...fields }} />));
  expect(screen.getByText(fields.filename)).toBeVisible();
  expect(screen.queryByRole("button", { name: "预览" })).not.toBeInTheDocument();
  expect(container.querySelector("img, iframe, object, embed, script")).toBeNull();
  expect(fetchBlob).not.toHaveBeenCalled();
  expect(createObjectURL).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "下载" }));
  expect(download).toHaveBeenCalledWith(artifact.artifact_id, expect.objectContaining({ onProgress: expect.any(Function) }));
});

test("文件卡下载期间展示细进度条、已传输字节与百分比，完成后自动收起", async () => {
  const user = userEvent.setup();
  const { sdk, download } = artifactSDK();
  const gate = deferred<void>();
  let emitProgress: ((progress: { loaded: number; total?: number; percent?: number }) => void) | undefined;
  download.mockImplementation((_id, options) => {
    emitProgress = options?.onProgress;
    return gate.promise;
  });

  const file = { ...artifact, filename: "dataset.csv", media_type: "text/csv", size_bytes: 1024, previewable: false };
  render(workbench(sdk, <ArtifactCard artifact={file} />));

  await user.click(screen.getByRole("button", { name: "下载" }));
  expect(screen.getByRole("button", { name: "下载中…" })).toBeDisabled();
  const bar = screen.getByRole("progressbar", { name: "下载进度 dataset.csv" });
  expect(bar).toHaveAttribute("aria-valuenow", "0");
  expect(bar.firstElementChild).toHaveClass("h-1.5", "rounded-full", "bg-hp-accent");
  expect(screen.getByText("0 B / 1 KiB")).toBeVisible();
  expect(screen.getByText("0%")).toBeVisible();

  act(() => emitProgress?.({ loaded: 512, total: 1024, percent: 50 }));
  expect(bar).toHaveAttribute("aria-valuenow", "50");
  expect(screen.getByText("512 B / 1 KiB")).toBeVisible();
  expect(screen.getByText("50%")).toBeVisible();

  await act(async () => gate.resolve());
  expect(screen.queryByRole("progressbar", { name: "下载进度 dataset.csv" })).toBeNull();
  expect(screen.getByRole("button", { name: "下载" })).toBeEnabled();
});

test.each(["image/jpeg", "image/webp", "image/gif"])("%s 在 10 MiB 的边界可预览", async media_type => {
  const { sdk, fetchBlob } = artifactSDK();
  const bitmap = { ...artifact, media_type, size_bytes: maxPreviewBytes };
  fetchBlob.mockResolvedValue(imageDownload(bitmap));
  render(workbench(sdk, <ArtifactCard artifact={bitmap} />));
  expect(await screen.findByRole("button", { name: "放大预览 chart.png" })).toBeVisible();
  expect(createObjectURL).toHaveBeenCalledTimes(1);
});

test.each([
  ["服务端返回 SVG", () => imageDownload(artifact, "image/svg+xml")],
  ["Blob 类型与 MIME 头不一致", () => ({ ...imageDownload(artifact), blob: new Blob(["<svg/>"], { type: "image/svg+xml" }) })],
  ["实际 Blob 超过上限", () => imageDownload(artifact, "image/png", maxPreviewBytes + 1)],
] as const)("%s 时跳过缩略图", async (_name, response) => {
  const { sdk, fetchBlob } = artifactSDK();
  const pending = deferred<DownloadedArtifact>();
  fetchBlob.mockReturnValue(pending.promise);
  render(<SDKProvider sdk={sdk}><ArtifactCard artifact={artifact} /></SDKProvider>);
  await act(async () => pending.resolve(response()));
  expect(fetchBlob).toHaveBeenCalledTimes(1);
  expect(createObjectURL).not.toHaveBeenCalled();
  expect(screen.queryByRole("img")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "下载" })).toBeEnabled();
});

test("附件更换和登出时撤销缩略图 URL", async () => {
  const { sdk, patch, fetchBlob } = artifactSDK();
  const second = { ...artifact, artifact_id: "art_second", filename: "second.png" };
  fetchBlob.mockResolvedValueOnce(imageDownload()).mockResolvedValueOnce(imageDownload(second));
  createObjectURL.mockReturnValueOnce("blob:first").mockReturnValueOnce("blob:second");
  const view = (ref: ArtifactRef) => workbench(sdk, <ArtifactCard artifact={ref} />);
  const { rerender } = render(view(artifact));
  await screen.findByRole("button", { name: "放大预览 chart.png" });

  rerender(view(second));
  await screen.findByRole("button", { name: "放大预览 second.png" });
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:first");

  act(() => patch({ authenticated: false }));
  expect(revokeObjectURL.mock.calls).toEqual([["blob:first"], ["blob:second"]]);
  expect(screen.queryByRole("img")).not.toBeInTheDocument();
});

test("缩略图请求随卸载取消，迟到的响应不会创建 ObjectURL", async () => {
  const { sdk, fetchBlob } = artifactSDK();
  const pending = deferred<DownloadedArtifact>();
  fetchBlob.mockReturnValue(pending.promise);
  const { unmount } = render(<SDKProvider sdk={sdk}><ArtifactCard artifact={artifact} /></SDKProvider>);
  const signal = fetchBlob.mock.calls[0]?.[1] as AbortSignal | undefined;
  expect(signal?.aborted).toBe(false);
  unmount();
  expect(signal?.aborted).toBe(true);
  await act(async () => pending.resolve(imageDownload()));
  expect(createObjectURL).not.toHaveBeenCalled();
});

test.each([
  { status: 410, code: "artifact_gone" },
  { status: 404, code: "artifact_not_found" },
] as const)("下载返回 $status 时显示附件不可用", async ({ status, code }) => {
  const { sdk, download } = artifactSDK();
  download.mockRejectedValue(new TransportError(code, status));
  render(<SDKProvider sdk={sdk}><ArtifactCard artifact={{ ...artifact, previewable: false }} /></SDKProvider>);
  await userEvent.click(screen.getByRole("button", { name: "下载" }));
  expect(await screen.findByText(/已过期|已删除|不可用/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "下载" })?.matches(":enabled") ?? false).toBe(false);
});

test("缩略图返回 410 时显示附件已过期并跳过 ObjectURL", async () => {
  const { sdk, fetchBlob } = artifactSDK();
  fetchBlob.mockRejectedValue(new TransportError("artifact_gone", 410));
  render(workbench(sdk, <ArtifactCard artifact={artifact} />));
  expect(await screen.findByText(/已过期|已删除|不可用/)).toBeVisible();
  expect(screen.getByRole("button", { name: "预览" })).toBeDisabled();
  expect(createObjectURL).not.toHaveBeenCalled();
});

function publicationResult(ref: ArtifactRef) {
  const content = JSON.stringify(ref);
  return {
    stdout: "", stdout_bytes: 0, stderr_bytes: 0, output_bytes: 0,
    digest: "sha256:" + artifact.sha256, truncated: false, warnings: [],
    blocks: [{ kind: "artifact" as const, content, bytes: new TextEncoder().encode(content).byteLength }],
  };
}

function ReactiveTimeline() {
  return <MessageTimeline state={useFaceState()} onError={vi.fn()} />;
}

test("摘要消息时间线在工具折叠时显示交付文件，并合并同一附件的就绪事件", () => {
  const { sdk, patch, fetchBlob } = artifactSDK();
  const file = { ...artifact, filename: "results.csv", media_type: "text/csv", previewable: false };
  patch({
    detailMode: "summary",
    artifacts: { [file.artifact_id]: { artifact: file, conversationId: file.conversation_id, status: "ready", announced: true } },
    timelines: { "conv-1": { ...emptyTimeline, toolHistory: [{
      request_id: "req-1", ordinal: 1, tool: "publish_file", detail_mode: "summary",
      args_digest: "sha256:" + artifact.sha256, success: true, complete: true, created_at: phaseNow,
      result: publicationResult(file),
    }] } },
  });
  render(workbench(sdk, <ReactiveTimeline />));
  const timeline = screen.getByRole("region", { name: "消息历史" });
  expect(within(timeline).getByRole("button", { name: /publish_file/ })).toHaveAttribute("aria-expanded", "false");
  expect(within(timeline).getByText("results.csv")).toBeVisible();
  expect(within(timeline).getAllByRole("button", { name: "预览" })).toHaveLength(1);
  expect(within(timeline).getAllByRole("button", { name: "下载" })).toHaveLength(1);
  expect(fetchBlob).not.toHaveBeenCalled();
});

test("就绪事件在工具结果到达前展示当前会话的附件，删除后撤销预览", async () => {
  const { sdk, patch } = artifactSDK();
  const outside = { ...artifact, artifact_id: "art_outside", conversation_id: "conv-2", filename: "outside.png" };
  const listed = { ...artifact, artifact_id: "art_listed", filename: "listed.png" };
  patch({ timelines: { "conv-1": emptyTimeline } });
  render(workbench(sdk, <ReactiveTimeline />));
  expect(screen.queryByText("chart.png")).not.toBeInTheDocument();

  const readyArtifacts = {
    [artifact.artifact_id]: { artifact, conversationId: "conv-1", status: "ready", announced: true },
    [outside.artifact_id]: { artifact: outside, conversationId: "conv-2", status: "ready", announced: true },
    [listed.artifact_id]: { artifact: listed, conversationId: "conv-1", status: "ready" },
  } as const;
  act(() => patch({ artifacts: readyArtifacts }));
  expect(await screen.findByRole("button", { name: "放大预览 chart.png" })).toBeVisible();
  expect(screen.queryByText("outside.png")).not.toBeInTheDocument();
  expect(screen.queryByText("listed.png")).not.toBeInTheDocument();
  act(() => patch({ artifacts: {
    ...readyArtifacts,
    [artifact.artifact_id]: { artifact, conversationId: "conv-1", status: "deleted", announced: true },
  } }));
  expect(screen.queryByRole("img")).not.toBeInTheDocument();
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:artifact-preview");
});

test("不同文档类型展示差异化类别与类型徽章，用户已发送的上传附件在时间线消息气泡旁展示缩略图与点击预览", async () => {
  const user = userEvent.setup();
  const { sdk, patch, fetchBlob } = artifactSDK();
  const openPreview = vi.fn<(artifact: ArtifactRef) => void>();

  const uploadedPhoto: ArtifactRef = {
    ...artifact, artifact_id: "art_userphoto", direction: "face_to_hand",
    filename: "screen.png", title: undefined, hand_id: undefined,
    media_type: "image/png", previewable: true, created_at: "2026-12-08T10:18:00Z",
  };
  const uploadedDoc: ArtifactRef = {
    ...artifact, artifact_id: "art_usercsv", direction: "face_to_hand",
    filename: "dataset.csv", title: undefined, hand_id: undefined,
    media_type: "text/csv", previewable: false, created_at: "2026-12-08T10:18:05Z",
  };
  const pendingUnsent: ArtifactRef = {
    ...artifact, artifact_id: "art_unsent", direction: "face_to_hand",
    filename: "draft-only.json", title: undefined, hand_id: undefined,
    media_type: "application/json", previewable: false, created_at: "2026-12-08T10:18:10Z",
  };
  const pdfDeliverable: ArtifactRef = {
    ...artifact, artifact_id: "art_pdf", direction: "hand_to_face",
    filename: "report.pdf", media_type: "application/pdf", previewable: false,
  };

  fetchBlob.mockResolvedValue(imageDownload(uploadedPhoto));
  patch({
    artifacts: {
      [uploadedPhoto.artifact_id]: { artifact: uploadedPhoto, conversationId: "conv-1", status: "ready" },
      [uploadedDoc.artifact_id]: { artifact: uploadedDoc, conversationId: "conv-1", status: "ready" },
      [pendingUnsent.artifact_id]: { artifact: pendingUnsent, conversationId: "conv-1", status: "ready" },
      [pdfDeliverable.artifact_id]: { artifact: pdfDeliverable, conversationId: "conv-1", status: "ready", announced: true },
    },
    timelines: {
      "conv-1": {
        ...emptyTimeline,
        messages: [
          { id: 1, seq: 1, role: "user", content: "请核对截图和表格", created_at: phaseNow },
          { id: 2, seq: 2, role: "assistant", content: "已生成 PDF 报告。", created_at: phaseNow },
        ],
      },
    },
  });

  render(workbench(sdk, <MessageTimeline state={sdk.getState()} onError={vi.fn()}
    pendingAttachmentIds={new Set([pendingUnsent.artifact_id])} />, openPreview));

  // Unsent composer attachment stays out of the timeline.
  expect(screen.queryByText("draft-only.json")).not.toBeInTheDocument();

  // User message displays both the uploaded bitmap thumbnail and the CSV document chip with distinct categories.
  const photoBtn = await screen.findByRole("button", { name: "预览附件 screen.png" });
  expect(photoBtn).toHaveAttribute("data-file-category", "bitmap");
  expect(within(photoBtn).getByRole("img", { name: "screen.png" })).toHaveAttribute("src", "blob:artifact-preview");

  const csvBtn = screen.getByRole("button", { name: "预览附件 dataset.csv" });
  expect(csvBtn).toHaveAttribute("data-file-category", "spreadsheet");
  expect(within(csvBtn).getByText("CSV")).toBeVisible();

  // Assistant ArtifactCard displays distinct PDF category & badge.
  const pdfCard = screen.getByText("report.pdf").closest("article");
  expect(pdfCard).toHaveAttribute("data-file-category", "pdf");
  expect(within(pdfCard!).getByText("PDF")).toBeVisible();

  await user.click(photoBtn);
  await user.click(csvBtn);
  expect(openPreview.mock.calls).toEqual([[uploadedPhoto], [uploadedDoc]]);
});

test("Typst 与 Rust 等代码文本产物展示代码分类图标与专属类型徽章（TYP / RS）并支持点击预览", () => {
  const { sdk } = artifactSDK();
  const openPreview = vi.fn<(artifact: ArtifactRef) => void>();
  const typArtifact: ArtifactRef = {
    ...artifact, artifact_id: "art_typ", direction: "hand_to_face",
    filename: "report.typ", media_type: "text/plain", previewable: false,
  };
  const rustArtifact: ArtifactRef = {
    ...artifact, artifact_id: "art_rs", direction: "hand_to_face",
    filename: "main.rs", media_type: "text/plain", previewable: false,
  };

  render(workbench(sdk, <>
    <ArtifactCard artifact={typArtifact} />
    <ArtifactCard artifact={rustArtifact} />
  </>, openPreview));

  const typCard = screen.getByText("report.typ").closest("article")!;
  expect(typCard).toHaveAttribute("data-file-category", "code");
  expect(within(typCard).getByText("TYP")).toBeVisible();
  expect(within(typCard).getByRole("button", { name: "预览" })).toBeEnabled();

  const rustCard = screen.getByText("main.rs").closest("article")!;
  expect(rustCard).toHaveAttribute("data-file-category", "code");
  expect(within(rustCard).getByText("RS")).toBeVisible();
  expect(within(rustCard).getByRole("button", { name: "预览" })).toBeEnabled();
});
