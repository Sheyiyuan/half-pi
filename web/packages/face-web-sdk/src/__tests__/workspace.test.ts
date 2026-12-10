import { afterEach, describe, expect, it, vi } from "vitest";
import {
  createFaceWebSDK, FaceFeature as F, FaceSecurityMode, validateCommand, validateResultData, validateServerMessage,
  type FaceOfficialCatalog, type FaceProject, type FaceSessionUsage, type FaceWebSDK,
} from "../index.js";
import { MockMindTransport, conversation, snapshots, time } from "./mock.js";

const credentials = { serverUrl: "https://mind.example:15707", token: "b".repeat(32) };
const meta = { request_id: "request" };
const baseSettings = { model_id: "", reasoning_effort: "", context_window: 0 };
const workspace = { hand_id: "node", work_dir: "/workspace" };
const project: FaceProject = {
  id: "project", name: "Build", workspaces: [workspace], default_mode: "review", created_at: time, updated_at: time,
};
const lastTurn = { input_tokens: 100, cache_read_tokens: 30, cache_write_tokens: 10, output_tokens: 12 };
const cumulative = { input_tokens: 200, cache_read_tokens: 40, cache_write_tokens: 15, output_tokens: 24 };
const usage: FaceSessionUsage = { last_turn: lastTurn, cumulative, turns: 2 };
const usageEvent = {
  ...meta, type: "chat.usage", event_seq: 1, conversation_id: "conv",
  timestamp: time, message: "Usage recorded", level: "info", source: "mind",
  data: { ...meta, turn: lastTurn, cumulative, turns: 2 },
};

const emptyCatalog = { providers: [], models: [], default_model_id: "", can_manage: false };
const presetProvider = {
  name: "provider", display_name: "Provider", adapter: "openai", base_url: "https://provider.example/v1",
  env_key: "PROVIDER_API_KEY", doc_url: "https://provider.example/docs",
} as const;
const presetModel = {
  id: "model", name: "Model", display_name: "Provider Model", provider: presetProvider.name,
  context_window: 32000, max_tokens: 8192, context_window_options: [16000, 32000],
  long_context_threshold: 16000, supports_reasoning: true, reasoning_levels: ["high", "max"],
  default_reasoning_effort: "high",
} satisfies FaceOfficialCatalog["models"][number];
const presets: FaceOfficialCatalog = { updated_at: "2026-12-08", providers: [presetProvider], models: [presetModel] };

const clients: FaceWebSDK[] = [];
afterEach(() => {
  for (const sdk of clients.splice(0)) sdk.dispose();
});

function setup() {
  const transport = new MockMindTransport();
  transport.capFeatures.push(F.Models, F.ChatUsage, F.Projects, F.Settings);
  transport.overrides.set("face.model.list", call => transport.result(call, { ...emptyCatalog, presets }));
  let id = 0;
  const sdk = createFaceWebSDK({
    transport, randomId: () => `id-${++id}`,
    commandTimeoutMs: 500, chatTimeoutMs: 1500, reconnectMinMs: 2, reconnectMaxMs: 8,
  });
  clients.push(sdk);
  return { sdk, transport };
}

describe("Official presets", () => {
  const validate = (catalog: unknown) => validateResultData("model.list", { ...emptyCatalog, presets: catalog });

  it("accepts a standalone catalog of official providers and models", () => {
    expect(validate(presets)).toBe(true);
    expect(validate({ updated_at: presets.updated_at, providers: [], models: [] })).toBe(true);
    expect(validateResultData("model.list", emptyCatalog)).toBe(true);
  });

  it("rejects invalid provider metadata and duplicate provider names", () => {
    expect(validate({ ...presets, updated_at: "\u0085" })).toBe(false);
    expect(validate({ ...presets, providers: [presetProvider, presetProvider] })).toBe(false);
    for (const patch of [
      { display_name: " Provider" }, { env_key: "KEY\u007f" }, { adapter: "scripted" },
      { base_url: "ftp://provider.example" }, { base_url: "https://user@provider.example" },
      { base_url: "https://provider.example?" }, { base_url: "https://provider.example/#" },
    ]) {
      expect(validate({ ...presets, providers: [{ ...presetProvider, ...patch }] })).toBe(false);
    }
  });

  it("rejects duplicate models, unknown providers and invalid reasoning and context options", () => {
    expect(validate({ ...presets, models: [presetModel, presetModel] })).toBe(false);
    for (const patch of [
      { provider: "unlisted" }, { display_name: "" }, { long_context_threshold: -1 },
      { reasoning_levels: ["extreme"] }, { reasoning_levels: ["high", "high"] },
      { supports_reasoning: false }, { default_reasoning_effort: "low" },
      { context_window_options: [32001] }, { context_window_options: [16000, 16000] },
    ]) {
      expect(validate({ ...presets, models: [{ ...presetModel, ...patch }] })).toBe(false);
    }
  });
});

describe("Usage protocol", () => {
  function validatesUsage(value: FaceSessionUsage) {
    const { last_turn, cumulative, turns } = value;
    const data: unknown = JSON.parse(JSON.stringify({ ...meta, turn: last_turn, cumulative, turns }));
    return {
      snapshot: validateServerMessage("face.snapshot", { ...meta, snapshot: { ...snapshots, usage: value } }),
      event: validateServerMessage("face.event", { ...usageEvent, data }),
    };
  }

  it("accepts token usage with optional counters and independent context windows", () => {
    expect(validatesUsage(usage)).toEqual({ snapshot: true, event: true });
    expect(validatesUsage({
      ...usage,
      last_turn: { ...lastTurn, cache_write_tokens: undefined, context_window: 32000 },
      cumulative: { ...cumulative, cache_write_tokens: undefined, context_window: 16000 },
    })).toEqual({ snapshot: true, event: true });
  });

  it("rejects out-of-range cache usage and cumulative counts below the last turn", () => {
    for (const patch of [{ cache_read_tokens: 101 }, { cache_write_tokens: 71 }, { output_tokens: -1 }]) {
      expect(validatesUsage({ ...usage, last_turn: { ...lastTurn, ...patch } })).toEqual({ snapshot: false, event: false });
    }
    for (const patch of [
      { input_tokens: 99 }, { cache_read_tokens: 29 }, { cache_write_tokens: undefined }, { output_tokens: 11 },
      { cache_read_tokens: 201 }, { cache_write_tokens: 161 },
    ]) {
      expect(validatesUsage({ ...usage, cumulative: { ...cumulative, ...patch } })).toEqual({ snapshot: false, event: false });
    }
  });

  it("requires a positive turn count and matching request ID in live events", () => {
    expect(validatesUsage({ ...usage, turns: 0 })).toEqual({ snapshot: true, event: false });
    expect(validateServerMessage("face.event", { ...usageEvent, request_id: "other" })).toBe(false);
    expect(validateServerMessage("face.event", { ...usageEvent, conversation_id: undefined })).toBe(false);
    expect(validateServerMessage("face.event", { ...usageEvent, data: { ...usageEvent.data, context_window: -1 } })).toBe(false);
  });
});

describe("Project and settings protocol", () => {
  it("accepts project requests and results, including server-normalized empty input workspaces", () => {
    expect(validateCommand("face.project.list", meta)).toBe(true);
    expect(validateCommand("face.project.list", {})).toBe(false);
    expect(validateResultData("project.list", { projects: [project] })).toBe(true);
    expect(validateResultData("project.list", { projects: null })).toBe(false);
    expect(validateResultData("project.upsert", project)).toBe(true);
    expect(validateCommand("face.project.delete", { ...meta, id: project.id })).toBe(true);
    expect(validateResultData("project.delete", {})).toBe(true);
    expect(validateResultData("project.delete", null)).toBe(false);
    expect(validateResultData("project.delete", { id: project.id })).toBe(false);
    expect(validateCommand("face.project.upsert", { ...meta, name: "  Project  ", description: "line\nbreak" })).toBe(true);
    expect(validateCommand("face.project.upsert", { ...meta, name: "Project", workspaces: null })).toBe(true);
    expect(validateResultData("project.upsert", { ...project, workspaces: null })).toBe(false);
    expect(validateCommand("face.project.upsert", {
      ...meta, name: "Project", workspaces: [workspace, { ...workspace, hand_id: "other" }, { ...workspace, work_dir: "/other" }],
    })).toBe(true);
  });

  it("enforces project labels, byte limits, workspace uniqueness and timestamps", () => {
    const { created_at, updated_at, ...input } = project;
    for (const patch of [
      { id: " invalid" }, { name: "\u2003" }, { name: "line\nbreak" }, { name: "界".repeat(43) },
      { description: "界".repeat(342) }, { default_model_id: " model" }, { default_hand_id: "a\u0080" },
      { default_hand_id: "界".repeat(43) }, { default_mode: "trust" },
      { workspaces: [workspace, { ...workspace, label: "Different label" }] },
      { workspaces: Array.from({ length: 65 }, (_, i) => ({ ...workspace, work_dir: `/path/${i}` })) },
      { workspaces: [{ ...workspace, hand_id: "界".repeat(43) }] },
      { workspaces: [{ ...workspace, hand_id: "  " }] },
      { workspaces: [{ ...workspace, work_dir: "界".repeat(342) }] },
      { workspaces: [{ ...workspace, work_dir: "/work\tspace" }] },
      { workspaces: [{ ...workspace, label: "界".repeat(43) }] },
      { workspaces: [{ ...workspace, label: "control\r" }] },
    ]) {
      const fields = { ...input, ...patch };
      expect(validateCommand("face.project.upsert", { ...meta, ...fields }), JSON.stringify(patch)).toBe(false);
      expect(validateResultData("project.upsert", { ...fields, created_at, updated_at })).toBe(false);
      expect(validateResultData("project.list", { projects: [{ ...fields, created_at, updated_at }] })).toBe(false);
    }
    for (const id of ["", " id", "id\u007f", "界".repeat(86)]) {
      expect(validateCommand("face.project.delete", { ...meta, id })).toBe(false);
    }
    expect(validateResultData("project.upsert", { ...project, created_at: "0001-01-01T00:00:00+00:00" })).toBe(false);
    expect(validateResultData("project.upsert", { ...project, id: "" })).toBe(false);
  });

  it("validates workspace settings patches and results", () => {
    expect(validateCommand("face.settings.get", meta)).toBe(true);
    expect(validateCommand("face.settings.get", { ...meta, default_mode: "review" })).toBe(false);
    for (const default_mode of ["strict", "normal", "review", "yolo"]) {
      expect(FaceSecurityMode(default_mode)).toBe(true);
      expect(validateCommand("face.settings.set", { ...meta, default_mode })).toBe(true);
      expect(validateResultData("settings.get", { default_mode, can_manage: true })).toBe(true);
      expect(validateResultData("settings.set", { default_mode, can_manage: false })).toBe(true);
    }
    expect(validateCommand("face.settings.set", { ...meta, default_mode: "review", review_model_id: "review-model" })).toBe(true);
    expect(validateCommand("face.settings.set", meta)).toBe(false);
    for (const default_mode of ["", "trust"]) {
      expect(validateCommand("face.settings.set", { ...meta, default_mode, review_model_id: "review-model" })).toBe(false);
    }
    for (const review_model_id of ["review-model", ""]) {
      expect(validateCommand("face.settings.set", { ...meta, review_model_id })).toBe(true);
      expect(validateResultData("settings.get", { default_mode: "normal", review_model_id, can_manage: true })).toBe(true);
      expect(validateResultData("settings.set", { default_mode: "normal", review_model_id, can_manage: false })).toBe(true);
    }
    for (const review_model_id of [" model", "model\u001f", "界".repeat(86), 1, null]) {
      expect(validateCommand("face.settings.set", { ...meta, review_model_id })).toBe(false);
      expect(validateCommand("face.settings.set", { ...meta, review_model_id, default_mode: "review" })).toBe(false);
      expect(validateResultData("settings.get", { default_mode: "normal", review_model_id, can_manage: true })).toBe(false);
      expect(validateResultData("settings.set", { default_mode: "normal", review_model_id, can_manage: false })).toBe(false);
    }
    expect(validateResultData("settings.get", { default_mode: "normal" })).toBe(false);
    expect(validateResultData("settings.set", { default_mode: "", can_manage: false })).toBe(false);
  });

  it("validates conversation security modes and optional project labels", () => {
    const settingsCommand = { ...meta, conversation_id: "conv" };
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, mode: "review" })).toBe(true);
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, mode: "" })).toBe(false);
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, project_id: "" })).toBe(true);
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, active_workspace_dir: "/workspace/sub" })).toBe(true);
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, active_workspace_dir: "" })).toBe(true);
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, active_workspace_dir: "   " })).toBe(false);
    expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, active_workspace_dir: "/a\nb" })).toBe(false);
    expect(validateResultData("conversation.settings.set", { ...baseSettings, mode: "", project_id: "", active_workspace_dir: "/workspace/sub" })).toBe(true);
    expect(validateResultData("conversation.settings.set", { ...baseSettings, mode: "", project_id: "" })).toBe(true);
    for (const project_id of [" project", "bad\u001f", "界".repeat(86)]) {
      expect(validateCommand("face.conversation.create", { ...meta, project_id })).toBe(false);
      expect(validateCommand("face.conversation.settings.set", { ...settingsCommand, project_id })).toBe(false);
      expect(validateResultData("conversation.settings.set", { ...baseSettings, project_id })).toBe(false);
      expect(validateResultData("conversation.create", { conversation: { ...conversation, project_id } })).toBe(false);
      expect(validateServerMessage("face.snapshot", { ...meta, snapshot: { ...snapshots, project_id } })).toBe(false);
    }
  });
});

describe("Workspace reconciliation and actions", () => {
  it("negotiates the opt-ins, restores snapshots and clears cached projections on feature revocation", async () => {
    const { sdk, transport } = setup();
    transport.overrides.set("face.project.list", call => transport.result(call, { projects: [project] }));
    transport.snapshot = { ...snapshots, project_id: project.id, usage };
    await sdk.connect(credentials);
    expect(transport.last("face.capabilities.get").payload.accept_features).toEqual(expect.arrayContaining([F.ChatUsage, F.Projects, F.Settings]));
    expect(sdk.getState().modelCatalog?.presets).toEqual(presets);
    expect(sdk.getState().projects).toEqual([project]);
    expect(sdk.getState().workspaceSettings).toEqual({ default_mode: "normal", can_manage: false });

    await sdk.conversations.select("conv");
    expect(sdk.getState().conversations[0]?.project_id).toBe(project.id);
    expect(sdk.getState().conversationSettings.conv).toEqual({ ...baseSettings, project_id: project.id });
    expect(sdk.getState().timelines.conv?.usage).toEqual(usage);

    const features = new Set<string>([F.ChatUsage, F.Projects, F.Settings]);
    transport.capFeatures = transport.capFeatures.filter(feature => !features.has(feature));
    transport.disconnect();
    expect(sdk.getState().projects).toEqual([]);
    expect(sdk.getState().workspaceSettings).toBeUndefined();
    await vi.waitFor(() => expect(sdk.getState().mindStatus).toBe("ready"));
    expect(sdk.getState().projects).toEqual([]);
    expect(sdk.getState().workspaceSettings).toBeUndefined();
    expect(sdk.getState().conversations[0]?.project_id).toBeUndefined();
    expect(sdk.getState().conversationSettings.conv).toEqual(baseSettings);
    expect(sdk.getState().timelines.conv?.usage).toBeUndefined();
    transport.event("chat.usage", { ...usageEvent.data, turns: 3 }, 1, meta.request_id);
    expect(sdk.getState().timelines.conv?.usage).toBeUndefined();
    await expect(sdk.projects.refresh()).rejects.toMatchObject({ code: "feature_unavailable" });
    await expect(sdk.settings.refresh()).rejects.toMatchObject({ code: "feature_unavailable" });
  });

  it("updates usage from live events, fills only absent context windows and ignores older totals", async () => {
    const { sdk, transport } = setup();
    transport.snapshot = { ...snapshots, usage };
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    const nextTurn = { ...lastTurn, context_window: 32000 };
    const data = { ...usageEvent.data, turn: nextTurn, turns: 3, context_window: 64000 };
    transport.event("chat.usage", data, 1, meta.request_id);
    const nextUsage = { last_turn: nextTurn, cumulative: { ...cumulative, context_window: 64000 }, turns: 3 };
    expect(sdk.getState().timelines.conv?.usage).toEqual(nextUsage);
    transport.event("chat.usage", usageEvent.data, 2, meta.request_id);
    expect(sdk.getState().timelines.conv?.usage).toEqual(nextUsage);
    await sdk.conversations.select("conv");
    expect(sdk.getState().timelines.conv?.usage).toEqual(nextUsage);

    transport.event("chat.usage", { ...data, turn: lastTurn, turns: 4 }, 3, meta.request_id);
    expect(sdk.getState().timelines.conv?.usage?.last_turn.context_window).toBe(64000);
  });

  it("reloads projects after mutations and removes only the deleted project's associations", async () => {
    const { sdk, transport } = setup();
    const another = { ...project, id: "other" };
    const updated = { ...project, name: "Updated" };
    let projects = [project, another];
    transport.overrides.set("face.project.list", call => transport.result(call, { projects }));
    transport.overrides.set("face.project.upsert", call => {
      projects = [updated, another];
      transport.result(call, updated);
    });
    transport.overrides.set("face.project.delete", call => {
      projects = [another];
      transport.result(call, {});
    });
    transport.overrides.set("face.conversation.list", call => transport.result(call, {
      conversations: [{ ...conversation, project_id: project.id }, { ...conversation, conversation_id: "other", project_id: another.id }],
    }));
    transport.snapshot = { ...snapshots, project_id: project.id };
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    await expect(sdk.projects.refresh()).resolves.toEqual([project, another]);
    await expect(sdk.projects.upsert({ id: project.id, name: updated.name, workspaces: project.workspaces })).resolves.toEqual(updated);
    expect(sdk.getState().projects).toEqual([updated, another]);
    await sdk.projects.delete(project.id);
    expect(sdk.getState().projects).toEqual([another]);
    expect(sdk.getState().conversations.map(c => c.project_id)).toEqual([undefined, another.id]);
    expect(sdk.getState().conversationSettings.conv).toEqual(baseSettings);
  });

  it("sends project IDs on explicit and draft conversation creation and applies draft mode before Chat", async () => {
    const { sdk, transport } = setup();
    await sdk.connect(credentials);
    await expect(sdk.conversations.create({ name: "Named", activeHandId: "node", projectId: project.id }))
      .resolves.toMatchObject({ project_id: project.id });
    expect(transport.last("face.conversation.create").payload).toMatchObject({
      name: "Named", active_hand_id: "node", project_id: project.id,
    });
    expect(sdk.getState().conversations[0]?.project_id).toBe(project.id);
    transport.overrides.set("face.conversation.settings.set", call =>
      transport.result(call, { ...baseSettings, mode: "strict", project_id: project.id }));

    const sent = sdk.chat.send("Question", { projectId: project.id, settings: { mode: "strict" } });
    await vi.waitFor(() => expect(transport.last("face.chat").payload.conversation_id).toBe("conv"));
    expect(transport.last("face.conversation.create").payload.project_id).toBe(project.id);
    expect(transport.last("face.conversation.settings.set").payload.mode).toBe("strict");
    expect(sdk.getState().conversations[0]).toMatchObject({ project_id: project.id, mode: "strict" });
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id" });
    await expect(sent).resolves.toMatchObject({ status: "succeeded" });
  });

  it("syncs settings updates and clears associations when Mind omits a cleared project ID", async () => {
    const { sdk, transport } = setup();
    await sdk.connect(credentials);
    transport.overrides.set("face.conversation.settings.set", call =>
      transport.result(call, { ...baseSettings, mode: call.payload.mode, project_id: call.payload.project_id || undefined }));
    await sdk.models.setConversationSettings("conv", { mode: "review", project_id: project.id });
    expect(sdk.getState().conversations[0]).toMatchObject({ mode: "review", project_id: project.id });
    expect(sdk.getState().conversationSettings.conv).toEqual({ ...baseSettings, mode: "review", project_id: project.id });
    const cleared = await sdk.models.setConversationSettings("conv", { project_id: "" });
    expect(cleared).not.toHaveProperty("project_id");
    expect(sdk.getState().conversations[0]?.mode).toBe("review");
    expect(sdk.getState().conversations[0]?.project_id).toBeUndefined();
    expect(sdk.getState().conversationSettings.conv).toEqual(baseSettings);
  });

  it("passes explicit empty or zero settings from Chat to the settings command", async () => {
    const { sdk, transport } = setup();
    transport.snapshot = { ...snapshots, project_id: project.id };
    transport.overrides.set("face.conversation.settings.set", call => transport.result(call, baseSettings));
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");

    const sent = sdk.chat.send("Question", { settings: { project_id: "", context_window: 0 } });
    await vi.waitFor(() => expect(transport.last("face.chat").payload.conversation_id).toBe("conv"));
    expect(transport.last("face.conversation.settings.set").payload).toMatchObject({ project_id: "", context_window: 0 });
    expect(sdk.getState().conversations[0]?.project_id).toBeUndefined();
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id" });
    await expect(sent).resolves.toMatchObject({ status: "succeeded" });
  });

  it("omits unnegotiated creation fields and rejects unnegotiated project settings", async () => {
    const { sdk, transport } = setup();
    transport.capFeatures = transport.capFeatures.filter(feature => feature !== F.Projects);
    await sdk.connect(credentials);
    await sdk.conversations.create({ projectId: project.id });
    expect(transport.last("face.conversation.create").payload).not.toHaveProperty("project_id");
    await expect(sdk.models.setConversationSettings("conv", { project_id: "" })).rejects.toMatchObject({ code: "feature_unavailable" });
    expect(transport.sent.some(call => call.type === "face.conversation.settings.set")).toBe(false);
  });

  it("permits reads with session-read scope and gates workspace and project mutations", async () => {
    const { sdk, transport } = setup();
    transport.scopes = ["face:sessions:read"];
    await sdk.connect(credentials);
    await expect(sdk.settings.refresh()).resolves.toEqual({ default_mode: "normal", can_manage: false });
    await expect(sdk.projects.refresh()).resolves.toEqual([]);
    await expect(sdk.settings.update("strict")).rejects.toMatchObject({ code: "not_permitted" });
    await expect(sdk.settings.update({ review_model_id: "review-model" })).rejects.toMatchObject({ code: "not_permitted" });
    await expect(sdk.projects.upsert({ name: "Project", workspaces: [] })).rejects.toMatchObject({ code: "not_permitted" });
    await expect(sdk.projects.delete(project.id)).rejects.toMatchObject({ code: "not_permitted" });
    await expect(sdk.conversations.create()).rejects.toMatchObject({ code: "not_permitted" });
    expect(transport.sent.some(call => ["face.settings.set", "face.project.upsert", "face.project.delete", "face.conversation.create"]
      .includes(call.type))).toBe(false);
  });

  it("reads workspace settings with chat scope and updates the stored default with manage scope", async () => {
    const { sdk, transport } = setup();
    transport.scopes = ["face:chat", "face:models:manage"];
    await sdk.connect(credentials);
    expect(sdk.getState().workspaceSettings).toEqual({ default_mode: "normal", can_manage: true });
    await expect(sdk.settings.update("yolo")).resolves.toEqual({ default_mode: "yolo", can_manage: true });
    expect(transport.last("face.settings.set").payload.default_mode).toBe("yolo");
    expect(sdk.getState().workspaceSettings?.default_mode).toBe("yolo");
    await expect(sdk.projects.refresh()).rejects.toMatchObject({ code: "not_permitted" });
    transport.event("chat.usage", usageEvent.data, 1, meta.request_id);
    expect(sdk.getState().timelines.conv?.usage).toBeUndefined();

    transport.scopes = ["face:models:manage"];
    transport.disconnect();
    await vi.waitFor(() => expect(sdk.getState().mindStatus).toBe("ready"));
    expect(sdk.getState().workspaceSettings).toBeUndefined();
    await expect(sdk.settings.refresh()).rejects.toMatchObject({ code: "not_permitted" });
  });

  it("applies partial workspace settings patches and synchronizes the review model on refresh and reset", async () => {
    const { sdk, transport } = setup();
    transport.scopes = ["face:sessions:read", "face:models:manage"];
    transport.workspaceSettings = { default_mode: "review", review_model_id: "previous-model" };
    await sdk.connect(credentials);
    expect(sdk.getState().workspaceSettings).toEqual({ default_mode: "review", review_model_id: "previous-model", can_manage: true });

    const pinned = { default_mode: "review", review_model_id: "review-model", can_manage: true };
    await expect(sdk.settings.update({ review_model_id: "review-model" })).resolves.toEqual(pinned);
    expect(transport.last("face.settings.set").payload).toEqual({ request_id: expect.any(String), review_model_id: "review-model" });
    expect(sdk.getState().workspaceSettings).toEqual(pinned);

    await expect(sdk.settings.update("strict")).resolves.toEqual({ ...pinned, default_mode: "strict" });
    expect(transport.last("face.settings.set").payload).toEqual({ request_id: expect.any(String), default_mode: "strict" });
    await expect(sdk.settings.update({ default_mode: "normal", review_model_id: "other-model" })).resolves.toEqual({
      ...pinned, default_mode: "normal", review_model_id: "other-model",
    });

    transport.workspaceSettings = { ...transport.workspaceSettings, review_model_id: "external-model" };
    const refreshed = { default_mode: "normal", review_model_id: "external-model", can_manage: true };
    await expect(sdk.settings.refresh()).resolves.toEqual(refreshed);
    expect(sdk.getState().workspaceSettings).toEqual(refreshed);

    const reset = { default_mode: "normal", can_manage: true };
    await expect(sdk.settings.update({ review_model_id: "" })).resolves.toEqual(reset);
    expect(transport.last("face.settings.set").payload).toEqual({ request_id: expect.any(String), review_model_id: "" });
    expect(sdk.getState().workspaceSettings).toEqual(reset);
    await expect(sdk.settings.refresh()).resolves.toEqual(reset);

    const sent = transport.sent.length;
    await expect(sdk.settings.update({})).rejects.toMatchObject({ code: "invalid_command" });
    await expect(sdk.settings.update({ review_model_id: " invalid" })).rejects.toMatchObject({ code: "invalid_command" });
    expect(transport.sent).toHaveLength(sent);
    expect(sdk.getState().workspaceSettings).toEqual(reset);
  });
});
