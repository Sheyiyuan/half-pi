import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceCommandError, FaceFeature, type ArtifactRef, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { HandPickerSheet } from "../features/activity/HandPickerSheet";
import { resolveActiveWorkspace } from "../features/activity/workspaceModel";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, emptyTimeline, modelCatalog, phaseConversation, phaseNow, phaseOnline, projectFixture, sdkFixture } from "./fixture";

const sandboxHands = {
  "host-sandbox-hand": {
    hand_id: "host-sandbox-hand",
    connected: true,
    hostname: "host-box",
    os: "linux",
    arch: "amd64",
    sandbox: { mode: "workspace-write" as const, backend: "bwrap" as const, allow_network: true, available: true },
  },
  "docker-hand": {
    hand_id: "docker-hand",
    connected: true,
    hostname: "docker-box",
    os: "linux",
    arch: "arm64",
    work_dir: "/workspace/docker",
    sandbox: { mode: "danger-full-access" as const, backend: "none" as const, allow_network: true, available: false },
  },
  "offline-hand": {
    hand_id: "offline-hand",
    connected: false,
    hostname: "old-box",
    os: "linux",
    arch: "amd64",
    work_dir: "/workspace/offline",
  },
};

test("resolveActiveWorkspace 支持新对话草稿的 draftHandId，展示在线状态、目录或沙箱提示及项目优先级", () => {
  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    selection: { id: "draft-new", isDraftNew: true },
    conversations: [phaseConversation],
    capabilities: access(
      ["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"],
      [FaceFeature.Projects, FaceFeature.HandSelection],
    ),
    projects: [projectFixture],
    hands: sandboxHands,
  });

  // 未选任何草稿工作区时返回 none
  expect(resolveActiveWorkspace(sdk.getState())).toMatchObject({
    kind: "none",
    online: false,
    primaryLabel: "未选工作区",
    statusLabel: "未选择",
  });

  // 选中无 work_dir 的在线沙箱设备时，secondaryHint 回退展示沙箱提示
  expect(resolveActiveWorkspace(sdk.getState(), { draftHandId: "host-sandbox-hand" })).toMatchObject({
    kind: "hand",
    handId: "host-sandbox-hand",
    online: true,
    primaryLabel: "host-sandbox-hand",
    secondaryHint: "沙箱: workspace-write",
    statusLabel: "在线",
    tooltip: "切换工作区 · host-sandbox-hand · 沙箱: workspace-write · 在线",
  });

  // 选中带 work_dir 的在线设备时展示紧凑目录及完整 tooltip
  expect(resolveActiveWorkspace(sdk.getState(), { draftHandId: "docker-hand" })).toMatchObject({
    kind: "hand",
    handId: "docker-hand",
    workDir: "/workspace/docker",
    compactDir: "/workspace/docker",
    online: true,
    primaryLabel: "docker-hand",
    secondaryHint: "/workspace/docker",
    statusLabel: "在线",
  });

  // 设备离线时保留草稿 Hand 标签并标记离线
  expect(resolveActiveWorkspace(sdk.getState(), { draftHandId: "offline-hand" })).toMatchObject({
    kind: "hand",
    handId: "offline-hand",
    online: false,
    statusLabel: "离线",
  });

  // 若同时传入有效 draftProjectId，优先解析为项目工作区
  expect(resolveActiveWorkspace(sdk.getState(), {
    draftProjectId: projectFixture.id,
    draftHandId: "docker-hand",
  })).toMatchObject({
    kind: "project",
    projectId: projectFixture.id,
  });

  // 非草稿会话忽略 draftHandId，以会话真实 active_hand 为准
  patch({
    selection: { id: phaseConversation.conversation_id, isDraftNew: false },
    hands: {
      ...sandboxHands,
      "hand-a": { hand_id: "hand-a", connected: true, hostname: "A", os: "linux", arch: "amd64", work_dir: "/work/a" },
    },
  });
  expect(resolveActiveWorkspace(sdk.getState(), { draftHandId: "docker-hand" })).toMatchObject({
    kind: "hand",
    handId: "hand-a",
  });

  // 缺少 face:hands:read 权限时不暴露 draftHandId
  patch({
    selection: { id: "draft-new", isDraftNew: true },
    capabilities: access(["face:sessions:read", "face:sessions:write", "face:chat"], [FaceFeature.HandSelection]),
  });
  expect(resolveActiveWorkspace(sdk.getState(), { draftHandId: "docker-hand" }).kind).toBe("none");
});

test("HandPickerSheet 在 isDraftNew 时仅允许点击在线设备默认工作区，并受写会话权限与 HandSelection 特性门控", async () => {
  const user = userEvent.setup();
  const onClose = vi.fn();
  const onSelectDraftHand = vi.fn();
  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    selection: { id: "draft-new", isDraftNew: true },
    conversations: [],
    capabilities: access(
      ["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"],
      [FaceFeature.HandSelection],
    ),
    hands: sandboxHands,
  });

  const anchor = document.createElement("button");
  document.body.appendChild(anchor);
  try {
    const { rerender } = render(
      <SDKProvider sdk={sdk}>
        <HandPickerSheet
          mobile={false}
          anchor={anchor}
          onClose={onClose}
          onSelectDraftHand={onSelectDraftHand}
        />
      </SDKProvider>,
    );

    const picker = screen.getByRole("dialog", { name: "切换工作区" });
    const handList = within(picker).getByRole("list", { name: "设备默认工作区" });

    // 在线设备渲染为可交互 <button>，离线设备渲染为非按钮
    const hostBtn = within(handList).getByRole("button", { name: "切换到 host-sandbox-hand" });
    const dockerBtn = within(handList).getByRole("button", { name: "切换到 docker-hand" });
    expect(hostBtn.tagName).toBe("BUTTON");
    expect(dockerBtn.tagName).toBe("BUTTON");
    expect(within(handList).queryByRole("button", { name: "切换到 offline-hand" })).toBeNull();

    await user.click(hostBtn);
    expect(onSelectDraftHand).toHaveBeenCalledExactlyOnceWith("host-sandbox-hand");
    expect(onClose).toHaveBeenCalled();
    expect(anchor).toHaveFocus();

    // 传入已选中的 draftHandId 后，该项标记为当前工作区且不再渲染为切换按钮，另一在线设备仍可切换
    rerender(
      <SDKProvider sdk={sdk}>
        <HandPickerSheet
          mobile={false}
          anchor={anchor}
          onClose={onClose}
          draftHandId="host-sandbox-hand"
          onSelectDraftHand={onSelectDraftHand}
        />
      </SDKProvider>,
    );
    expect(within(picker).getByText("host-sandbox-hand · 沙箱: workspace-write")).toBeVisible();
    expect(within(handList).queryByRole("button", { name: "切换到 host-sandbox-hand" })).toBeNull();
    expect(within(handList).getByRole("button", { name: "切换到 docker-hand" })).toBeEnabled();

    // 未协商 FaceFeature.HandSelection 或缺少 face:sessions:write 时禁用草稿设备点击
    act(() => patch({
      capabilities: access(["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"], []),
    }));
    expect(within(handList).queryByRole("button", { name: "切换到 docker-hand" })).toBeNull();

    act(() => patch({
      capabilities: access(["face:hands:read", "face:sessions:read", "face:chat"], [FaceFeature.HandSelection]),
    }));
    expect(within(handList).queryByRole("button", { name: "切换到 docker-hand" })).toBeNull();
  } finally {
    anchor.remove();
  }
});

test("新对话草稿支持设备默认工作区与项目工作区互斥切换、新草稿重置，并在首条消息发送前先绑定所选 Hand", async () => {
  const user = userEvent.setup();
  const events: string[] = [];

  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    selection: { id: "draft-1", isDraftNew: true },
    conversations: [],
    drafts: { "draft-1": { text: "" } },
    capabilities: access(
      ["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"],
      [FaceFeature.Projects, FaceFeature.HandSelection],
    ),
    projects: [
      {
        ...projectFixture,
        workspaces: [{ hand_id: "host-sandbox-hand", work_dir: "/work/release", label: "主目录" }],
        default_hand_id: "host-sandbox-hand",
      },
    ],
    hands: sandboxHands,
  });

  const create = vi.fn<FaceWebSDK["conversations"]["create"]>(async options => {
    events.push(`create:${options?.activeHandId ?? ""}`);
    const created = {
      conversation_id: "conv-created-1",
      name: "新对话",
      mode: "normal" as const,
      message_count: 0,
      updated_at: phaseNow,
      active_hand: options?.activeHandId,
    };
    patch({ conversations: [created] });
    return created;
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async (text, options) => {
    const target = options?.conversationId ?? sdk.getState().selection.id;
    events.push(`chat.send:${target}:${text ?? sdk.getState().drafts[target]?.text}`);
    return { request_id: "req-1", status: "succeeded" };
  });

  render(<App sdk={{
    ...sdk,
    conversations: { ...sdk.conversations, create },
    chat: { ...sdk.chat, send },
  }} />);

  const pill = () => screen.getByRole("button", { name: "切换工作区" });
  expect(pill()).toHaveTextContent("未选工作区");

  // 1. 选择在线沙箱设备默认工作区 -> 顶栏显示设备名、沙箱提示与在线绿点，弹层自动关闭
  await user.click(pill());
  await user.click(within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("button", { name: "切换到 host-sandbox-hand" }));
  expect(screen.queryByRole("dialog", { name: "切换工作区" })).toBeNull();
  expect(pill()).toHaveTextContent("host-sandbox-hand");
  expect(pill()).toHaveTextContent("沙箱: workspace-write");
  expect(pill().querySelector(".bg-hp-success")).not.toBeNull();

  // 2. 切换到项目工作区 -> 清除 draftHand，展示项目工作区
  await user.click(pill());
  await user.click(within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("button", { name: "切换到项目工作区 发布项目" }));
  expect(pill()).toHaveTextContent("发布项目");
  expect(pill()).toHaveTextContent("/work/release");

  // 3. 再切换回设备默认工作区 docker-hand -> 清除 draftProject，展示 docker-hand
  await user.click(pill());
  await user.click(within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("button", { name: "切换到 docker-hand" }));
  expect(pill()).toHaveTextContent("docker-hand");
  expect(pill()).toHaveTextContent("/workspace/docker");

  // 4. 点击侧栏“新对话”创建另一个草稿 -> 重置回未选工作区
  await user.click(screen.getByRole("button", { name: "新对话" }));
  expect(pill()).toHaveTextContent("未选工作区");

  // 5. 创建会话时同时绑定选定的设备。
  await user.click(pill());
  await user.click(within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("button", { name: "切换到 host-sandbox-hand" }));
  await user.type(screen.getByRole("textbox", { name: "消息" }), "在沙箱设备执行检查");
  await user.click(screen.getByRole("button", { name: "发送" }));

  expect(events).toEqual([
    "create:host-sandbox-hand",
    "chat.send:conv-created-1:在沙箱设备执行检查",
  ]);
  expect(sdk.hands.select).not.toHaveBeenCalled();
  expect(pill()).toHaveTextContent("host-sandbox-hand");
});

test("首条消息的附件上传期间切换会话，上传与发送仍使用已绑定 Hand 的新会话", async () => {
  const user = userEvent.setup();
  const events: string[] = [];

  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    selection: { id: "draft-with-files", isDraftNew: true },
    conversations: [phaseConversation],
    drafts: { "draft-with-files": { text: "" } },
    modelCatalog,
    capabilities: {
      ...access(
        ["face:hands:read", "face:sessions:read", "face:sessions:write", "face:chat"],
        [FaceFeature.HandSelection, FaceFeature.Models, FaceFeature.Artifacts],
      ),
      limits: {
        ...access().limits,
        max_artifact_bytes: 4096,
      },
    },
    hands: sandboxHands,
  });

  const create = vi.fn<FaceWebSDK["conversations"]["create"]>(async options => {
    events.push(`create:${options?.activeHandId}`);
    const created = {
      conversation_id: "conv-with-files",
      name: "新对话",
      mode: "normal" as const,
      message_count: 0,
      updated_at: phaseNow,
      active_hand: options?.activeHandId,
    };
    patch({ conversations: [phaseConversation, created] });
    return created;
  });
  const uploading = deferred<void>();
  const upload = vi.fn<FaceWebSDK["artifacts"]["upload"]>(async (conversationId, file): Promise<ArtifactRef> => {
    const name = file instanceof Blob ? file.name : file.filename;
    events.push(`upload:${conversationId}:${name}`);
    await uploading.promise;
    return {
      artifact_id: "art_draft_1",
      conversation_id: conversationId,
      direction: "face_to_hand",
      filename: name,
      media_type: "text/plain",
      size_bytes: 5,
      sha256: "ab".repeat(32),
      previewable: false,
      created_at: phaseNow,
      expires_at: "2099-12-09T10:19:00Z",
    };
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async (text, options) => {
    const target = options?.conversationId ?? sdk.getState().selection.id;
    events.push(`chat.send:${target}:${text ?? sdk.getState().drafts[target]?.text}`);
    return { request_id: "req-2", status: "succeeded" };
  });

  const { container } = render(<App sdk={{
    ...sdk,
    conversations: { ...sdk.conversations, create },
    artifacts: { ...sdk.artifacts, upload },
    chat: { ...sdk.chat, send },
  }} />);

  // 1. 选择 docker-hand 默认工作区
  await user.click(screen.getByRole("button", { name: "切换工作区" }));
  await user.click(within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("button", { name: "切换到 docker-hand" }));

  // 2. 调整草稿思考强度设置
  await user.click(screen.getByRole("combobox", { name: "思考强度" }));
  await user.click(screen.getByRole("option", { name: "最高" }));

  // 3. 添加草稿附件并输入消息发送
  const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
  await user.upload(fileInput, new File(["hello"], "deploy.txt", { type: "text/plain" }));
  expect(screen.getByText("待上传")).toBeVisible();

  await user.type(screen.getByRole("textbox", { name: "消息" }), "按附件部署到容器设备");
  await user.click(screen.getByRole("button", { name: "发送" }));
  expect(upload).toHaveBeenCalledTimes(1);
  await act(() => sdk.conversations.select(phaseConversation.conversation_id));
  await act(async () => { uploading.resolve(); });

  expect(events).toEqual([
    "create:docker-hand",
    "upload:conv-with-files:deploy.txt",
    "chat.send:conv-with-files:按附件部署到容器设备",
  ]);
  expect(send).toHaveBeenCalledExactlyOnceWith(undefined, {
    conversationId: "conv-with-files",
    settings: { model_id: "", reasoning_effort: "max", context_window: 0 },
    artifactIds: ["art_draft_1"],
  });
  expect(sdk.getState().selection.id).toBe(phaseConversation.conversation_id);
  expect(screen.queryByRole("list", { name: "已添加附件" })).toBeNull();
});

test.each(["switch", "offline"] as const)("pending Hand-bound creation handles %s", async scenario => {
  const user = userEvent.setup();
  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    selection: { id: "draft-pending", isDraftNew: true },
    conversations: [phaseConversation],
    capabilities: access(["face:chat", "face:sessions:read", "face:sessions:write", "face:hands:read"], [FaceFeature.HandSelection]),
    hands: sandboxHands,
  });
  const pending = deferred<void>();
  const create = vi.fn<FaceWebSDK["conversations"]["create"]>(async options => {
    await pending.promise;
    if (scenario === "offline") throw new FaceCommandError("hand_offline");
    return { ...phaseConversation, conversation_id: "created", active_hand: options?.activeHandId };
  });
  const send = vi.fn<FaceWebSDK["chat"]["send"]>(async () => ({ request_id: "req", status: "succeeded" }));
  render(<App sdk={{ ...sdk, conversations: { ...sdk.conversations, create }, chat: { ...sdk.chat, send } }} />);
  const workspace = screen.getByRole("button", { name: "切换工作区" });
  await user.click(workspace);
  await user.click(within(screen.getByRole("dialog", { name: "切换工作区" })).getByRole("button", { name: "切换到 docker-hand" }));
  await user.type(screen.getByRole("textbox", { name: "消息" }), "keep this Draft");
  if (scenario === "offline") {
    act(() => patch({ hands: { ...sandboxHands, "docker-hand": { ...sandboxHands["docker-hand"], connected: false } } }));
  }
  await user.click(screen.getByRole("button", { name: "发送" }));
  expect(create).toHaveBeenCalledExactlyOnceWith({ activeHandId: "docker-hand" });
  expect(send).not.toHaveBeenCalled();
  if (scenario === "switch") {
    const otherId = phaseConversation.conversation_id;
    const otherText = "Another active conversation's draft";
    await act(async () => {
      await sdk.conversations.select(otherId);
      sdk.chat.updateDraft(otherText, otherId);
      patch({ timelines: { [otherId]: { ...emptyTimeline, stream: {
        requestId: "other-req", request: { request_id: "other-req", conversation_id: otherId, content: otherText },
        phase: "streaming", httpAccepted: true, cancelling: false, responses: [], lastSeq: 0, gap: false,
      } } } });
    });
    expect(sdk.getState().drafts[otherId]?.text).toBe(otherText);
  }
  await act(async () => { pending.resolve(); });
  if (scenario === "offline") {
    expect(sdk.getState().selection).toEqual({ id: "draft-pending", isDraftNew: true });
    expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("keep this Draft");
    expect(workspace).toHaveTextContent("docker-hand");
    expect(send).not.toHaveBeenCalled();
  } else {
    expect(sdk.getState().selection.id).toBe(phaseConversation.conversation_id);
    expect(send).toHaveBeenCalledExactlyOnceWith(undefined, { conversationId: "created" });
  }
});
