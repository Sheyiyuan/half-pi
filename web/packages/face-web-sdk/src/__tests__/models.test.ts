import { afterEach, describe, expect, it, vi } from "vitest";
import {
  commandPath, createFaceWebSDK, FaceFeature as F, validateCommand, validateResultData, validateServerMessage,
  type FaceModelListResult, type FaceModelView, type FaceProviderModelsResult, type FaceProviderView, type FaceWebSDK,
} from "../index.js";
import { reduce } from "../stores/reducer.js";
import { emptyTimeline, initialState, put } from "../stores/state.js";
import { MockMindTransport, snapshots, time } from "./mock.js";

const credentials = { serverUrl: "https://mind.example:15707", token: "b".repeat(32) };
const provider: FaceProviderView = { name: "desk", adapter: "deepseek", base_url: "https://api.deepseek.com/v1", api_key_set: true, updated_at: time };
const model: FaceModelView = {
  id: "reasoner", name: "Reasoner", provider: provider.name, capabilities: ["chat"], context_window: 131072,
  max_tokens: 4096, temperature: 0.6, supports_reasoning: true, reasoning_levels: ["low", "high"], is_default: true,
};
const initialCatalog: FaceModelListResult = { providers: [provider], models: [model], default_model_id: model.id, can_manage: true };
const discovery: FaceProviderModelsResult = { provider: provider.name, models: [{
  id: "latest-reasoner", name: "latest-reasoner", display_name: "Latest Reasoner", provider: provider.name,
  context_window: 131072, max_tokens: 4096, context_window_options: [65536, 131072], long_context_threshold: 65536,
  supports_reasoning: true, reasoning_levels: ["low", "high"], default_reasoning_effort: "high", already_configured: false,
}] };
const clients: FaceWebSDK[] = [];
const eventually = (assertion: () => void) => vi.waitFor(assertion, { interval: 2, timeout: 1000 });

afterEach(() => {
  for (const sdk of clients.splice(0)) sdk.dispose();
  vi.restoreAllMocks();
});

function setup(catalog = initialCatalog) {
  const transport = new MockMindTransport();
  transport.capFeatures.push(F.Models, F.ChatThinking);
  transport.scopes.push("face:models:manage");
  transport.overrides.set("face.model.list", call => transport.result(call, catalog));
  let id = 0;
  const sdk = createFaceWebSDK({
    transport, randomId: () => `id-${++id}`,
    commandTimeoutMs: 500, chatTimeoutMs: 1500, reconnectMinMs: 2, reconnectMaxMs: 8,
  });
  clients.push(sdk);
  return { transport, sdk };
}

describe("Batch 2B protocol", () => {
  it("validates feature-dependent capability limits", () => {
    const { transport } = setup();
    const thinking = transport.capabilities();
    expect(thinking.limits).toMatchObject({ max_chat_stream_bytes: 2621440, max_chat_stream_chunks: 4096 });
    expect(validateResultData("capabilities.get", thinking)).toBe(true);
    transport.capFeatures = transport.capFeatures.filter(feature => feature !== F.ChatThinking);
    const legacy = transport.capabilities();
    expect(legacy.limits).toMatchObject({ max_chat_stream_bytes: 2097152, max_chat_stream_chunks: 2048 });
    expect(validateResultData("capabilities.get", legacy)).toBe(true);
    expect(validateResultData("capabilities.get", { ...thinking, limits: legacy.limits })).toBe(false);
    expect(validateResultData("capabilities.get", { ...legacy, limits: thinking.limits })).toBe(false);
  });

  it("validates model settings resets, UTF-8 labels, URL syntax, key operations and reasoning levels", () => {
    expect(commandPath("face.model.default.set")).toBe("model/default/set");
    expect(commandPath("face.conversation.settings.set")).toBe("conversation/settings/set");
    const meta = { request_id: "req", conversation_id: "conv" };
    expect(validateCommand("face.conversation.settings.set", meta)).toBe(false);
    expect(validateCommand("face.conversation.settings.set", { ...meta, model_id: "", reasoning_effort: "", context_window: 0 })).toBe(true);
    expect(validateCommand("face.conversation.settings.set", { ...meta, reasoning_effort: "extreme" })).toBe(false);
    expect(validateCommand("face.conversation.settings.set", { ...meta, model_id: " model" })).toBe(false);
    const upsert = { request_id: "req", name: provider.name, adapter: provider.adapter, base_url: provider.base_url };
    expect(validateCommand("face.provider.upsert", { ...upsert, api_key: "write-only" })).toBe(true);
    expect(validateCommand("face.provider.upsert", { ...upsert, api_key: "", clear_api_key: true })).toBe(true);
    expect(validateCommand("face.provider.upsert", { ...upsert, api_key: "write-only", clear_api_key: true })).toBe(false);
    expect(validateCommand("face.provider.upsert", { ...upsert, api_key: " 好" })).toBe(false);
    expect(validateCommand("face.provider.upsert", { ...upsert, api_key: "好".repeat(2731) })).toBe(false);
    for (const base_url of ["https://example.test?", "https://example.test/#", "https://@example.test", "https:/example.test", "ftp://example.test"]) {
      expect(validateCommand("face.provider.upsert", { ...upsert, base_url })).toBe(false);
    }
    expect(validateCommand("face.provider.upsert", { ...upsert, base_url: "http://[fe80::1%25eth0]:8181/v1" })).toBe(true);
    expect(validateCommand("face.provider.upsert", { ...upsert, base_url: "https://模型.example/v1" })).toBe(true);
    const modelInput = { request_id: "req", id: "m", name: "Model", provider: "desk", supports_reasoning: true, reasoning_levels: ["high"] };
    expect(validateCommand("face.model.upsert", modelInput)).toBe(true);
    expect(validateCommand("face.model.upsert", { ...modelInput, id: "好".repeat(86) })).toBe(false);
    expect(validateCommand("face.model.upsert", { ...modelInput, temperature: 1e39 })).toBe(false);
    expect(validateCommand("face.model.upsert", { ...modelInput, capabilities: Array(65).fill("chat") })).toBe(false);
    expect(validateCommand("face.model.upsert", { ...modelInput, reasoning_levels: ["high", "high"] })).toBe(false);
    expect(validateCommand("face.model.upsert", { ...modelInput, supports_reasoning: false })).toBe(false);
  });

  it("validates default reasoning and context tiers in commands and model results", () => {
    const view = { ...model, reasoning_levels: ["high", "max"], default_reasoning_effort: "max",
      context_window_options: [131072, 32768] };
    const { is_default: _, ...fields } = view;
    const command = { request_id: "req", ...fields };
    expect(validateCommand("face.model.upsert", command)).toBe(true);
    expect(validateResultData("model.upsert", view)).toBe(true);
    expect(validateResultData("model.list", { ...initialCatalog, models: [view] })).toBe(true);
    expect(validateCommand("face.conversation.settings.set", {
      request_id: "req", conversation_id: "conv", reasoning_effort: "max",
    })).toBe(true);
    for (const patch of [
      { default_reasoning_effort: "extreme" },
      { default_reasoning_effort: null },
      { context_window_options: null },
      { reasoning_levels: ["high"] },
      { reasoning_levels: [], supports_reasoning: false },
      { context_window_options: [32768, 32768] },
      { context_window_options: [0] },
      { context_window_options: [1.5] },
      { context_window_options: [131073] },
      { context_window_options: Array.from({ length: 17 }, (_, i) => i + 1) },
    ]) {
      expect(validateCommand("face.model.upsert", { ...command, ...patch })).toBe(false);
      expect(validateResultData("model.upsert", { ...view, ...patch })).toBe(false);
      expect(validateResultData("model.list", { ...initialCatalog, models: [{ ...view, ...patch }] })).toBe(false);
    }
    expect(validateResultData("model.upsert", {
      ...view, context_window: 0, reasoning_levels: [],
    })).toBe(true);
  });

  it("rejects leaked keys, inconsistent defaults, nonempty deletes and oversized test results", () => {
    expect(validateResultData("model.list", initialCatalog)).toBe(true);
    expect(validateResultData("model.list", { ...initialCatalog, providers: [{ ...provider, api_key: "secret" }] })).toBe(false);
    expect(validateResultData("model.list", { ...initialCatalog, default_model_id: "missing" })).toBe(false);
    expect(validateResultData("model.list", { ...initialCatalog, models: [model, { ...model, id: "also-default" }] })).toBe(false);
    expect(validateResultData("provider.upsert", { ...provider, adapter: "scripted" })).toBe(true);
    expect(validateResultData("provider.upsert", { ...provider, api_key: "secret" })).toBe(false);
    expect(validateResultData("provider.test", { latency_ms: 55, ok: false, message: "好".repeat(342) })).toBe(false);
    expect(validateResultData("provider.delete", {})).toBe(true);
    expect(validateResultData("model.delete", null)).toBe(false);
    expect(validateResultData("model.delete", { id: "m" })).toBe(false);
  });

  it("strictly validates the provider discovery command and its result", () => {
    const command = { request_id: "req", name: provider.name };
    expect(commandPath("face.provider.models")).toBe("provider/models");
    expect(validateCommand("face.provider.models", command)).toBe(true);
    expect(validateCommand("face.provider.models", { ...command, name: " desk" })).toBe(false);
    expect(validateCommand("face.provider.models", { name: provider.name })).toBe(false);
    expect(validateCommand("face.provider.models", { ...command, api_key: "secret" })).toBe(false);
    expect(validateServerMessage("face.accepted", { request_id: "req", operation: "provider.models" })).toBe(true);
    expect(validateResultData("provider.models", discovery)).toBe(true);
    expect(validateResultData("provider.models", { ...discovery, models: [] })).toBe(true);
    expect(validateResultData("provider.models", { ...discovery, models: null })).toBe(false);
    expect(validateResultData("provider.models", { ...discovery, provider: "other" })).toBe(false);
    const latest = discovery.models[0]!;
    expect(validateResultData("provider.models", { ...discovery, models: [latest, latest] })).toBe(false);
    expect(validateResultData("provider.models", { ...discovery, models: Array.from({ length: 201 }, (_, i) => ({ ...latest, id: `model-${i}` })) })).toBe(false);
    for (const patch of [
      { display_name: "\t" }, { reasoning_levels: ["extreme"] }, { reasoning_levels: ["high", "high"] },
      { reasoning_levels: ["low"] }, { long_context_threshold: -1 }, { already_configured: "true" },
    ]) expect(validateResultData("provider.models", { ...discovery, models: [{ ...latest, ...patch }] })).toBe(false);
  });

  it("validates thinking delta, resume and history limits in UTF-8 bytes", () => {
    const delta = { conversation_id: "conv", request_id: "chat", response_index: 1, seq: 4096, offset: 131068, delta: "𠮷", kind: "thinking" };
    expect(validateServerMessage("face.chat.delta", delta)).toBe(true);
    expect(validateServerMessage("face.chat.delta", { ...delta, offset: 131069 })).toBe(false);
    expect(validateServerMessage("face.chat.delta", { ...delta, seq: 4097 })).toBe(false);
    expect(validateServerMessage("face.chat.delta", { ...delta, kind: "", offset: 2097148 })).toBe(true);
    const end = { conversation_id: "conv", request_id: "chat", last_seq: 4096, response_count: 1, complete: true, status: "succeeded" };
    expect(validateServerMessage("face.chat.stream.end", end)).toBe(true);
    expect(validateServerMessage("face.chat.stream.end", { ...end, last_seq: 4097 })).toBe(false);
    const reasoning = "𠮷".repeat(32768);
    const responses = Array.from({ length: 4 }, (_, i) => ({ response_index: i + 1, content: "", thinking: reasoning, complete: false }));
    const resume = { target_request_id: "chat", responses, last_seq: 4096, terminal: false };
    expect(validateResultData("chat.stream.get", resume)).toBe(true);
    expect(validateResultData("chat.stream.get", { ...resume, last_seq: 4097 })).toBe(false);
    expect(validateResultData("chat.stream.get", { ...resume, responses: [...responses, { ...responses[0], response_index: 5, thinking: "a" }] })).toBe(false);
    expect(validateResultData("chat.stream.get", { ...resume, responses: [{ ...responses[0], thinking: reasoning + "a" }] })).toBe(false);
    const message = { id: 1, seq: 1, role: "assistant", content: "Answer", reasoning_content: reasoning, created_at: time };
    expect(validateResultData("conversation.messages", { messages: [message], has_more: false })).toBe(true);
    expect(validateResultData("conversation.messages", { messages: [{ ...message, aborted: true }], has_more: false })).toBe(true);
    expect(validateResultData("conversation.messages", { messages: [{ id: 1, seq: 1, role: "user", content: "Hi", aborted: true, created_at: time }], has_more: false })).toBe(false);
    expect(validateResultData("conversation.messages", { messages: [{ ...message, role: "user" }], has_more: false })).toBe(false);
    expect(validateResultData("conversation.messages", { messages: [{ ...message, reasoning_content: reasoning + "a" }], has_more: false })).toBe(false);
    const snapshot = { ...snapshots, messages: [{ ...message, aborted: true }], model_id: "", reasoning_effort: "xhigh", context_window: 0 };
    expect(validateServerMessage("face.snapshot", { request_id: "req", snapshot })).toBe(true);
    expect(validateServerMessage("face.snapshot", { request_id: "req", snapshot: { ...snapshot, context_window: -1 } })).toBe(false);
  });
});

describe("Model catalog actions", () => {
  it("negotiates both opt-ins, queries the catalog during reconcile and clears it when unavailable", async () => {
    const { transport, sdk } = setup();
    await sdk.connect(credentials);
    expect(transport.last("face.capabilities.get").payload.accept_features).toEqual(expect.arrayContaining([F.Models, F.ChatThinking]));
    expect(sdk.getState().modelCatalog).toEqual(initialCatalog);
    transport.snapshot = { ...snapshots, model_id: model.id, reasoning_effort: "high", context_window: 65536 };
    await sdk.conversations.select("conv");
    expect(sdk.getState().conversationSettings.conv).toEqual({ model_id: model.id, reasoning_effort: "high", context_window: 65536 });

    transport.capFeatures = transport.capFeatures.filter(feature => feature !== F.Models && feature !== F.ChatThinking);
    transport.scopes = ["face:chat", "face:sessions:write"];
    transport.disconnect();
    expect(sdk.getState().modelCatalog).toBeUndefined();
    await eventually(() => expect(sdk.getState().mindStatus).toBe("ready"));
    expect(sdk.getState().modelCatalog).toBeUndefined();
    expect(sdk.getState().conversationSettings.conv).toBeUndefined();
    await expect(sdk.models.refresh()).rejects.toMatchObject({ code: "feature_unavailable" });
  });

  it("refreshes after all catalog mutations, tests a provider and applies current conversation settings", async () => {
    const { transport, sdk } = setup();
    await sdk.connect(credentials);
    const refreshes = () => transport.sent.filter(call => call.type === "face.model.list").length;
    await expect(sdk.models.refresh()).resolves.toEqual(initialCatalog);
    expect(refreshes()).toBe(2);
    transport.overrides.set("face.provider.upsert", call => transport.result(call, provider));
    transport.overrides.set("face.provider.test", call => transport.result(call, { ok: true, latency_ms: 43, message: "connected" }));
    transport.overrides.set("face.provider.delete", call => transport.result(call, {}));
    transport.overrides.set("face.model.upsert", call => transport.result(call, model));
    transport.overrides.set("face.model.default.set", call => transport.result(call, model));
    transport.overrides.set("face.model.delete", call => transport.result(call, {}));
    transport.overrides.set("face.conversation.settings.set", call =>
      transport.result(call, { model_id: "", reasoning_effort: "", context_window: 0 }));
    await expect(sdk.models.upsertProvider({
      name: provider.name, adapter: "deepseek", base_url: provider.base_url, api_key: "write-only",
    })).resolves.toEqual(provider);
    expect(transport.last("face.provider.upsert").payload.api_key).toBe("write-only");
    expect(JSON.stringify(sdk.getState())).not.toContain("write-only");
    expect(refreshes()).toBe(3);
    await expect(sdk.models.testProvider(provider.name, model.id)).resolves.toMatchObject({ ok: true, latency_ms: 43 });
    expect(transport.last("face.provider.test").payload.model_id).toBe(model.id);
    expect(refreshes()).toBe(3);
    await expect(sdk.models.upsertModel({ id: model.id, name: model.name, provider: model.provider })).resolves.toEqual(model);
    expect(refreshes()).toBe(4);
    await expect(sdk.models.setDefaultModel(model.id)).resolves.toEqual(model);
    expect(transport.last("face.model.default.set").payload.model_id).toBe(model.id);
    expect(refreshes()).toBe(5);
    await expect(sdk.models.deleteModel("unused")).resolves.toBeUndefined();
    expect(transport.last("face.model.delete").payload.id).toBe("unused");
    expect(refreshes()).toBe(6);
    await expect(sdk.models.deleteProvider("unused")).resolves.toBeUndefined();
    expect(transport.last("face.provider.delete").payload.name).toBe("unused");
    expect(refreshes()).toBe(7);
    const reset = { model_id: "", reasoning_effort: "", context_window: 0 } as const;
    await expect(sdk.models.setConversationSettings("conv", reset)).resolves.toEqual(reset);
    expect(transport.last("face.conversation.settings.set").payload).toMatchObject({ ...reset, conversation_id: "conv" });
    expect(sdk.getState().conversationSettings.conv).toEqual(reset);

    transport.overrides.set("face.model.delete", call => transport.fail(call, "conflict"));
    await expect(sdk.models.deleteModel(model.id)).rejects.toMatchObject({ code: "conflict" });
    expect(refreshes()).toBe(7);
    await sdk.disconnect();
    expect(sdk.getState().modelCatalog).toBeUndefined();
  });

  it("allows a read-only catalog and rejects provider probes without management scope", async () => {
    const { transport, sdk } = setup({ ...initialCatalog, can_manage: false });
    transport.scopes = ["face:sessions:read"];
    await sdk.connect(credentials);
    expect(await sdk.models.refresh()).toMatchObject({ can_manage: false });
    await expect(sdk.models.testProvider(provider.name)).rejects.toMatchObject({ code: "not_permitted" });
    await expect(sdk.models.setConversationSettings("conv", { model_id: "" })).rejects.toMatchObject({ code: "not_permitted" });
    expect(transport.sent.some(call => call.type === "face.provider.test" || call.type === "face.conversation.settings.set")).toBe(false);
  });

  it("discovers a provider's live models with permission and preserves the configured catalog", async () => {
    const { transport, sdk } = setup();
    await sdk.connect(credentials);
    transport.overrides.set("face.provider.models", call => transport.result(call, discovery));
    await expect(sdk.models.discoverProviderModels(provider.name)).resolves.toEqual(discovery);
    expect(transport.last("face.provider.models").payload).toEqual({ request_id: expect.any(String), name: provider.name });
    expect(sdk.getState().modelCatalog).toEqual(initialCatalog);
    expect(transport.sent.filter(call => call.type === "face.model.list")).toHaveLength(1);
  });

  it("rejects live discovery without management scope before dispatching a command", async () => {
    const { transport, sdk } = setup({ ...initialCatalog, can_manage: false });
    transport.scopes = ["face:sessions:read"];
    await sdk.connect(credentials);
    await expect(sdk.models.discoverProviderModels(provider.name)).rejects.toMatchObject({ code: "not_permitted" });
    expect(transport.sent.some(call => call.type === "face.provider.models")).toBe(false);
  });

  it("writes nondefault draft overrides after the first snapshot and before Chat", async () => {
    const { transport, sdk } = setup();
    await sdk.connect(credentials);
    const settings = { model_id: model.id, reasoning_effort: "high", context_window: 65536 };
    transport.overrides.set("face.conversation.settings.set", call => transport.result(call, settings));
    const sent = sdk.chat.send("First chat", { settings });
    await eventually(() => expect(transport.last("face.chat").payload.content).toBe("First chat"));
    expect(transport.sent.slice(-5).map(call => call.type)).toEqual([
      "face.conversation.create", "face.subscribe", "face.conversation.snapshot", "face.conversation.settings.set", "face.chat",
    ]);
    expect(transport.last("face.conversation.settings.set").payload).toMatchObject({ ...settings, conversation_id: "conv" });
    expect(sdk.getState().conversationSettings.conv).toEqual(settings);
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id" });
    await expect(sent).resolves.toMatchObject({ status: "succeeded" });
  });
});

describe("Thinking streams", () => {
  it("keeps independent channel offsets and timing across response boundaries", async () => {
    const { sdk, transport } = setup();
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    const sent = sdk.chat.send("Question");
    await eventually(() => expect(sdk.getState().timelines.conv?.stream?.chatId).toBe("chat-id"));
    const now = vi.spyOn(Date, "now").mockReturnValue(100);
    const delta = (seq: number, response_index: number, offset: number, kind: string, delta: string) =>
      transport.emit("face.chat.delta", { conversation_id: "conv", request_id: "chat-id", seq, response_index, offset, kind, delta });
    delta(1, 1, 0, "thinking", "𠮷甲");
    now.mockReturnValue(200);
    delta(2, 1, 0, "thinking", "𠮷"); // Fully overlapped at the start of the channel.
    delta(3, 1, 4, "thinking", "甲乙");
    expect(sdk.getState().timelines.conv?.stream).toMatchObject({
      lastSeq: 3, responses: [{ content: "", thinking: "𠮷甲乙" }], thinkingTiming: { 1: { startedAt: 100 } },
    });
    now.mockReturnValue(350);
    delta(4, 1, 0, "text", "Hello");
    delta(5, 1, 10, "thinking", "。");
    delta(6, 1, 5, "", "!");
    now.mockReturnValue(500);
    delta(7, 2, 0, "thinking", "Think again");
    now.mockReturnValue(850);
    delta(8, 3, 0, "text", "Answer");
    expect(sdk.getState().timelines.conv?.stream).toMatchObject({
      lastSeq: 8, responses: [
        { content: "Hello!", thinking: "𠮷甲乙。", complete: true }, { content: "", thinking: "Think again", complete: true },
        { content: "Answer", complete: false },
      ],
      thinkingTiming: { 1: { startedAt: 100, endedAt: 350 }, 2: { startedAt: 500, endedAt: 850 } },
    });
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id" });
    await sent;
  });

  it("recovers thinking with chat.stream.get and merges buffered UTF-8 overlap", async () => {
    const { sdk, transport } = setup();
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    const sent = sdk.chat.send("Question");
    await eventually(() => expect(sdk.getState().timelines.conv?.stream?.chatId).toBe("chat-id"));
    transport.overrides.set("face.chat.stream.get", call => transport.result(call, {
      target_request_id: "chat-id", last_seq: 1, terminal: false,
      responses: [{ response_index: 1, content: "A", thinking: "已思考", complete: false }],
    }));
    transport.emit("face.chat.delta", {
      conversation_id: "conv", request_id: "chat-id", response_index: 1, seq: 2, offset: 3, kind: "thinking", delta: "思考完毕",
    });
    await eventually(() => expect(sdk.getState().timelines.conv?.stream).toMatchObject({
      lastSeq: 2, gap: false, responses: [{ thinking: "已思考完毕", content: "A" }],
    }));
    expect(sdk.getState().timelines.conv?.stream?.thinkingTiming?.[1]).toEqual({ startedAt: expect.any(Number) });
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id" });
    await sent;
  });

  it("prevents streaming beyond the aggregate thinking budget", () => {
    const initial = initialState("tab", "draft");
    const reasoning = "𠮷".repeat(32768);
    const stream = {
      requestId: "chat", phase: "streaming", httpAccepted: true, cancelling: false, gap: false, lastSeq: 500,
      responses: Array.from({ length: 4 }, (_, i) => ({ response_index: i + 1, content: "", thinking: reasoning, complete: i < 3 })),
    } as const;
    const state = { ...initial, timelines: put(initial.timelines, "conv", { ...emptyTimeline(), stream }) };
    const next = reduce(state, { type: "delta", delta: {
      conversation_id: "conv", request_id: "chat", response_index: 5, seq: 501, offset: 0, kind: "thinking", delta: "a",
    } });
    expect(next.timelines.conv?.stream).toMatchObject({ gap: true, lastSeq: 500 });
    expect(next.timelines.conv?.stream?.responses).toHaveLength(4);
  });
});
