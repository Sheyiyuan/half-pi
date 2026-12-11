import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, TransportError, type ArtifactRef, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { access, deferred, emptyTimeline, phaseConversation, phaseNow, phaseOnline, sdkFixture } from "./fixture";

function uploadedRef(index: number, conversationId = phaseConversation.conversation_id, filename = `file-${index}.txt`, size = 5): ArtifactRef {
  return {
    artifact_id: `art_up${index}`,
    conversation_id: conversationId,
    direction: "face_to_hand",
    filename,
    media_type: "text/plain",
    size_bytes: size,
    sha256: "cd".repeat(32),
    previewable: false,
    created_at: phaseNow,
    expires_at: "2099-12-09T10:19:00Z",
  };
}

function capabilitiesWithArtifacts(scopes?: Parameters<typeof access>[0], maxArtifactBytes = 1024) {
  const base = access(scopes, [FaceFeature.Artifacts]);
  return { ...base, limits: { ...base.limits, max_artifact_bytes: maxArtifactBytes } };
}

test("附件按钮受 artifacts.v1 与会话写权限门控", () => {
  const withoutFeature = sdkFixture({ ...phaseOnline, capabilities: access() });
  const { unmount } = render(<App sdk={withoutFeature.sdk} />);
  expect(screen.queryByRole("button", { name: "添加附件" })).toBeNull();
  unmount();

  const withoutWriteScope = sdkFixture({
    ...phaseOnline,
    capabilities: capabilitiesWithArtifacts(["face:chat", "face:sessions:read"]),
  });
  render(<App sdk={withoutWriteScope.sdk} />);
  expect(screen.queryByRole("button", { name: "添加附件" })).toBeNull();
});

test("已有对话支持选文件、拖拽高亮与剪贴板粘贴，发送携带 artifact_ids 并在接纳后清空", async () => {
  const user = userEvent.setup();
  let count = 0;
  const uploadGate = deferred<ArtifactRef>();
  const upload = vi.fn<FaceWebSDK["artifacts"]["upload"]>((conversationId, file) => {
    const index = ++count;
    const blob = file instanceof Blob ? file : file.blob;
    const name = file instanceof Blob ? file.name : file.filename;
    if (index === 1) return uploadGate.promise;
    return Promise.resolve(uploadedRef(index, conversationId, name, blob.size));
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "sent", status: "succeeded" }));
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: capabilitiesWithArtifacts(),
    timelines: { [phaseConversation.conversation_id]: emptyTimeline },
  });

  const { container } = render(<App sdk={{
    ...sdk,
    artifacts: { ...sdk.artifacts, upload },
    chat: { ...sdk.chat, send },
  }} />);

  expect(screen.getByRole("button", { name: "添加附件" })).toBeEnabled();
  const input = screen.getByRole("textbox", { name: "消息" });
  await user.type(input, "请分析这些文件");

  // 1. File picker -> shows uploading chip and blocks Send until upload resolves.
  const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
  const picked = new File(["hello"], "report.csv", { type: "text/csv" });
  await user.upload(fileInput, picked);
  const list = screen.getByRole("list", { name: "已添加附件" });
  expect(within(list).getByText("report.csv")).toBeVisible();
  expect(within(list).getByText("上传中…")).toBeVisible();
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();

  await act(async () => uploadGate.resolve(uploadedRef(1, phaseConversation.conversation_id, "report.csv", 5)));
  expect(within(list).queryByText("上传中…")).toBeNull();
  expect(screen.getByRole("button", { name: "发送" })).toBeEnabled();

  // 2. Drag-and-drop -> shows drop highlight on dragEnter and uploads dropped file.
  const form = screen.getByRole("form", { name: "消息输入区" });
  const dropped = new File(["data"], "notes.md", { type: "text/markdown" });
  fireEvent.dragEnter(form, { dataTransfer: { types: ["Files"], files: [dropped] } });
  expect(form).toHaveAttribute("data-dropping", "true");
  fireEvent.drop(form, { dataTransfer: { types: ["Files"], files: [dropped] } });
  expect(form).not.toHaveAttribute("data-dropping");
  expect(await within(list).findByText("notes.md")).toBeVisible();

  // 3. Clipboard paste of an unnamed screenshot -> synthesizes paste-*.png and allows removal.
  const screenshot = new File([Uint8Array.of(1, 2, 3)], "", { type: "image/png" });
  fireEvent.paste(input, {
    clipboardData: {
      files: [screenshot],
      items: [{ kind: "file", getAsFile: () => screenshot }],
      getData: () => "",
    },
  });
  const pastedName = await within(list).findByText(/^paste-\d+\.png$/);
  expect(pastedName).toBeVisible();

  // Remove the dropped file before sending.
  await user.click(screen.getByRole("button", { name: "移除附件 notes.md" }));
  expect(within(list).queryByText("notes.md")).toBeNull();

  // 4. Send forwards remaining artifact_ids in order and clears chips once accepted.
  await user.click(screen.getByRole("button", { name: "发送" }));
  expect(send).toHaveBeenCalledExactlyOnceWith(undefined, { conversationId: "conv-1", artifactIds: ["art_up1", "art_up3"] });
  expect(screen.queryByRole("list", { name: "已添加附件" })).toBeNull();
});

test("新对话草稿暂存附件，发送时先创建会话再上传文件并附带 artifact_ids", async () => {
  const user = userEvent.setup();
  const events: string[] = [];
  const create = vi.fn<FaceWebSDK["conversations"]["create"]>(async () => {
    events.push("create");
    return { ...phaseConversation, conversation_id: "conv-created", name: "新建会话" };
  });
  const upload = vi.fn<FaceWebSDK["artifacts"]["upload"]>(async (conversationId, file) => {
    const name = file instanceof Blob ? file.name : file.filename;
    events.push(`upload:${conversationId}:${name}`);
    return uploadedRef(1, conversationId, name, 4);
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async (text, options) => {
    const target = options?.conversationId ?? sdk.getState().selection.id;
    events.push(`send:${target}:${text ?? sdk.getState().drafts[target]?.text}:${options?.artifactIds?.join(",")}`);
    return { request_id: "sent", status: "succeeded" };
  });

  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    capabilities: capabilitiesWithArtifacts(),
    selection: { id: "draft-initial", isDraftNew: true },
    conversations: [],
    drafts: { "draft-initial": { text: "" } },
  });

  const { container } = render(<App sdk={{
    ...sdk,
    conversations: {
      ...sdk.conversations,
      create: async options => {
        const created = await create(options);
        patch({ conversations: [created] });
        return created;
      },
    },
    artifacts: { ...sdk.artifacts, upload },
    chat: { ...sdk.chat, send },
  }} />);

  const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
  await user.upload(fileInput, new File(["plan"], "spec.txt", { type: "text/plain" }));
  expect(upload).not.toHaveBeenCalled();
  expect(screen.getByText("待上传")).toBeVisible();

  await user.type(screen.getByRole("textbox", { name: "消息" }), "结合附件给出方案");
  await user.click(screen.getByRole("button", { name: "发送" }));

  expect(events).toEqual([
    "create",
    "upload:conv-created:spec.txt",
    "send:conv-created:结合附件给出方案:art_up1",
  ]);
  expect(screen.queryByRole("list", { name: "已添加附件" })).toBeNull();
});

test("拦截超出 maxArtifactBytes、HTTP 413 与超过 16 个文件的限制", async () => {
  const user = userEvent.setup();
  let next = 0;
  const upload = vi.fn<FaceWebSDK["artifacts"]["upload"]>(async (conversationId, file) => {
    const name = file instanceof Blob ? file.name : file.filename;
    if (name === "quota.bin") throw new TransportError("artifact_too_large", 413);
    return uploadedRef(++next, conversationId, name, 2);
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "sent", status: "succeeded" }));
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: capabilitiesWithArtifacts(undefined, 8),
    timelines: { [phaseConversation.conversation_id]: emptyTimeline },
    drafts: { [phaseConversation.conversation_id]: { text: "测试限制" } },
  });

  const { container } = render(<App sdk={{
    ...sdk,
    artifacts: { ...sdk.artifacts, upload },
    chat: { ...sdk.chat, send },
  }} />);

  const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;

  // Client-side maxArtifactBytes check prevents upload and disables Send until removed.
  await user.upload(fileInput, new File(["0123456789"], "huge.bin"));
  expect(upload).not.toHaveBeenCalled();
  expect(screen.getByText("超过大小限制")).toBeVisible();
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "移除附件 huge.bin" }));
  expect(screen.getByRole("button", { name: "发送" })).toBeEnabled();

  // Server HTTP 413 surfaces error on the chip and keeps Send disabled until removed.
  await user.upload(fileInput, new File(["ok"], "quota.bin"));
  expect(await screen.findByText("超过大小限制")).toBeVisible();
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "移除附件 quota.bin" }));

  // 16-file cap ignores overflow and warns clearly.
  const batch = Array.from({ length: 18 }, (_, index) => new File(["ok"], `item-${index + 1}.txt`));
  await user.upload(fileInput, batch);
  const list = screen.getByRole("list", { name: "已添加附件" });
  expect(within(list).getAllByRole("listitem")).toHaveLength(16);
  expect(screen.getByText(/单次最多附加 16 个文件/)).toBeVisible();
  expect(screen.getByRole("button", { name: "添加附件" })).toBeDisabled();
});

test("输入栏显示位图本地缩略图与差异化文档类型徽章，支持点击打开预览并在移除/发送/卸载时释放 ObjectURL", async () => {
  const user = userEvent.setup();
  let urlSeq = 0;
  const createObjectURL = vi.fn<(blob: Blob) => string>(() => `blob:local-${++urlSeq}`);
  const revokeObjectURL = vi.fn<(url: string) => void>();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = createObjectURL;
    static revokeObjectURL = revokeObjectURL;
  });

  try {
    let uploadIndex = 0;
    const upload = vi.fn<FaceWebSDK["artifacts"]["upload"]>(async (conversationId, file) => {
      const blob = file instanceof Blob ? file : file.blob;
      const name = file instanceof Blob ? file.name : file.filename;
      const mediaType = blob.type || "application/octet-stream";
      const previewable = ["image/png", "image/jpeg", "image/webp", "image/gif"].includes(mediaType);
      return {
        ...uploadedRef(++uploadIndex, conversationId, name, blob.size),
        media_type: mediaType,
        previewable,
      };
    });
    const fetchBlob = vi.fn<FaceWebSDK["artifacts"]["fetchBlob"]>(async () => ({
      blob: new Blob(["print('ok')\n"], { type: "application/octet-stream" }),
      filename: "analyze.py",
      mediaType: "text/x-python",
      sha256: "cd".repeat(32),
    }));
    const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "sent", status: "succeeded" }));
    const { sdk } = sdkFixture({
      ...phaseOnline,
      capabilities: capabilitiesWithArtifacts(undefined, 4096),
      timelines: { [phaseConversation.conversation_id]: emptyTimeline },
      drafts: { [phaseConversation.conversation_id]: { text: "检查图片与脚本" } },
    });

    const { container, unmount } = render(<App sdk={{
      ...sdk,
      artifacts: { ...sdk.artifacts, upload, fetchBlob },
      chat: { ...sdk.chat, send },
    }} />);

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
    await user.upload(fileInput, [
      new File([Uint8Array.of(1, 2, 3)], "chart.png", { type: "image/png" }),
      new File(["print('ok')\n"], "analyze.py", { type: "text/x-python" }),
      new File(["a,b\n1,2\n"], "metrics.csv", { type: "text/csv" }),
      new File(["<svg/>"], "danger.svg", { type: "image/svg+xml" }),
    ]);

    const list = screen.getByRole("list", { name: "已添加附件" });
    // Safe bitmap gets a local ObjectURL thumbnail; SVG does NOT get an inline <img> thumbnail.
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    const pngImg = within(list).getByRole("img", { name: "chart.png" });
    expect(pngImg).toHaveAttribute("src", "blob:local-1");
    expect(within(list).queryByRole("img", { name: "danger.svg" })).toBeNull();

    // Distinct semantic file-type categories & badges.
    expect(pngImg.closest("li")).toHaveAttribute("data-file-category", "bitmap");
    expect(within(list).getByText("PNG")).toBeVisible();
    expect(within(list).getByText("analyze.py").closest("li")).toHaveAttribute("data-file-category", "code");
    expect(within(list).getByText("PY")).toBeVisible();
    expect(within(list).getByText("metrics.csv").closest("li")).toHaveAttribute("data-file-category", "spreadsheet");
    expect(within(list).getByText("CSV")).toBeVisible();
    expect(within(list).getByText("danger.svg").closest("li")).toHaveAttribute("data-file-category", "svg");
    expect(within(list).getByText("SVG")).toBeVisible();

    // Wait for upload to complete, then click ready chip to open ArtifactPreviewPanel.
    const previewChip = await within(list).findByRole("button", { name: "预览附件 analyze.py" });
    await user.click(previewChip);
    expect(await screen.findByLabelText("文件预览")).toBeVisible();
    await user.keyboard("{Escape}");

    // 1. Removing chart.png immediately revokes blob:local-1.
    await user.click(screen.getByRole("button", { name: "移除附件 chart.png" }));
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:local-1");

    // 2. Attach photo.jpg -> send -> revokes blob:local-2 on accepted send.
    await user.upload(fileInput, new File([Uint8Array.of(9, 8)], "photo.jpg", { type: "image/jpeg" }));
    await within(list).findByRole("button", { name: "预览附件 photo.jpg" });
    expect(createObjectURL).toHaveBeenCalledTimes(2);
    await user.click(screen.getByRole("button", { name: "发送" }));
    expect(revokeObjectURL).toHaveBeenCalledWith("blob:local-2");

    // 3. Attach unmount.webp -> unmount -> revokes blob:local-3.
    await user.upload(fileInput, new File([Uint8Array.of(7, 7)], "unmount.webp", { type: "image/webp" }));
    expect(createObjectURL).toHaveBeenCalledTimes(3);
    unmount();
    expect(revokeObjectURL).toHaveBeenCalledWith("blob:local-3");
  } finally {
    vi.unstubAllGlobals();
  }
});

test("附件上传期间在芯片内实时显示细进度条与百分比，就绪或取消后清除", async () => {
  const user = userEvent.setup();
  const gate = deferred<ArtifactRef>();
  let emitProgress: ((progress: { loaded: number; total?: number; percent?: number }) => void) | undefined;
  let capturedSignal: AbortSignal | undefined;
  const upload = vi.fn<FaceWebSDK["artifacts"]["upload"]>((_conversationId, _file, signalOrOptions) => {
    if (signalOrOptions && !("aborted" in signalOrOptions)) {
      capturedSignal = signalOrOptions.signal;
      emitProgress = signalOrOptions.onProgress;
    }
    return gate.promise;
  });

  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: capabilitiesWithArtifacts(undefined, 10_000),
    timelines: { [phaseConversation.conversation_id]: emptyTimeline },
    drafts: { [phaseConversation.conversation_id]: { text: "上传进度测试" } },
  });

  const { container } = render(<App sdk={{
    ...sdk,
    artifacts: { ...sdk.artifacts, upload },
  }} />);

  const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
  const payload = new Uint8Array(1000);
  await user.upload(fileInput, new File([payload], "bundle.tar.gz", { type: "application/gzip" }));

  const list = screen.getByRole("list", { name: "已添加附件" });
  expect(within(list).getByText("上传中…")).toBeVisible();
  const bar = within(list).getByRole("progressbar", { name: "上传进度 bundle.tar.gz" });
  expect(bar).toHaveAttribute("aria-valuenow", "0");
  expect(bar.firstElementChild).toHaveClass("h-1.5", "rounded-full", "bg-hp-accent");
  expect(within(list).getByText("0%")).toBeVisible();

  act(() => emitProgress?.({ loaded: 450, total: 1000, percent: 45 }));
  expect(bar).toHaveAttribute("aria-valuenow", "45");
  expect(within(list).getByText("45%")).toBeVisible();
  expect(capturedSignal?.aborted).toBe(false);

  await act(async () => gate.resolve(uploadedRef(1, phaseConversation.conversation_id, "bundle.tar.gz", 1000)));
  expect(within(list).queryByRole("progressbar", { name: "上传进度 bundle.tar.gz" })).toBeNull();
  expect(within(list).queryByText("45%")).toBeNull();
  expect(within(list).queryByText("上传中…")).toBeNull();
});
