import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceCommandError, FaceFeature, type FaceHandCredentialSummary, type HandSummary } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { ThemeProvider } from "../components/Theme";
import { SettingsView } from "../features/settings/SettingsView";
import { SDKProvider } from "../sdk/SDKProvider";
import { UIPrefsProvider } from "../sdk/uiPrefs";
import { access, phaseNow, phaseOnline, sdkFixture } from "./fixture";

const manageFeatures = [FaceFeature.HandsManage, FaceFeature.HandSelection, FaceFeature.Projects, FaceFeature.Models];
const manageScopes = [
  "face:chat",
  "face:sessions:read",
  "face:sessions:write",
  "face:hands:read",
  "face:hands:manage",
] as const;

const liveOnlineHand: HandSummary = {
  hand_id: "gpu-box",
  hostname: "gpu-worker-01",
  os: "linux",
  arch: "amd64",
  work_dir: "/srv/gpu-workspace",
  connected: true,
  sandbox: { mode: "workspace-write", backend: "bwrap", allow_network: true, available: true },
};

function renderHandsSettings(initial: Parameters<typeof sdkFixture>[0] = {}) {
  const fixture = sdkFixture({
    ...phaseOnline,
    capabilities: access([...manageScopes], manageFeatures),
    hands: { "gpu-box": liveOnlineHand },
    ...initial,
  });
  const onClose = vi.fn();
  render(
    <ThemeProvider>
      <UIPrefsProvider>
        <SDKProvider sdk={fixture.sdk}>
          <SettingsView onClose={onClose} initialSection="hands" />
        </SDKProvider>
      </UIPrefsProvider>
    </ThemeProvider>,
  );
  const user = userEvent.setup();
  return { ...fixture, onClose, user };
}

test("Settings desktop sidebar uses gap-1 and padding bleed so focus rings are not clipped or overlapped", () => {
  renderHandsSettings();
  const tablist = screen.getByRole("tablist", { name: "设置类别" });
  expect(tablist).toHaveClass("gap-1", "p-1", "-m-1");
  const handsTab = within(tablist).getByRole("tab", { name: "设备管理", selected: true });
  expect(handsTab).toHaveClass("relative", "focus-visible:z-10", "outline-none", "focus-visible:outline-none");
});

test("lists online and offline Hand credentials, expands online Hand details via sdk.hands.get, and removes Hands with online/offline warnings", async () => {
  let creds: FaceHandCredentialSummary[] = [
    { id: 1, label: "gpu-box", created_at: "2026-12-08T10:19:00Z", connected: true },
    { id: 2, label: "mac-mini", created_at: "2026-12-07T08:00:00Z", connected: false },
  ];
  const { sdk, patch, user } = renderHandsSettings();
  sdk.hands.listCredentials = vi.fn(async () => ({
    credentials: [...creds],
    hand_url: "grpcs://mind.example:15708",
  }));
  sdk.hands.get = vi.fn(async id => {
    const full: HandSummary = {
      ...liveOnlineHand,
      hand_id: id,
      tools: [
        { name: "exec_command", description: "执行远程命令", parameters: null },
        { name: "read_file", description: "读取工作区文件", parameters: null },
      ],
    };
    patch({ hands: { ...sdk.getState().hands, [id]: full } });
    return full;
  });
  sdk.hands.remove = vi.fn(async ({ id }) => {
    const target = creds.find(item => item.id === id)!;
    creds = creds.filter(item => item.id !== id);
    if (target.label === "gpu-box") patch({ hands: {} });
    return { id: target.id, label: target.label, disconnected: target.connected };
  });

  // Trigger refresh with our custom listCredentials mock
  await user.click(screen.getByRole("button", { name: "刷新设备列表" }));
  const list = await screen.findByRole("list", { name: "设备列表" });
  expect(within(list).getAllByRole("listitem")).toHaveLength(2);
  expect(screen.getByText("共 2 台 · 1 在线")).toBeVisible();
  expect(screen.getByText("Hand gRPC · grpcs://mind.example:15708")).toBeVisible();

  const onlineCard = within(within(list).getByRole("heading", { name: "gpu-box" }).closest("li")!);
  expect(onlineCard.getByText("在线")).toBeVisible();
  expect(onlineCard.getByText("沙箱: workspace-write")).toBeVisible();
  expect(onlineCard.getByText("linux / amd64")).toBeVisible();
  expect(onlineCard.getByText("/srv/gpu-workspace")).toBeVisible();
  expect(onlineCard.getByText(/2026-12-08 10:19 UTC/)).toBeVisible();

  const offlineCard = within(within(list).getByRole("heading", { name: "mac-mini" }).closest("li")!);
  expect(offlineCard.getByText("离线")).toBeVisible();
  expect(offlineCard.getByText(/2026-12-07 08:00 UTC/)).toBeVisible();
  expect(offlineCard.queryByRole("button", { name: /查看详情/ })).toBeNull();

  // Expand online Hand details
  await user.click(onlineCard.getByRole("button", { name: "查看详情 gpu-box" }));
  expect(sdk.hands.get).toHaveBeenCalledWith("gpu-box");
  expect(onlineCard.getByText("gpu-worker-01")).toBeVisible();
  expect(onlineCard.getByText("OS 沙箱 · workspace-write (bwrap, 允许联网)")).toBeVisible();
  expect(onlineCard.getByText("exec_command")).toBeVisible();
  expect(onlineCard.getByText(/执行远程命令/)).toBeVisible();

  // Remove online Hand -> shows explicit online disconnect warning, cancel works, then confirm removes
  await user.click(onlineCard.getByRole("button", { name: "移除 gpu-box" }));
  const confirmRegion = within(onlineCard.getByRole("region", { name: "确认移除 gpu-box" }));
  expect(confirmRegion.getByText("该设备当前在线，移除后将立即断开连接并撤销凭据")).toBeVisible();
  await user.click(confirmRegion.getByRole("button", { name: "取消" }));
  expect(onlineCard.queryByRole("region", { name: "确认移除 gpu-box" })).toBeNull();
  expect(sdk.hands.remove).not.toHaveBeenCalled();

  await user.click(onlineCard.getByRole("button", { name: "移除 gpu-box" }));
  await user.click(within(onlineCard.getByRole("region", { name: "确认移除 gpu-box" })).getByRole("button", { name: "确认移除" }));
  expect(sdk.hands.remove).toHaveBeenCalledWith({ id: 1 });
  expect(within(list).queryByRole("heading", { name: "gpu-box" })).toBeNull();
  expect(within(list).getByRole("heading", { name: "mac-mini" })).toBeVisible();
});

test("adds a Hand, displays and copies one-time credentials without ever writing to Web Storage, and clears secrets on dismiss", async () => {
  const oneTimeToken = "11223344556677889900aabbccddeeff";
  const oneTimeAppKey = "ffeeddccbbaa00998877665544332211";
  let creds: FaceHandCredentialSummary[] = [];

  const fixture = sdkFixture({
    ...phaseOnline,
    capabilities: access([...manageScopes], manageFeatures),
    hands: {},
  });
  fixture.sdk.hands.listCredentials = vi.fn(async () => ({
    credentials: [...creds],
    hand_url: "grpcs://mind.example:15708",
  }));
  fixture.sdk.hands.add = vi.fn(async label => {
    if (label === "dup-hand") throw new FaceCommandError("conflict");
    const entry: FaceHandCredentialSummary = { id: 7, label, created_at: phaseNow, connected: false };
    creds = [...creds, entry];
    return {
      id: 7,
      label,
      token: oneTimeToken,
      application_key: oneTimeAppKey,
      created_at: phaseNow,
      hand_url: "grpcs://mind.example:15708",
    };
  });

  render(
    <ThemeProvider>
      <UIPrefsProvider>
        <SDKProvider sdk={fixture.sdk}>
          <SettingsView onClose={vi.fn()} initialSection="hands" />
        </SDKProvider>
      </UIPrefsProvider>
    </ThemeProvider>,
  );
  const user = userEvent.setup();
  const writeSpy = vi.spyOn(navigator.clipboard, "writeText");

  const form = within(await screen.findByRole("form", { name: "添加 Hand" }));
  const input = form.getByRole("textbox", { name: "设备名称" });
  const submit = form.getByRole("button", { name: "添加 Hand" });

  // Client-side validation rejects invalid label characters
  await user.type(input, "-invalid");
  await user.click(submit);
  expect(form.getByRole("alert")).toHaveTextContent(/设备名称需以字母或数字开头/);
  expect(fixture.sdk.hands.add).not.toHaveBeenCalled();

  // Conflict error from Mind is surfaced cleanly
  await user.clear(input);
  await user.type(input, "dup-hand");
  await user.click(submit);
  expect(await screen.findByRole("alert")).toHaveTextContent("已存在同名设备（Label 冲突）");

  // Valid Hand creation renders one-time credential card and refreshes list
  await user.clear(input);
  await user.type(input, "edge-box");
  await user.click(submit);
  expect(fixture.sdk.hands.add).toHaveBeenLastCalledWith("edge-box");

  const secretCard = within(await screen.findByRole("region", { name: "一次性设备凭据" }));
  expect(secretCard.getByText("凭据仅展示一次，关闭后无法再次查看，请立即保存。")).toBeVisible();
  expect(secretCard.getByText(oneTimeToken)).toBeVisible();
  expect(secretCard.getByText(oneTimeAppKey)).toBeVisible();

  // While secret card is open, add form is locked against accidental overwrite
  expect(input).toBeDisabled();
  expect(submit).toBeDisabled();

  // Verify all 4 one-click copy buttons
  await user.click(secretCard.getByRole("button", { name: "复制 Token" }));
  expect(writeSpy).toHaveBeenLastCalledWith(oneTimeToken);

  await user.click(secretCard.getByRole("button", { name: "复制 Application Key" }));
  expect(writeSpy).toHaveBeenLastCalledWith(oneTimeAppKey);

  await user.click(secretCard.getByRole("button", { name: "复制 config.toml" }));
  expect(writeSpy).toHaveBeenLastCalledWith([
    "[server]",
    'url = "grpcs://mind.example:15708"',
    `token = "${oneTimeToken}"`,
    `application_key = "${oneTimeAppKey}"`,
    "",
    "[hand]",
    'id = "edge-box"',
  ].join("\n"));

  await user.click(secretCard.getByRole("button", { name: "复制 CLI 命令" }));
  expect(writeSpy).toHaveBeenLastCalledWith(
    `half-pi-hand --server grpcs://mind.example:15708 --id edge-box --token ${oneTimeToken} --application-key ${oneTimeAppKey}`,
  );

  // Ephemeral secret must NEVER touch localStorage or sessionStorage
  expect(JSON.stringify(window.localStorage)).not.toContain(oneTimeToken);
  expect(JSON.stringify(window.localStorage)).not.toContain(oneTimeAppKey);
  expect(JSON.stringify(window.sessionStorage)).not.toContain(oneTimeToken);
  expect(JSON.stringify(window.sessionStorage)).not.toContain(oneTimeAppKey);

  // Explicit dismiss clears secret from DOM & state and re-enables form
  await user.click(secretCard.getByRole("button", { name: "我已保存，关闭凭据" }));
  expect(screen.queryByRole("region", { name: "一次性设备凭据" })).toBeNull();
  expect(screen.queryByText(oneTimeToken)).toBeNull();
  expect(screen.queryByText(oneTimeAppKey)).toBeNull();
  expect(input).toBeEnabled();

  // Newly added Hand appears in the refreshed credential list
  const list = screen.getByRole("list", { name: "设备列表" });
  expect(within(list).getByRole("heading", { name: "edge-box" })).toBeVisible();
});

test("falls back to read-only state.hands list with a subtle notice when missing face:hands:manage or hands_manage.v1", async () => {
  const { sdk } = renderHandsSettings({
    capabilities: access(["face:sessions:read", "face:hands:read"], [FaceFeature.HandsManage]),
    hands: {
      "gpu-box": liveOnlineHand,
      "offline-node": { hand_id: "offline-node", hostname: "old", os: "darwin", arch: "arm64", connected: false },
    },
  });

  expect(sdk.hands.listCredentials).not.toHaveBeenCalled();
  expect(screen.getByRole("note")).toHaveTextContent("face:hands:manage");
  expect(screen.queryByRole("form", { name: "添加 Hand" })).toBeNull();

  const list = screen.getByRole("list", { name: "设备列表" });
  expect(within(list).getByRole("heading", { name: "gpu-box" })).toBeVisible();
  expect(within(list).getByRole("heading", { name: "offline-node" })).toBeVisible();
  expect(within(list).queryByRole("button", { name: /移除/ })).toBeNull();
});

test("workspace picker footer jumps directly to SettingsView -> 设备管理", async () => {
  const user = userEvent.setup();
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: access([...manageScopes], manageFeatures),
    hands: { "gpu-box": liveOnlineHand },
  });

  render(<App sdk={sdk} />);
  const pill = screen.getByRole("button", { name: "切换工作区" });
  await user.click(pill);
  const picker = screen.getByRole("dialog", { name: "切换工作区" });
  await user.click(within(picker).getByRole("button", { name: "管理设备" }));

  const settings = screen.getByRole("dialog", { name: "设置" });
  expect(within(settings).getByRole("tab", { name: "设备管理", selected: true })).toBeVisible();
  expect(await within(settings).findByRole("form", { name: "添加 Hand" })).toBeVisible();
});
