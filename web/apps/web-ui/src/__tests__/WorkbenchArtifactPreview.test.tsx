import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, type ArtifactRef, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { access, emptyTimeline, phaseNow, phaseOnline, sdkFixture } from "./fixture";

const png: ArtifactRef = {
  artifact_id: "art_chart", conversation_id: "conv-1", direction: "hand_to_face",
  filename: "chart.png", media_type: "image/png", size_bytes: 8, sha256: "ab".repeat(32), previewable: true,
  created_at: phaseNow, expires_at: "2099-12-09T00:00:00Z",
};

function setup(width: number) {
  const originalWidth = window.innerWidth;
  window.innerWidth = width;
  const fixture = sdkFixture({ ...phaseOnline,
    capabilities: access(["face:chat", "face:sessions:read", "face:approve", "face:runs:read"], [FaceFeature.Artifacts]),
    timelines: { "conv-1": emptyTimeline },
    artifacts: { [png.artifact_id]: { conversationId: "conv-1", artifact: png, status: "ready", announced: true } },
  });
  const fetchBlob = vi.fn<FaceWebSDK["artifacts"]["fetchBlob"]>().mockResolvedValue({
    blob: new Blob([new Uint8Array(png.size_bytes)], { type: png.media_type }),
    filename: png.filename, mediaType: png.media_type, sha256: png.sha256,
  });
  const sdk = { ...fixture.sdk, artifacts: { ...fixture.sdk.artifacts, fetchBlob } };
  const create = vi.fn().mockReturnValue("blob:thumbnail").mockReturnValueOnce("blob:thumbnail").mockReturnValueOnce("blob:panel");
  const revoke = vi.fn();
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = create;
    static revokeObjectURL = revoke;
  });
  const view = render(<App sdk={sdk} />);
  return { ...fixture, fetchBlob, revoke, dispose: () => {
    view.unmount();
    window.innerWidth = originalWidth;
    vi.unstubAllGlobals();
  } };
}

test("宽屏缩略图打开停靠预览，关闭后恢复活动和原分类", async () => {
  const { fetchBlob, revoke, dispose } = setup(1280);
  try {
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "活动" }));
    await user.click(screen.getByRole("tab", { name: "执行" }));
    await user.click(await screen.findByRole("button", { name: /预览 chart\.png/ }));
    const dock = within(screen.getByRole("complementary", { name: "文件预览" }));
    expect(await dock.findByRole("img", { name: png.filename })).toHaveAttribute("src", "blob:panel");
    expect(screen.getByRole("textbox", { name: "消息" })).toBeVisible();
    expect(screen.queryByRole("tab", { name: "执行" })).toBeNull();
    await user.click(dock.getByRole("button", { name: "返回活动" }));
    expect(screen.queryByRole("complementary", { name: "文件预览" })).toBeNull();
    expect(screen.getByRole("tab", { name: "执行", selected: true })).toBeVisible();
    expect((fetchBlob.mock.calls[1]?.[1] as AbortSignal | undefined)?.aborted).toBe(true);
    expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:panel");
  } finally {
    dispose();
  }
});

test.each(["conversation", "logout"])("%s 清除预览，终止请求并释放 ObjectURL", async change => {
  const { patch, fetchBlob, revoke, dispose } = setup(1280);
  try {
    await screen.findByRole("button", { name: /预览 chart\.png/ });
    await userEvent.click(screen.getByRole("button", { name: "预览" }));
    const dock = within(screen.getByRole("complementary", { name: "文件预览" }));
    expect(await dock.findByRole("img", { name: png.filename })).toHaveAttribute("src", "blob:panel");
    act(() => {
      if (change === "conversation") patch({ selection: { id: "conv-2", isDraftNew: false } });
      else patch({ authenticated: false });
    });
    expect(screen.queryByRole("complementary", { name: "文件预览" })).toBeNull();
    expect((fetchBlob.mock.calls[1]?.[1] as AbortSignal | undefined)?.aborted).toBe(true);
    expect(revoke.mock.calls.map(([url]) => url).sort()).toEqual(["blob:panel", "blob:thumbnail"]);
    act(() => patch({ selection: phaseOnline.selection, authenticated: true }));
    expect(screen.queryByRole("complementary", { name: "文件预览" })).toBeNull();
  } finally {
    dispose();
  }
});
