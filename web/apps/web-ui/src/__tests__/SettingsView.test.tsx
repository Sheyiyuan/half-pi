import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { ThemeProvider } from "../components/Theme";
import { SettingsView, type SettingsSection } from "../features/settings/SettingsView";
import { SDKProvider } from "../sdk/SDKProvider";
import { UIPrefsProvider } from "../sdk/uiPrefs";
import { access, emptyTimeline, modelCatalog, phaseConversation, phaseOnline, projectFixture, sdkFixture, usageFixture } from "./fixture";

const features = [FaceFeature.Models, FaceFeature.Projects, FaceFeature.Settings, FaceFeature.ChatUsage];
const reviewModelLabel = "AI 审批模型（AI 复核模式使用）";
const followConversationLabel = "跟随当前会话模型（默认）";

function setup(initialSection: SettingsSection = "general", initial: Parameters<typeof sdkFixture>[0] = {}, mobile = false) {
  const fixture = sdkFixture({
    ...phaseOnline,
    capabilities: access(undefined, features),
    projects: [projectFixture], modelCatalog,
    workspaceSettings: { default_mode: "normal", can_manage: true },
    timelines: { "conv-1": { ...emptyTimeline, usage: usageFixture } },
    ...initial,
  });
  const onClose = vi.fn();
  render(<ThemeProvider><UIPrefsProvider><SDKProvider sdk={fixture.sdk}>
    <SettingsView onClose={onClose} initialSection={initialSection} mobile={mobile} />
  </SDKProvider></UIPrefsProvider></ThemeProvider>);
  const dialog = screen.getByRole("dialog", { name: "设置" });
  const user = userEvent.setup();
  return { ...fixture, onClose, dialog, user };
}

test("opens all eight categories including 设备管理 and 密钥保险箱, exposes Mind presets and role previews, and closes with Escape", async () => {
  const { dialog, user, onClose } = setup("general", {}, true);
  expect(dialog).toHaveClass("w-full", "rounded-none");
  expect(screen.getByRole("button", { name: "关闭设置" })).toHaveFocus();
  const tabs = within(screen.getByRole("tablist", { name: "设置类别" }));
  const allTabs = tabs.getAllByRole("tab");
  expect(allTabs).toHaveLength(8);
  expect(allTabs.map(tab => tab.textContent)).toEqual([
    "通用与交互", "模型与提供商", "项目管理", "设备管理", "安全与默认权限", "密钥保险箱", "角色 Role", "用量与缓存",
  ]);
  expect(tabs.getByRole("tab", { name: "通用与交互", selected: true })).toBeVisible();
  const steer = screen.getByRole("button", { name: "中途插话" });
  expect(steer).toBeEnabled();
  expect(steer).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByText("中途插话 (Steer)")).toBeNull();
  expect(window.localStorage).toHaveLength(0);
  await user.click(tabs.getByRole("tab", { name: "模型与提供商" }));
  expect(screen.getByText("官方目录 · 2026-12-08")).toBeVisible();
  await user.click(screen.getByRole("tab", { name: "提供商" }));
  await user.click(screen.getByRole("button", { name: "添加提供商" }));
  await user.click(screen.getByRole("button", { name: "Gemini" }));
  expect(screen.getByLabelText("API 地址")).toHaveValue(modelCatalog.presets?.providers[3]?.base_url);
  expect(screen.getByText("LLM_GEMINI_API_KEY")).toBeVisible();
  await user.click(tabs.getByRole("tab", { name: "项目管理" }));
  expect(screen.getByRole("heading", { name: "发布项目" })).toBeVisible();
  expect(screen.getByText("hand-a : /work/release [主目录]")).toBeVisible();
  await user.click(tabs.getByRole("tab", { name: "设备管理" }));
  expect(screen.getByRole("heading", { name: "设备管理" })).toBeVisible();
  await user.click(tabs.getByRole("tab", { name: "安全与默认权限" }));
  expect(screen.getByRole("heading", { name: "全局新对话默认安全模式" })).toBeVisible();
  await user.click(tabs.getByRole("tab", { name: "密钥保险箱" }));
  expect(screen.getByRole("heading", { name: "密钥保险箱" })).toBeVisible();
  expect(screen.getByText(/密钥明文加密存储在 Mind 保险箱/)).toBeVisible();
  await user.click(tabs.getByRole("tab", { name: "角色 Role" }));
  const roles = within(screen.getByRole("tabpanel", { name: "角色 Role" }));
  expect(roles.getByText("即将支持 · roles.v1")).toBeVisible();
  expect(roles.getByText("Hermes 长期记忆")).toBeVisible();
  expect(roles.queryByRole("button")).toBeNull();
  expect(roles.queryByRole("switch")).toBeNull();
  await user.click(tabs.getByRole("tab", { name: "用量与缓存" }));
  const usage = within(screen.getByRole("tabpanel", { name: "用量与缓存" }));
  expect(usage.getByRole("heading", { name: "会话累计（2 轮）" })).toBeVisible();
  expect(usage.getByRole("progressbar", { name: "实时缓存命中率" })).toHaveAttribute("aria-valuenow", "94");
  expect(usage.getByRole("progressbar", { name: "上下文占用" })).toBeVisible();
  expect(usage.getByText("30,000 Token")).toBeVisible();
  expect(usage.getByText("17,108 Token (94%)")).toBeVisible();
  expect(usage.getByText("204 Token")).toBeVisible();
  expect(usage.getByText("1,300 Token")).toBeVisible();
  expect(screen.getByRole("tabpanel", { name: "用量与缓存" })).not.toHaveTextContent(/[\p{Sc}]|价格|费用|成本/u);
  await user.keyboard("{Escape}");
  expect(onClose).toHaveBeenCalledOnce();
});

test("creates, reorders, edits and deletes a project with online and offline Hands and multiple directories", async () => {
  const { user, projects } = setup("projects", {
    capabilities: access(["face:chat", "face:sessions:read", "face:sessions:write", "face:hands:read"], features),
    hands: { "hand-live": { hand_id: "hand-live", connected: true, hostname: "Live", os: "linux", arch: "amd64" } },
  });
  await user.click(screen.getByRole("button", { name: "新建项目" }));
  const form = within(screen.getByRole("form", { name: "新建项目" }));
  await user.type(form.getByLabelText("项目名称"), "文档项目");
  await user.type(form.getByLabelText("项目简介"), "中文说明");
  await user.selectOptions(form.getByLabelText("默认安全模式"), "review");
  await user.selectOptions(form.getByLabelText("默认模型"), "fast");
  const add = form.getByRole("button", { name: "添加 Hand 与目录" });
  await user.click(add);
  await user.click(add);
  await user.click(add);
  const row = (position: number) => within(form.getByRole("group", { name: `工作目录 ${position}` }));
  function fill(position: number, handId: string, dir: string) {
    fireEvent.change(row(position).getByLabelText("Hand ID"), { target: { value: handId } });
    fireEvent.change(row(position).getByLabelText("工作目录"), { target: { value: dir } });
  }
  fill(1, "hand-live", "/work/docs");
  fill(2, "hand-live", "/work/docs ");
  fill(3, "hand-offline", "/archives");
  expect(row(1).getByLabelText("Hand ID")).toHaveAttribute("list");
  expect(document.getElementById(row(1).getByLabelText("Hand ID").getAttribute("list")!)?.querySelector("option")?.value).toBe("hand-live");
  await user.selectOptions(form.getByLabelText("默认 Hand"), "hand-offline");
  const save = form.getByRole("button", { name: "保存项目" });
  await user.click(save);
  expect(form.getByRole("alert")).toHaveTextContent("同一 Hand 下的工作目录不能重复");
  expect(projects.upsert).not.toHaveBeenCalled();
  fill(2, "hand-live", "/work/test");
  await user.type(row(3).getByLabelText("标签"), "离线归档");
  await user.click(row(3).getByRole("button", { name: "上移" }));
  await user.click(row(1).getByRole("button", { name: "下移" }));
  await user.click(save);
  expect(projects.upsert).toHaveBeenCalledWith(expect.objectContaining({
    name: "文档项目", description: "中文说明", default_mode: "review", default_model_id: "fast", default_hand_id: "hand-offline",
    workspaces: [
      { hand_id: "hand-offline", work_dir: "/archives", label: "离线归档" },
      { hand_id: "hand-live", work_dir: "/work/docs" },
      { hand_id: "hand-live", work_dir: "/work/test" },
    ],
  }));
  const card = within(screen.getByRole("heading", { name: "文档项目" }).closest("li")!);
  await user.click(card.getByRole("button", { name: "编辑" }));
  const edit = within(screen.getByRole("form", { name: "编辑项目" }));
  await user.click(within(edit.getByRole("group", { name: "工作目录 3" })).getByRole("button", { name: "移除" }));
  await user.click(edit.getByRole("button", { name: "保存项目" }));
  expect(projects.upsert).toHaveBeenLastCalledWith(expect.objectContaining({ id: "project-1", workspaces: expect.any(Array) }));
  expect(card.queryByText(/\/work\/test/)).toBeNull();
  await user.click(card.getByRole("button", { name: "删除" }));
  expect(projects.delete).not.toHaveBeenCalled();
  await user.click(card.getByRole("button", { name: "确认删除" }));
  expect(projects.delete).toHaveBeenCalledWith("project-1");
  expect(screen.queryByRole("heading", { name: "文档项目" })).toBeNull();
});

test("changes global and current modes separately and disables current changes while streaming", async () => {
  const { user, settings, setConversationSettings, patch } = setup("security");
  const global = within(screen.getByRole("region", { name: "全局新对话默认安全模式" }));
  const current = within(screen.getByRole("group", { name: "切换当前对话安全模式" }));
  await user.click(global.getByRole("button", { name: /^严格/ }));
  expect(settings.update).toHaveBeenCalledWith("strict");
  expect(global.getByRole("button", { name: /^严格/, pressed: true })).toBeVisible();
  await user.click(current.getByRole("button", { name: "AI 复核" }));
  expect(setConversationSettings).toHaveBeenCalledWith(phaseConversation.conversation_id, { mode: "review" });
  act(() => patch({ timelines: { "conv-1": { ...emptyTimeline, stream: {
    requestId: "r", phase: "streaming", httpAccepted: true, cancelling: false, responses: [], lastSeq: 0, gap: false,
  } } } }));
  expect(current.getByRole("button", { name: "放行" })).toBeDisabled();
  expect(global.getByRole("button", { name: /^自动放行/ })).toBeEnabled();
});

test("selects a configured review model and can reset it to follow the current conversation", async () => {
  const { user, settings } = setup("security");
  const select = screen.getByRole("combobox", { name: reviewModelLabel });
  expect(select).toHaveTextContent(followConversationLabel);
  expect(select).toHaveAccessibleDescription("AI 复核模式下发起独立、无工具、关闭思考的隔离审核请求；遇风险或异常自动升级为人工确认。");

  await user.click(select);
  await user.click(screen.getByRole("option", { name: "Fast" }));
  expect(settings.update).toHaveBeenLastCalledWith({ review_model_id: "fast" });
  expect(select).toHaveTextContent("Fast");
  const global = within(screen.getByRole("region", { name: "全局新对话默认安全模式" }));
  expect(global.getByRole("button", { name: /^标准/, pressed: true })).toBeVisible();
  await user.click(global.getByRole("button", { name: /^严格/ }));
  expect(select).toHaveTextContent("Fast");

  await user.click(select);
  await user.click(screen.getByRole("option", { name: followConversationLabel }));
  expect(settings.update).toHaveBeenLastCalledWith({ review_model_id: "" });
  expect(select).toHaveTextContent(followConversationLabel);
});

test("displays the configured review model ID while it is absent from the catalog", () => {
  const { patch } = setup("security", {
    modelCatalog: undefined,
    workspaceSettings: { default_mode: "review", can_manage: true, review_model_id: "fast" },
  });
  const select = screen.getByRole("combobox", { name: reviewModelLabel });
  expect(select).toHaveTextContent(/^fast$/);
  act(() => patch({ modelCatalog }));
  expect(select).toHaveTextContent(/^Fast$/);
});

test("keeps security and projects read-only when permissions are missing and shows capability notices", async () => {
  const { user, patch } = setup("security", {
    capabilities: access(["face:sessions:read"], features),
    workspaceSettings: { default_mode: "normal", can_manage: false },
  });
  expect(screen.getByText("修改全局默认模式和 AI 审批模型需要 face:models:manage 权限")).toBeVisible();
  expect(screen.getByRole("button", { name: /^自动放行/ })).toBeDisabled();
  expect(screen.getByRole("combobox", { name: reviewModelLabel })).toBeDisabled();
  expect(screen.getByRole("button", { name: "放行" })).toBeDisabled();
  await user.click(screen.getByRole("tab", { name: "项目管理" }));
  expect(screen.queryByRole("button", { name: "新建项目" })).toBeNull();
  expect(screen.queryByRole("button", { name: "编辑" })).toBeNull();
  expect(screen.queryByRole("button", { name: "删除" })).toBeNull();
  act(() => patch({ capabilities: access(["face:sessions:read"]) }));
  expect(screen.getByText(/未启用项目管理/)).toBeVisible();
  await user.click(screen.getByRole("tab", { name: "模型与提供商" }));
  expect(screen.getByText(/未提供模型目录/)).toBeVisible();
});

test("lists auto-created Hand default workspaces as immutable while online, allows removing offline ones, and auto-restores on reconnect", async () => {
  window.localStorage.clear();
  try {
    const { user, patch } = setup("projects", {
      capabilities: access(["face:chat", "face:sessions:read", "face:sessions:write", "face:hands:read"], features),
      hands: {
        "docker-hand": { hand_id: "docker-hand", connected: true, hostname: "DockerHost", os: "linux", arch: "amd64", work_dir: "/workspace" },
        "stale-hand": { hand_id: "stale-hand", connected: false, hostname: "OldBox", os: "darwin", arch: "arm64", work_dir: "/Users/dev/app" },
      },
    });

    const section = within(screen.getByRole("region", { name: "设备默认工作区（自动创建）" }));
    const list = section.getByRole("list", { name: "设备默认工作区列表" });

    // Online Hand default workspace is immutable and cannot be removed.
    const onlineRow = within(section.getByText("docker-hand").closest("li")!);
    expect(onlineRow.getByText("在线")).toBeVisible();
    expect(onlineRow.getByText("设备默认 · 不可修改")).toBeVisible();
    expect(onlineRow.getByText("/workspace")).toBeVisible();
    expect(onlineRow.getByText("linux / amd64")).toBeVisible();
    expect(onlineRow.getByText("设备在线，不可移除")).toBeVisible();
    expect(onlineRow.queryByRole("button", { name: /编辑/ })).toBeNull();
    expect(onlineRow.queryByRole("button", { name: /移除/ })).toBeNull();

    // Offline Hand default workspace has no Edit button, but offers "移除" persisted to UI prefs.
    const offlineRow = within(section.getByText("stale-hand").closest("li")!);
    expect(offlineRow.getByText("离线")).toBeVisible();
    expect(offlineRow.getByText("设备默认 · 不可修改")).toBeVisible();
    expect(offlineRow.getByText("/Users/dev/app")).toBeVisible();
    expect(offlineRow.queryByRole("button", { name: /编辑/ })).toBeNull();

    await user.click(offlineRow.getByRole("button", { name: "移除默认工作区 stale-hand" }));
    expect(within(list).queryByText("stale-hand")).toBeNull();
    expect(JSON.parse(window.localStorage.getItem("half-pi.ui.prefs.v1")!).hiddenDefaultWorkspaces).toEqual(["stale-hand"]);

    // When stale-hand reconnects, it automatically reappears and is cleared from hiddenDefaultWorkspaces.
    act(() => patch({
      hands: {
        "docker-hand": { hand_id: "docker-hand", connected: true, hostname: "DockerHost", os: "linux", arch: "amd64", work_dir: "/workspace" },
        "stale-hand": { hand_id: "stale-hand", connected: true, hostname: "OldBox", os: "darwin", arch: "arm64", work_dir: "/Users/dev/app" },
      },
    }));
    expect(within(list).getByText("stale-hand")).toBeVisible();
    expect(JSON.parse(window.localStorage.getItem("half-pi.ui.prefs.v1")!).hiddenDefaultWorkspaces ?? []).toEqual([]);
  } finally {
    window.localStorage.clear();
  }
});
