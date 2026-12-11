import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, TransportError, type ArtifactRef, type FaceScope, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { afterEach, expect, test, vi } from "vitest";
import { App } from "../App";
import { ArtifactPreviewContext } from "../components/agent/ArtifactPreviewContext";
import { ActivityPanel } from "../features/activity/ActivityPanel";
import { ArtifactsPanelView } from "../features/activity/ArtifactsPanelView";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, emptyTimeline, phaseConversation, phaseNow, phaseOnline, sdkFixture } from "./fixture";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const fromHandOlder: ArtifactRef = {
  artifact_id: "art_hand_csv",
  conversation_id: "conv-1",
  direction: "hand_to_face",
  filename: "metrics.csv",
  title: "压测指标表",
  hand_id: "hand-docker",
  media_type: "text/csv",
  size_bytes: 2048,
  sha256: "11".repeat(32),
  previewable: false,
  created_at: "2026-12-10T08:00:00Z",
  expires_at: "2099-12-17T08:00:00Z",
};

const fromFaceNewer: ArtifactRef = {
  artifact_id: "art_face_png",
  conversation_id: "conv-1",
  direction: "face_to_hand",
  filename: "architecture.png",
  media_type: "image/png",
  size_bytes: 4096,
  sha256: "22".repeat(32),
  previewable: true,
  created_at: "2026-12-10T09:30:00Z",
  expires_at: "2099-12-17T09:30:00Z",
};

const expiredDeliverable: ArtifactRef = {
  artifact_id: "art_expired_zip",
  conversation_id: "conv-1",
  direction: "hand_to_face",
  filename: "legacy-build.zip",
  title: "旧版归档",
  hand_id: "hand-a",
  media_type: "application/zip",
  size_bytes: 8192,
  sha256: "33".repeat(32),
  previewable: false,
  created_at: "2026-12-01T08:00:00Z",
  expires_at: "2026-12-02T08:00:00Z",
};

function setupPanel(options: {
  scopes?: FaceScope[];
  features?: string[];
  listItems?: ArtifactRef[];
  nextCursor?: string;
} = {}) {
  const scopes = options.scopes ?? ["face:chat", "face:sessions:read", "face:sessions:write", "face:approve"];
  const features = options.features ?? [FaceFeature.Artifacts];
  const fixture = sdkFixture({
    ...phaseOnline,
    capabilities: access(scopes, features),
    timelines: { "conv-1": emptyTimeline },
  });
  const list = vi.fn<FaceWebSDK["artifacts"]["list"]>().mockResolvedValue({
    artifacts: options.listItems ?? [],
    ...(options.nextCursor ? { next_cursor: options.nextCursor } : {}),
  });
  const download = vi.fn<FaceWebSDK["artifacts"]["download"]>().mockResolvedValue(undefined);
  const del = vi.fn<FaceWebSDK["artifacts"]["delete"]>(async artifactId => ({
    artifact_id: artifactId,
    status: "deleted",
  }));
  const fetchBlob = vi.fn<FaceWebSDK["artifacts"]["fetchBlob"]>().mockResolvedValue({
    blob: new Blob([new Uint8Array(8)], { type: "image/png" }),
    filename: fromFaceNewer.filename,
    mediaType: "image/png",
    sha256: fromFaceNewer.sha256,
  });
  const sdk: FaceWebSDK = {
    ...fixture.sdk,
    artifacts: { ...fixture.sdk.artifacts, list, download, delete: del, fetchBlob },
  };
  return { ...fixture, sdk, list, download, del, fetchBlob };
}

test("ActivityPanel 仅在具备 face:sessions:read 与 artifacts.v1 时展示「文件」标签页", () => {
  const withoutFeature = setupPanel({ features: [] });
  const { unmount: unmount1 } = render(
    <SDKProvider sdk={withoutFeature.sdk}>
      <ActivityPanel conversationId="conv-1" onClose={vi.fn()} />
    </SDKProvider>,
  );
  expect(screen.queryByRole("tab", { name: "文件" })).toBeNull();
  unmount1();

  const withoutReadScope = setupPanel({ scopes: ["face:approve"], features: [FaceFeature.Artifacts] });
  const { unmount: unmount2 } = render(
    <SDKProvider sdk={withoutReadScope.sdk}>
      <ActivityPanel conversationId="conv-1" onClose={vi.fn()} />
    </SDKProvider>,
  );
  expect(screen.queryByRole("tab", { name: "文件" })).toBeNull();
  unmount2();

  const readOnlyObserver = setupPanel({ scopes: ["face:sessions:read"], features: [FaceFeature.Artifacts] });
  render(
    <SDKProvider sdk={readOnlyObserver.sdk}>
      <ActivityPanel conversationId="conv-1" onClose={vi.fn()} />
    </SDKProvider>,
  );
  expect(screen.getByRole("tab", { name: "文件", selected: true })).toBeVisible();
  expect(readOnlyObserver.list).toHaveBeenCalledExactlyOnceWith("conv-1");
});

test("ArtifactsPanelView 展示未选对话与空产物列表提示", async () => {
  const user = userEvent.setup();
  const { sdk, list } = setupPanel({ listItems: [] });
  const { rerender } = render(
    <SDKProvider sdk={sdk}>
      <ActivityPanel conversationId={undefined} onClose={vi.fn()} />
    </SDKProvider>,
  );

  await user.click(screen.getByRole("tab", { name: "文件" }));
  expect(screen.getByText("选择对话后查看本会话文件")).toBeVisible();
  expect(list).not.toHaveBeenCalled();

  rerender(
    <SDKProvider sdk={sdk}>
      <ActivityPanel conversationId="conv-1" onClose={vi.fn()} />
    </SDKProvider>,
  );
  expect(await screen.findByText("当前对话暂无文件产物")).toBeVisible();
  expect(list).toHaveBeenCalledExactlyOnceWith("conv-1");
});

test("自动拉取会话文件并实时合并 artifact.ready 事件，按最新优先排序，支持来源筛选与过期弱化态", async () => {
  const user = userEvent.setup();
  const { sdk, patch, list } = setupPanel({
    listItems: [expiredDeliverable, fromHandOlder, fromFaceNewer],
  });
  const openPreview = vi.fn<(artifact: ArtifactRef) => void>();

  render(
    <SDKProvider sdk={sdk}>
      <ArtifactPreviewContext.Provider value={openPreview}>
        <ArtifactsPanelView conversationId="conv-1" />
      </ArtifactPreviewContext.Provider>
    </SDKProvider>,
  );

  const fileList = await screen.findByRole("list", { name: "本会话文件列表" });
  expect(list).toHaveBeenCalledExactlyOnceWith("conv-1");

  // Sorted newest first: architecture.png (09:30) -> metrics.csv (08:00) -> legacy-build.zip (12-01).
  const initialRows = within(fileList).getAllByRole("listitem");
  expect(initialRows.map(row => row.querySelector("p")?.textContent)).toEqual([
    "architecture.png",
    "metrics.csv",
    "legacy-build.zip",
  ]);

  // Verify semantic category, metadata, direction badge, size, Hand badge, media type, and expired state.
  expect(initialRows[0]).toHaveAttribute("data-file-category", "bitmap");
  expect(within(initialRows[0]!).getByText("我上传的")).toBeVisible();
  expect(within(initialRows[0]!).getByText("4 KiB")).toBeVisible();
  expect(within(initialRows[0]!).getByText("image/png")).toBeVisible();

  expect(initialRows[1]).toHaveAttribute("data-file-category", "spreadsheet");
  expect(within(initialRows[1]!).getByText("压测指标表")).toBeVisible();
  expect(within(initialRows[1]!).getByText("来自设备")).toBeVisible();
  expect(within(initialRows[1]!).getByText("2 KiB")).toBeVisible();
  expect(within(initialRows[1]!).getByText("hand-docker")).toBeVisible();
  expect(within(initialRows[1]!).getByText("text/csv")).toBeVisible();

  expect(initialRows[2]).toHaveAttribute("data-expired", "true");
  expect(within(initialRows[2]!).getByText("已过期")).toBeVisible();
  expect(within(initialRows[2]!).getByRole("button", { name: "下载" })).toBeDisabled();

  // Live artifact.ready event merges immediately at the top (newest created_at).
  const liveReady: ArtifactRef = {
    ...fromHandOlder,
    artifact_id: "art_live_pdf",
    filename: "summary.pdf",
    title: "实时生成报告",
    media_type: "application/pdf",
    size_bytes: 1024,
    created_at: phaseNow.replace("2026-12-08", "2026-12-11"),
  };
  act(() => patch({
    artifacts: {
      [liveReady.artifact_id]: { artifact: liveReady, conversationId: "conv-1", status: "ready", announced: true },
    },
  }));

  const updatedRows = within(fileList).getAllByRole("listitem");
  expect(updatedRows).toHaveLength(4);
  expect(updatedRows[0]).toHaveTextContent("summary.pdf");

  // Filter pills show accurate counts: 全部 4 / 来自设备 3 / 我上传的 1.
  const filterGroup = screen.getByRole("group", { name: "文件来源筛选" });
  const allPill = within(filterGroup).getByRole("button", { name: /全部/ });
  const handPill = within(filterGroup).getByRole("button", { name: /来自设备/ });
  const facePill = within(filterGroup).getByRole("button", { name: /我上传的/ });
  expect(allPill).toHaveTextContent("4");
  expect(handPill).toHaveTextContent("3");
  expect(facePill).toHaveTextContent("1");

  await user.click(facePill);
  expect(facePill).toHaveAttribute("aria-pressed", "true");
  expect(within(fileList).getAllByRole("listitem")).toHaveLength(1);
  expect(within(fileList).getByText("architecture.png")).toBeVisible();

  await user.click(handPill);
  expect(within(fileList).getAllByRole("listitem")).toHaveLength(3);
  expect(within(fileList).queryByText("architecture.png")).toBeNull();
});

test("支持预览跳转、带进度条的下载与会话写权限门控的内联删除确认", async () => {
  const user = userEvent.setup();
  const originalWidth = window.innerWidth;
  window.innerWidth = 1280;
  const createObjectURL = vi.fn().mockReturnValue("blob:panel-preview");
  const revokeObjectURL = vi.fn();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = createObjectURL;
    static revokeObjectURL = revokeObjectURL;
  });

  try {
    const downloadGate = deferred<void>();
    let emitProgress: ((p: { loaded: number; total?: number; percent?: number }) => void) | undefined;
    const { sdk, patch, download, del } = setupPanel({
      listItems: [fromFaceNewer, fromHandOlder],
    });
    download.mockImplementation((_id, options) => {
      emitProgress = options?.onProgress;
      return downloadGate.promise;
    });

    render(<App sdk={sdk} />);

    // Open ActivityPanel -> 文件 tab.
    await user.click(screen.getByRole("button", { name: "活动" }));
    await user.click(screen.getByRole("tab", { name: "文件" }));
    const fileList = await screen.findByRole("list", { name: "本会话文件列表" });

    // 1. Preview opens ArtifactPreviewPanel and "返回活动" returns straight to the 文件 tab!
    const pngRow = within(fileList).getByText("architecture.png").closest("li")!;
    await user.click(within(pngRow).getByRole("button", { name: "预览" }));
    const previewDock = within(screen.getByRole("complementary", { name: "文件预览" }));
    expect(await previewDock.findByRole("img", { name: "architecture.png" })).toHaveAttribute("src", "blob:panel-preview");
    await user.click(previewDock.getByRole("button", { name: "返回活动" }));
    expect(screen.getByRole("tab", { name: "文件", selected: true })).toBeVisible();

    // 2. Download streams inline progress bar and completes cleanly.
    const csvRow = within(screen.getByRole("list", { name: "本会话文件列表" })).getByText("metrics.csv").closest("li")!;
    await user.click(within(csvRow).getByRole("button", { name: "下载" }));
    const bar = within(csvRow).getByRole("progressbar", { name: "下载进度 metrics.csv" });
    expect(bar).toHaveAttribute("aria-valuenow", "0");
    act(() => emitProgress?.({ loaded: 1536, total: 2048, percent: 75 }));
    expect(bar).toHaveAttribute("aria-valuenow", "75");
    expect(within(csvRow).getByText("1.5 KiB / 2 KiB")).toBeVisible();
    expect(within(csvRow).getByText("75%")).toBeVisible();
    await act(async () => downloadGate.resolve());
    expect(within(csvRow).queryByRole("progressbar")).toBeNull();

    // 3. Delete requires inline confirmation and is hidden without face:sessions:write.
    await user.click(within(csvRow).getByRole("button", { name: "删除" }));
    const confirmBox = within(csvRow).getByRole("region", { name: "确认删除 metrics.csv" });
    await user.click(within(confirmBox).getByRole("button", { name: "取消" }));
    expect(del).not.toHaveBeenCalled();
    expect(within(csvRow).queryByRole("region", { name: "确认删除 metrics.csv" })).toBeNull();

    await user.click(within(csvRow).getByRole("button", { name: "删除" }));
    await user.click(within(within(csvRow).getByRole("region", { name: "确认删除 metrics.csv" })).getByRole("button", { name: "确认删除" }));
    expect(del).toHaveBeenCalledExactlyOnceWith(fromHandOlder.artifact_id);
    expect(within(screen.getByRole("list", { name: "本会话文件列表" })).queryByText("metrics.csv")).toBeNull();

    // Dropping face:sessions:write hides the 删除 button on remaining items.
    act(() => patch({
      capabilities: access(["face:sessions:read", "face:approve"], [FaceFeature.Artifacts]),
    }));
    const remainingRow = within(screen.getByRole("list", { name: "本会话文件列表" })).getByText("architecture.png").closest("li")!;
    expect(within(remainingRow).queryByRole("button", { name: "删除" })).toBeNull();

    // 410 download error marks item as 已过期.
    download.mockRejectedValueOnce(new TransportError("artifact_gone", 410));
    await user.click(within(remainingRow).getByRole("button", { name: "下载" }));
    expect(await within(remainingRow).findByText("已过期")).toBeVisible();
    expect(within(remainingRow).getByRole("button", { name: "下载" })).toBeDisabled();
  } finally {
    window.innerWidth = originalWidth;
  }
});
