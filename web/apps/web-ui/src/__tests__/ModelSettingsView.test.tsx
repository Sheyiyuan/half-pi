import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { ModelSettingsView } from "../features/models/ModelSettingsView";
import { formatContextK, parseContextTier } from "../features/models/modelPresentation";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, modelCatalog, phaseOnline, sdkFixture } from "./fixture";
import { FaceCommandError, FaceFeature, type FaceDiscoveredModel, type FaceProviderModelsResult } from "@half-pi/face-web-sdk";

const latestModel: FaceDiscoveredModel = {
  id: "newest", name: "newest", display_name: "Newest Model", provider: "desk",
  context_window: 65536, max_tokens: 4096, context_window_options: [32768, 65536],
  supports_reasoning: true, reasoning_levels: ["low", "high"], default_reasoning_effort: "high",
};
const discovery: FaceProviderModelsResult = {
  provider: "desk",
  models: [
    latestModel,
    { ...latestModel, id: "reasoner", name: "reasoner", display_name: "Configured Reasoner" },
    { ...latestModel, id: "ds-v4-flash", name: "ds-v4-flash", display_name: "DeepSeek Flash", already_configured: true },
  ],
};

function setup(canManage: boolean) {
  const catalog = { ...modelCatalog, can_manage: canManage };
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: access(undefined, [FaceFeature.Models]), modelCatalog: catalog });
  const provider = catalog.providers[0]!;
  const model = catalog.models[1]!;
  const models = {
    ...sdk.models,
    refresh: vi.fn(async () => catalog),
    upsertProvider: vi.fn<typeof sdk.models.upsertProvider>(async () => provider),
    deleteProvider: vi.fn<typeof sdk.models.deleteProvider>(async () => {}),
    testProvider: vi.fn<typeof sdk.models.testProvider>(async () => ({ ok: true, latency_ms: 42, message: "connected" })),
    discoverProviderModels: vi.fn<typeof sdk.models.discoverProviderModels>(async () => discovery),
    upsertModel: vi.fn<typeof sdk.models.upsertModel>(async () => model),
    deleteModel: vi.fn<typeof sdk.models.deleteModel>(async () => {}),
    setDefaultModel: vi.fn<typeof sdk.models.setDefaultModel>(async () => ({ ...model, is_default: true })),
  };
  const onClose = vi.fn();
  render(<SDKProvider sdk={{ ...sdk, models }}><ModelSettingsView onClose={onClose} /></SDKProvider>);
  expect(screen.getByRole("dialog", { name: "模型与提供商配置" })).toBeVisible();
  return { models, onClose, user: userEvent.setup() };
}

test("shows read-only catalog and handles keyboard tabs and Escape", async () => {
  const { models, user, onClose } = setup(false);
  expect(screen.getByText(/当前身份仅可查看模型目录/)).toBeVisible();
  expect(screen.getByRole("heading", { name: "Reasoner" })).toBeVisible();
  expect(screen.getByText("官方目录 · 2026-12-08")).toBeVisible();
  expect(screen.getByText("128K")).toBeVisible();
  expect(screen.queryByRole("button", { name: "添加模型" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "设为默认" })).not.toBeInTheDocument();
  screen.getByRole("tab", { name: "模型" }).focus();
  await user.keyboard("{ArrowRight}");
  expect(screen.getByRole("tab", { name: "提供商", selected: true })).toHaveFocus();
  expect(screen.getByText("已设置密钥")).toBeVisible();
  expect(screen.getByRole("button", { name: "测试连通" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "添加提供商" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "刷新模型目录" }));
  expect(models.refresh).toHaveBeenCalledOnce();
  await user.keyboard("{Escape}");
  expect(onClose).toHaveBeenCalledOnce();
});

test("submits a write-only provider key and clears stored keys explicitly when changing the address", async () => {
  const { models, user } = setup(true);
  await user.click(screen.getByRole("tab", { name: "提供商" }));
  await user.click(screen.getByRole("button", { name: "添加提供商" }));
  const form = within(screen.getByRole("form", { name: "添加提供商" }));
  await user.type(form.getByLabelText("提供商名称"), "new");
  await user.click(form.getByLabelText("适配器"));
  await user.click(screen.getByRole("option", { name: "openai" }));
  expect(form.getByLabelText("API 地址")).toHaveValue("https://api.openai.com/v1");
  const password = form.getByLabelText("API 密钥");
  expect(password).toHaveAttribute("type", "password");
  expect(password).toHaveAttribute("autocomplete", "new-password");
  expect(password).not.toHaveAttribute("name");
  await user.type(password, "write-only-sample");
  await user.click(form.getByRole("button", { name: "保存" }));
  expect(models.upsertProvider).toHaveBeenCalledWith({
    name: "new", adapter: "openai", base_url: "https://api.openai.com/v1", api_key: "write-only-sample",
  });
  expect(password).toHaveValue("");
  expect(document.body.textContent).not.toContain("write-only-sample");
  expect(window.localStorage).toHaveLength(0);
  expect(window.sessionStorage).toHaveLength(0);

  await user.click(screen.getByRole("button", { name: "编辑" }));
  const edit = within(screen.getByRole("form", { name: "编辑提供商" }));
  expect(edit.getByLabelText("提供商名称")).toHaveAttribute("readonly");
  const editKey = edit.getByLabelText("API 密钥");
  expect(editKey).toHaveValue("");
  const url = edit.getByLabelText("API 地址");
  await user.clear(url);
  await user.type(url, "https://api.example.test/v1");
  expect(edit.getByText("更改提供商地址时需重新填写或清除密钥")).toBeVisible();
  expect(edit.getByRole("button", { name: "保存" })).toBeDisabled();
  await user.type(editKey, "replacement");
  expect(edit.getByRole("button", { name: "保存" })).toBeEnabled();
  await user.click(edit.getByLabelText("清除已保存密钥"));
  expect(editKey).toBeDisabled();
  expect(editKey).toHaveValue("");
  await user.click(edit.getByRole("button", { name: "保存" }));
  expect(models.upsertProvider).toHaveBeenLastCalledWith({
    name: "desk", adapter: "deepseek", base_url: "https://api.example.test/v1", clear_api_key: true,
  });
});

test("shows provider test latency, safe failure text and localized conflict", async () => {
  const { models, user } = setup(true);
  await user.click(screen.getByRole("tab", { name: "提供商" }));
  const testConnection = screen.getByRole("button", { name: "测试连通" });
  await user.click(testConnection);
  expect(models.testProvider).toHaveBeenCalledWith("desk");
  expect(await screen.findByRole("status")).toHaveTextContent("连通正常 · 42 ms");
  models.testProvider.mockResolvedValueOnce({ ok: false, latency_ms: 42, message: "<script>probe failed</script>" });
  await user.click(testConnection);
  expect(await screen.findByRole("status")).toHaveTextContent("<script>probe failed</script>");
  expect(document.querySelector("script")).toBeNull();
  models.deleteProvider.mockRejectedValueOnce(new FaceCommandError("conflict", false));
  await user.click(screen.getByRole("button", { name: "删除" }));
  expect(screen.getByRole("alert")).toHaveTextContent(/当前配置存在冲突/);
});

test("discovers provider models, marks configured entries and opens an editable draft to save", async () => {
  const { models, user } = setup(true);
  await user.click(screen.getByRole("tab", { name: "提供商" }));
  await user.click(screen.getByRole("button", { name: "拉取模型" }));
  expect(models.discoverProviderModels).toHaveBeenCalledWith("desk");
  expect(await screen.findByText("共发现 3 个模型")).toBeVisible();
  const discovered = within(screen.getByRole("list", { name: "实时发现的模型" }));
  expect(discovered.getAllByText("已添加")).toHaveLength(2);
  const latest = within(discovered.getByText("Newest Model").closest("li")!);
  expect(latest.getByText("newest")).toBeVisible();
  expect(latest.getByText("支持思考")).toBeVisible();
  expect(latest.getByText("上下文 64K")).toBeVisible();
  await user.click(latest.getByRole("button", { name: "添加" }));

  expect(screen.getByRole("tab", { name: "模型", selected: true })).toBeVisible();
  const form = within(screen.getByRole("form", { name: "添加模型" }));
  expect(form.getByLabelText("模型 ID")).toHaveValue(latestModel.id);
  expect(form.getByLabelText("模型 ID")).not.toHaveAttribute("readonly");
  expect(form.getByLabelText("模型名称")).toHaveValue(latestModel.name);
  expect(form.getByLabelText("提供商")).toHaveTextContent("desk");
  expect(form.getByLabelText("上下文大小")).toHaveValue(65536);
  expect(form.getByLabelText("最大输出 Token")).toHaveValue(4096);
  expect(form.getByLabelText("支持思考")).toBeChecked();
  await user.click(form.getByRole("button", { name: "保存" }));
  expect(models.upsertModel).toHaveBeenCalledWith(expect.objectContaining({
    id: latestModel.id, name: latestModel.name, provider: "desk", context_window: 65536, max_tokens: 4096,
    context_window_options: [32768, 65536], supports_reasoning: true, reasoning_levels: ["low", "high"], default_reasoning_effort: "high",
  }));
  expect(screen.queryByRole("form", { name: "添加模型" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "添加模型" }));
  expect(screen.getByLabelText("模型 ID")).toHaveValue("");
});

test("fetches live presets from the add form and fills a new model while preserving official presets", async () => {
  const { models, user } = setup(true);
  await user.click(screen.getByRole("button", { name: "添加模型" }));
  const form = within(screen.getByRole("form", { name: "添加模型" }));
  await user.click(form.getByRole("button", { name: "从提供商实时拉取" }));
  expect(models.discoverProviderModels).toHaveBeenCalledWith("desk");
  expect(await form.findByText("已实时拉取 3 个模型")).toBeVisible();
  await user.click(form.getByLabelText("从预设填充"));
  expect(screen.getAllByRole("option", { name: /DeepSeek Flash/ })).toHaveLength(1);
  expect(screen.getByRole("option", { name: "DeepSeek Flash · ds-v4-flash" })).toBeVisible();
  await user.click(screen.getByRole("option", { name: "实时 · Newest Model · newest" }));
  expect(form.getByLabelText("模型 ID")).toHaveValue(latestModel.id);
  expect(form.getByLabelText("模型名称")).toHaveValue(latestModel.name);
  expect(form.getByLabelText("上下文大小")).toHaveValue(65536);
  expect(form.getByLabelText("最大输出 Token")).toHaveValue(4096);
  expect(form.getByLabelText("上下文上限（Mind 压缩预算）")).toHaveValue("32768, 65536");
  expect(form.getByLabelText("支持思考")).toBeChecked();
  expect(form.getByLabelText("低")).toBeChecked();
  expect(form.getByLabelText("高")).toBeChecked();
  expect(form.getByLabelText("默认思考强度")).toHaveTextContent(/^高$/);
  expect(models.upsertModel).not.toHaveBeenCalled();
  await user.click(screen.getByRole("tab", { name: "提供商" }));
  expect(screen.getByText("共发现 3 个模型")).toBeVisible();
  expect(models.discoverProviderModels).toHaveBeenCalledOnce();
  await user.click(screen.getByRole("button", { name: "收起" }));
  expect(screen.queryByRole("list", { name: "实时发现的模型" })).not.toBeInTheDocument();
});

test("adds and edits a reasoning model, preserves capabilities and sets default or deletes", async () => {
  const { models, user } = setup(true);
  await user.click(screen.getByRole("button", { name: "添加模型" }));
  const form = within(screen.getByRole("form", { name: "添加模型" }));
  await user.type(form.getByLabelText("模型 ID"), "new-reasoner");
  await user.type(form.getByLabelText("模型名称"), "New Reasoner");
  await user.type(form.getByLabelText("上下文大小"), "384000");
  const tiers = form.getByLabelText("上下文上限（Mind 压缩预算）");
  const save = form.getByRole("button", { name: "保存" });
  fireEvent.change(tiers, { target: { value: "64K, bad" } });
  expect(tiers).toBeInvalid();
  expect(save).toBeDisabled();
  fireEvent.change(tiers, { target: { value: "1.05M" } });
  expect(form.getByText("档位不能超过上下文大小")).toBeVisible();
  fireEvent.change(tiers, { target: { value: "272K, 64K, 384000" } });
  expect(form.getByText("272K")).toBeVisible();
  expect(tiers).toBeValid();
  await user.type(form.getByLabelText("最大输出 Token"), "4096");
  await user.type(form.getByLabelText("温度"), "0.5");
  expect(form.queryByLabelText("高")).not.toBeInTheDocument();
  await user.click(form.getByLabelText("支持思考"));
  await user.click(form.getByLabelText("最高"));
  await user.click(form.getByLabelText("默认思考强度"));
  await user.click(screen.getByRole("option", { name: "最高" }));
  await user.click(form.getByLabelText("设为默认模型"));
  await user.click(form.getByRole("button", { name: "保存" }));
  expect(models.upsertModel).toHaveBeenCalledWith({
    id: "new-reasoner", name: "New Reasoner", provider: "desk", context_window: 384000,
    context_window_options: [65536, 272000, 384000], max_tokens: 4096,
    temperature: 0.5, supports_reasoning: true, reasoning_levels: ["max"], default_reasoning_effort: "max", set_default: true,
  });

  const fast = within(screen.getByRole("heading", { name: "Fast" }).closest("li")!);
  await user.click(fast.getByRole("button", { name: "编辑" }));
  const edit = within(screen.getByRole("form", { name: "编辑模型" }));
  await user.click(edit.getByRole("button", { name: "保存" }));
  expect(models.upsertModel).toHaveBeenLastCalledWith(expect.objectContaining({ id: "fast", capabilities: ["chat"] }));
  await waitFor(() => expect(screen.queryByRole("form", { name: "编辑模型" })).not.toBeInTheDocument());
  await user.click(fast.getByRole("button", { name: "设为默认" }));
  expect(models.setDefaultModel).toHaveBeenCalledWith("fast");
  await user.click(fast.getByRole("button", { name: "删除" }));
  expect(models.deleteModel).toHaveBeenCalledWith("fast");
});

test("applies editable provider and model presets", async () => {
  const { user, models } = setup(true);
  await user.click(screen.getByRole("tab", { name: "提供商" }));
  await user.click(screen.getByRole("button", { name: "添加提供商" }));
  const providerForm = within(screen.getByRole("form", { name: "添加提供商" }));
  for (const [label, adapter, url] of [
    ["Gemini", "gemini", "https://generativelanguage.googleapis.com/v1beta"],
    ["OpenAI", "openai", "https://api.openai.com/v1"],
    ["Anthropic", "anthropic", "https://api.anthropic.com"],
    ["DeepSeek", "deepseek", "https://api.deepseek.com"],
  ] as const) {
    await user.click(providerForm.getByRole("button", { name: label }));
    expect(providerForm.getByLabelText("提供商名称")).toHaveValue(adapter);
    expect(providerForm.getByLabelText("适配器").textContent).toBe(adapter);
    expect(providerForm.getByLabelText("API 地址")).toHaveValue(url);
  }
  await user.click(screen.getByRole("tab", { name: "模型" }));
  await user.click(screen.getByRole("button", { name: "添加模型" }));
  const form = within(screen.getByRole("form", { name: "添加模型" }));
  await user.click(form.getByLabelText("从预设填充"));
  expect(screen.queryByRole("option", { name: /gpt-5.4/ })).not.toBeInTheDocument();
  await user.click(screen.getByRole("option", { name: "DeepSeek Flash · ds-v4-flash" }));
  expect(form.getByLabelText("模型 ID")).toHaveValue("ds-v4-flash");
  expect(form.getByLabelText("模型名称")).toHaveValue("deepseek-flash");
  expect(form.getByLabelText("上下文大小")).toHaveValue(384000);
  expect(form.getByLabelText("最大输出 Token")).toHaveValue(8192);
  expect(form.getByLabelText("支持思考")).toBeChecked();
  expect(form.getByLabelText("最高")).toBeChecked();
  expect(form.getByLabelText("默认思考强度")).toHaveTextContent(/^高$/);
  expect(form.getByText("384K")).toBeVisible();
  await user.click(form.getByLabelText("高"));
  expect(form.getByLabelText("默认思考强度")).toHaveTextContent(/^模型自动$/);
  await user.click(form.getByLabelText("默认思考强度"));
  await user.click(screen.getByRole("option", { name: "最高" }));
  await user.click(form.getByRole("button", { name: "保存" }));
  expect(models.upsertModel).toHaveBeenCalledWith(expect.objectContaining({
    id: "ds-v4-flash", name: "deepseek-flash", context_window: 384000, max_tokens: 8192,
    context_window_options: [65536, 131072, 262144, 384000],
    supports_reasoning: true, reasoning_levels: ["none", "low", "max"], default_reasoning_effort: "max",
  }));
});

test("formats binary and decimal context caps and parses selectable tier notation", () => {
  for (const [tokens, label] of [
    [0, "—"], [32768, "32K"], [131072, "128K"], [200000, "200K"], [272000, "272K"],
    [384000, "384K"], [1000000, "1M"], [1048576, "1M"], [1050000, "1.05M"],
  ] as const) expect(formatContextK(tokens)).toBe(label);

  for (const [input, tokens] of [
    ["32K", 32768], ["272K", 272000], ["272000", 272000], [" 1M ", 1048576],
    ["1.05M", 1050000], ["1.0M", 1000000], ["2M", 2097152], ["0", undefined], ["one", undefined],
  ] as const) expect(parseContextTier(input)).toBe(tokens);
});
