import { afterEach, describe, expect, it, vi } from "vitest";
import {
  commandPath, createFaceWebSDK, FaceFeature as F, MIND_ALWAYS_ON_FEATURES, sanitizeControlChars, TransportError,
  validateCommand, validateResultData, validateServerMessage, WEB_OPT_IN_FEATURES, type FaceWebSDK, type FaceWebSDKOptions, type CommandType,
} from "../index.js";
import { approval, digest, eventFeed, MockMindTransport, snapshots, time } from "./mock.js";

const credentials = {
  serverUrl: "https://mind.example:15707", token: "b".repeat(32),
};
const clients: FaceWebSDK[] = [];
afterEach(() => {
  for (const sdk of clients.splice(0)) sdk.dispose();
  vi.useRealTimers();
});
const eventually = (assert: () => void) => vi.waitFor(assert, { interval: 2, timeout: 1000 });
const makeSDK = (options: FaceWebSDKOptions) => {
  let n = 0;
  const sdk = createFaceWebSDK({
    randomId: () => "id-" + ++n, commandTimeoutMs: 250, chatTimeoutMs: 1000, reconnectMinMs: 1, reconnectMaxMs: 8,
    ...options,
  });
  clients.push(sdk);
  return sdk;
};
const auth = async (transport = new MockMindTransport()) => {
  const sdk = makeSDK({ transport });
  await sdk.connect(credentials);
  expect(sdk.getState().mindStatus).toBe("ready");
  return { sdk, transport };
};

async function reconnect(sdk: FaceWebSDK, transport: MockMindTransport): Promise<void> {
  const count = transport.streams.length;
  transport.disconnect();
  expect(sdk.getState().browserStatus).toBe("reconnecting");
  await eventually(() => expect(transport.streams).toHaveLength(count + 1));
  await eventually(() => expect(sdk.getState().mindStatus).toBe("ready"));
}

function mindHTTP() {
  const domain = new MockMindTransport();
  const getSignals: AbortSignal[] = [];
  const getFailures: number[] = [];
  const postFailures: number[] = [];
  const feeds = new Map<string, { feed: ReturnType<typeof eventFeed>; domain: MockMindTransport }>();
  const fetch: typeof globalThis.fetch = async (url, init) => {
    if (init?.method === "GET") {
      const signal = init.signal!;
      getSignals.push(signal);
      const failure = getFailures.shift();
      if (failure) return new Response(null, { status: failure });
      const sessionId = "session-" + getSignals.length;
      const peer = feeds.size === 0 ? domain : new MockMindTransport();
      const feed = eventFeed(sessionId, peer.registeredLabel);
      feeds.set(sessionId, { feed, domain: peer });
      signal.addEventListener("abort", () => feeds.delete(sessionId), { once: true });
      await peer.openEvents({ onEvent: feed.frame, onError: () => {} });
      return feed.response;
    }
    const failure = postFailures.shift();
    if (failure) return new Response(null, { status: failure });
    const sessionId = new Headers(init?.headers).get("Half-Pi-Session-ID");
    const peer = sessionId && feeds.get(sessionId);
    if (!peer) return new Response(null, { status: 401 });
    const type = ("face." + new URL(String(url)).pathname.slice("/api/v1/".length).replaceAll("/", ".")) as CommandType;
    await peer.domain.send(type, JSON.parse(String(init?.body)));
    return new Response(null, { status: 202 });
  };
  return { fetch, domain, feeds, getSignals, getFailures, postFailures, drop: () => feeds.values().next().value?.feed.end() };
}

const message = (seq: number, content: string) => ({ id: seq, seq, content, role: "assistant", created_at: time });

describe("Face protocol validation", () => {
  it("matches command paths, structured payloads, errors and UTF-8 limits", () => {
    expect(commandPath("face.conversation.tool_history")).toBe("conversation/tool_history");
    expect(commandPath("face.conversation.compact.status")).toBe("conversation/compact/status");
    expect(() => commandPath("face.chat.delta")).toThrow(TypeError);
    const event = {
      conversation_id: "conv", request_id: "chat-id", response_index: 1, seq: 1, offset: 0, delta: "你好",
    };
    expect(validateServerMessage("face.chat.delta", event)).toBe(true);
    expect(validateServerMessage("face.chat.delta", { ...event, seq: 0 })).toBe(false);
    expect(validateServerMessage("face.chat.delta", { ...event, chat_id: "not a wire field" })).toBe(false);
    expect(validateServerMessage("face.chat.delta", { ...event, delta: "好".repeat(1366) })).toBe(false);
    expect(validateServerMessage("face.error", { code: "conflict", message: "invalid", retryable: false })).toBe(true);
    expect(validateResultData("chat.receipt.get", { target_request_id: "req", state: "committed_terminal" })).toBe(false);
    expect(validateResultData("conversation.messages", { messages: [message(2, "b"), message(1, "a")], has_more: false })).toBe(false);
    expect(validateResultData("task.log", { task_id: "task", offset: 0, next_offset: 1, data: "YQ==", data_bytes: 1, digest, eof: false, truncated: false })).toBe(true);
    expect(validateResultData("task.log", { task_id: "task", offset: 0, next_offset: 2, data: "YQ==", data_bytes: 1, digest, eof: false, truncated: false })).toBe(false);
    expect(sanitizeControlChars("x\x1b[31m\x00\x7f\x9b\n\r\t")).toBe("x[31m\n\r\t");
  });

  it("validates approval target_node on approval.requested events and snapshots", () => {
    const baseEvent = {
      type: "approval.requested", event_seq: 1, conversation_id: "conv", request_id: "chat-id",
      timestamp: time, message: "Approval requested", level: "info", source: "mind",
    };
    const validWithTarget = { ...approval, run_id: "run-1", target_node: "hand-a" };
    expect(validateServerMessage("face.event", { ...baseEvent, data: validWithTarget })).toBe(true);
    expect(validateServerMessage("face.snapshot", {
      request_id: "snap-1", snapshot: { ...snapshots, pending_approvals: [validWithTarget] },
    })).toBe(true);
    // Rejects target_node without run_id.
    expect(validateServerMessage("face.event", {
      ...baseEvent, data: { ...approval, target_node: "hand-a" },
    })).toBe(false);
    // Rejects target_node combined with delegation.
    expect(validateServerMessage("face.event", {
      ...baseEvent, data: {
        ...validWithTarget,
        delegation: { delegation_id: "del-1", hand_id: "hand-a", step: 1, policy_version: "v1" },
      },
    })).toBe(false);
    // Rejects blank, control-character, or oversized target_node.
    expect(validateServerMessage("face.event", {
      ...baseEvent, data: { ...validWithTarget, target_node: "   " },
    })).toBe(false);
    expect(validateServerMessage("face.event", {
      ...baseEvent, data: { ...validWithTarget, target_node: "hand\x00a" },
    })).toBe(false);
    expect(validateServerMessage("face.event", {
      ...baseEvent, data: { ...validWithTarget, target_node: "h".repeat(513) },
    })).toBe(false);
  });

  it("validates optional HandSummary.sandbox on hand.list and hand.get results", () => {
    const baseHand = {
      hand_id: "hand-1", hostname: "linux-box", os: "linux", arch: "amd64", work_dir: "/work", connected: true,
    };
    const workspaceWrite = { mode: "workspace-write", backend: "bwrap", allow_network: true, available: true };
    const readOnlyOffline = { mode: "read-only", backend: "seatbelt", allow_network: false, available: true };
    const unavailable = { mode: "danger-full-access", backend: "none", allow_network: true, available: false };

    expect(validateResultData("hand.list", { hands: [baseHand] })).toBe(true);
    expect(validateResultData("hand.list", {
      hands: [
        { ...baseHand, sandbox: workspaceWrite },
        { ...baseHand, hand_id: "hand-2", sandbox: readOnlyOffline },
        { ...baseHand, hand_id: "hand-3", sandbox: unavailable },
      ],
    })).toBe(true);
    expect(validateResultData("hand.get", { hand: { ...baseHand, sandbox: workspaceWrite } })).toBe(true);

    // Rejects invalid mode, invalid backend, wrong field types, and unknown properties.
    expect(validateResultData("hand.get", {
      hand: { ...baseHand, sandbox: { ...workspaceWrite, mode: "bogus" } },
    })).toBe(false);
    expect(validateResultData("hand.get", {
      hand: { ...baseHand, sandbox: { ...workspaceWrite, backend: "docker" } },
    })).toBe(false);
    expect(validateResultData("hand.list", {
      hands: [{ ...baseHand, sandbox: { mode: "workspace-write", backend: "bwrap", allow_network: "yes", available: true } }],
    })).toBe(false);
    expect(validateResultData("hand.list", {
      hands: [{ ...baseHand, sandbox: { ...workspaceWrite, extra: 1 } }],
    })).toBe(false);
  });

  it("isolates malformed nested results and never stores raw diagnostics", async () => {
    const { sdk, transport } = await auth();
    transport.overrides.set("face.hand.list", call => {
      transport.result(call, { conversations: [], token: credentials.token });
      transport.result(call, { hands: [] });
    });
    const hands = await sdk.hands.list();
    expect(hands).toEqual([]);
    const before = sdk.getState();
    transport.emit(credentials.token, { secret: "secret value" });
    transport.emit("face.event", { message: credentials.token });
    const state = sdk.getState();
    expect(state).not.toBe(before);
    expect(state.diagnostics).toEqual(expect.arrayContaining([
      expect.objectContaining({ type: "face.result", code: "invalid_correlation", count: 1 }),
      expect.objectContaining({ type: "unknown", code: "invalid_payload", count: 1 }),
      expect.objectContaining({ type: "face.event", code: "invalid_payload", count: 1 }),
    ]));
    expect(JSON.stringify(state)).not.toContain(credentials.token);
    expect(JSON.stringify(state)).not.toContain("secret value");
    expect(Object.isFrozen(state.diagnostics)).toBe(true);
  });

  it("cleans up a timed-out command and ignores its late result", async () => {
    const { sdk, transport } = await auth();
    transport.overrides.set("face.hand.list", () => {});
    await expect(sdk.hands.list()).rejects.toMatchObject({ code: "command_timeout" });
    const expired = transport.last("face.hand.list");
    transport.overrides.delete("face.hand.list");
    await expect(sdk.hands.list()).resolves.toEqual([]);
    const before = sdk.getState();
    transport.result(expired, { hands: [] });
    expect(sdk.getState()).toBe(before);
  });
});

describe("connection reconciliation", () => {
  it("negotiates only opt-in features and forces summary mode for observers", async () => {
    const transport = new MockMindTransport();
    transport.profile = "observer";
    const { sdk } = await auth(transport);
    const requested = transport.last("face.capabilities.get").payload.accept_features;
    expect(requested).toEqual(WEB_OPT_IN_FEATURES);
    expect(requested).toEqual(expect.arrayContaining([F.ChatAbortRetention, F.HandSandbox]));
    for (const feature of MIND_ALWAYS_ON_FEATURES) expect(requested).not.toContain(feature);
    expect(sdk.getState().capabilities?.features).toEqual(expect.arrayContaining([...MIND_ALWAYS_ON_FEATURES]));
    expect(transport.last("face.subscribe").payload.detail_mode).toBe("summary");
    const listener = vi.fn();
    expect(sdk.getState()).toBe(sdk.getState());
    const stop = sdk.subscribe(listener);
    sdk.chat.updateDraft("draft");
    expect(listener).toHaveBeenCalledTimes(1);
    stop();
    sdk.chat.updateDraft("draft 2");
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it("scrubs cached tool and approval details against narrowed permissions", async () => {
    const { sdk, transport } = await auth();
    const history = {
      request_id: "chat-id", ordinal: 1, tool: "exec_command", detail_mode: "transparent", args_digest: digest,
      args_bytes: 4, projection_version: "tool-display.v1", args: approval.args,
      success: false, complete: false, created_at: time,
    };
    transport.snapshot = { ...snapshots, pending_approvals: [approval], tool_history: [history] };
    await sdk.conversations.select("conv");
    sdk.chat.updateDraft("still here");
    expect(JSON.stringify(sdk.getState())).toContain("private detail");
    transport.profile = "observer";
    transport.scopes = transport.scopes.filter(s => s !== "face:approve");
    await reconnect(sdk, transport);
    expect(sdk.getState().detailMode).toBe("summary");
    expect(Object.keys(sdk.getState().approvals)).toHaveLength(0);
    expect(JSON.stringify(sdk.getState())).not.toContain("private detail");
    expect(sdk.getState().drafts.conv?.text).toBe("still here");
    expect(sdk.getState().timelines.conv?.toolHistory[0]?.tool).toBe("exec_command");
  });

  it("fences old stream callbacks and HTTP replies across reconnect", async () => {
    const { sdk, transport } = await auth();
    await sdk.conversations.select("conv");
    transport.overrides.set("face.hand.get", () => {});
    const pending = sdk.hands.get("old");
    const rejected = expect(pending).rejects.toMatchObject({ code: "disconnected" });
    await eventually(() => expect(transport.last("face.hand.get")).toBeTruthy());
    const oldCall = transport.last("face.hand.get");
    const generation = sdk.getState().connectionGeneration;
    await reconnect(sdk, transport);
    await rejected;
    expect(sdk.getState().connectionGeneration).toBeGreaterThan(generation);
    const clean = sdk.getState();
    transport.emit("face.result", { request_id: oldCall.payload.request_id, status: "succeeded", data: {
      hand: { hand_id: "old", hostname: "test", os: "linux", arch: "amd64", connected: true },
    } }, 0);
    transport.emit("face.chat.delta", {
      conversation_id: "conv", request_id: "chat-id", seq: 1, response_index: 1, offset: 0, delta: "stale",
    }, 0);
    transport.emit("face.error", { code: "unauthorized", message: "old stream", retryable: false }, 0);
    expect(sdk.getState()).toBe(clean);
  });

  it("replays events after the snapshot acceptance using connection sequence numbers", async () => {
    const { sdk, transport } = await auth();
    transport.overrides.set("face.conversation.snapshot", call => {
      transport.event("approval.requested", approval, 4, "chat-id");
      transport.accept(call, { snapshot_version: 999 });
      transport.event("approval.requested", { ...approval, approval_id: "late" }, 5, "chat-id");
      transport.emit("face.snapshot", { request_id: call.payload.request_id, snapshot: transport.snapshot });
    });
    await sdk.conversations.select("conv");
    expect(sdk.getState().approvals.approval).toBeUndefined();
    expect(sdk.getState().approvals.late?.request?.approval_id).toBe("late");
  });

  it.each(["principal drift", "registered client drift", "invalidation"] as const)("wipes all retained state on %s", async cause => {
    const { sdk, transport } = await auth();
    await sdk.conversations.select("conv");
    sdk.chat.updateDraft("sensitive draft");
    if (cause === "principal drift") {
      transport.principal = "different";
      transport.disconnect();
    } else if (cause === "registered client drift") {
      transport.registeredLabel = "different";
      transport.disconnect();
    } else transport.emit("face.error", { code: "unauthorized", message: "revoked", retryable: false });
    await eventually(() => expect(sdk.getState().authenticated).toBe(false));
    expect(sdk.getState().capabilities).toBeUndefined();
    expect(sdk.getState().conversations).toEqual([]);
    expect(Object.keys(sdk.getState().drafts)).toHaveLength(0);
    expect(Object.keys(sdk.getState().timelines)).toHaveLength(0);
    expect(transport.streams.at(-1)?.closed).toBe(true);
    expect(transport.hasCredentials).toBe(false);
  });

  it("uses the SSE registration label before requesting capabilities", async () => {
    const mind = mindHTTP();
    mind.domain.registeredLabel = "server-label";
    const sdk = makeSDK({ fetch: mind.fetch });
    mind.domain.overrides.set("face.capabilities.get", call => {
      expect(sdk.getState().label).toBe("server-label");
      mind.domain.result(call, mind.domain.capabilities());
    });
    await expect(sdk.connect(credentials)).resolves.toMatchObject({ authenticated: true, label: "server-label", principalId: "principal" });
    expect(sdk.getState()).toMatchObject({ label: "server-label", mindStatus: "ready" });
  });

  it("rejects a replaced login without applying its late 401 to the new session", async () => {
    const mind = mindHTTP();
    let completeFirst!: (response: Response) => void;
    const firstResponse = new Promise<Response>(resolve => { completeFirst = resolve; });
    const fetch: typeof globalThis.fetch = (url, init) => new Headers(init?.headers).get("Authorization") === `Bearer ${credentials.token}`
      ? firstResponse : mind.fetch(url, init);
    const sdk = makeSDK({ fetch });
    const firstLogin = expect(sdk.connect(credentials)).rejects.toMatchObject({ code: "disconnected" });
    await sdk.connect({ ...credentials, token: "c".repeat(32) });
    completeFirst(new Response(null, { status: 401 }));
    await firstLogin;
    expect(sdk.getState()).toMatchObject({ authenticated: true, mindStatus: "ready" });
    await expect(sdk.hands.list()).resolves.toEqual([]);
  });

  it("backs off after an SSE drop and reconciles receipts, resumed streams and reports", async () => {
    vi.useFakeTimers();
    const mind = mindHTTP();
    const sdk = makeSDK({ fetch: mind.fetch, reconnectMinMs: 10, reconnectMaxMs: 25 });
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    mind.domain.overrides.set("face.chat", () => {});
    const sending = expect(sdk.chat.send("keep message")).rejects.toMatchObject({ code: "disconnected" });
    await vi.advanceTimersByTimeAsync(0);
    expect(sdk.getState().timelines.conv?.stream?.httpAccepted).toBe(true);
    const target = mind.domain.last("face.chat").payload.request_id;
    mind.domain.overrides.set("face.chat.receipt.get", call => {
      expect(call.payload.target_request_id).toBe(target);
      mind.domain.result(call, { state: "active", target_request_id: target, chat_id: "chat-id" });
    });
    mind.domain.overrides.set("face.chat.stream.get", call => {
      expect(call.payload.target_request_id).toBe("chat-id");
      mind.domain.result(call, {
        target_request_id: "chat-id", last_seq: 1, terminal: false,
        responses: [{ response_index: 1, content: "半派", complete: false }],
      });
    });
    const initial = sdk.getState();
    const before = mind.domain.sent.length;
    mind.getFailures.push(503, 503, 503);
    mind.drop();
    await vi.advanceTimersByTimeAsync(0);
    await sending;
    expect(sdk.getState().mindStatus).toBe("reconnecting");
    for (const [delay, expectedDial] of [[10, 2], [20, 3], [25, 4], [25, 5]] as const) {
      await vi.advanceTimersByTimeAsync(delay - 1);
      expect(mind.getSignals).toHaveLength(expectedDial - 1);
      await vi.advanceTimersByTimeAsync(1);
      expect(mind.getSignals).toHaveLength(expectedDial);
    }
    expect(sdk.getState().mindStatus).toBe("ready");
    expect(sdk.getState().connectionGeneration).toBeGreaterThan(initial.connectionGeneration);
    expect(sdk.getState().upstreamGeneration).toBeGreaterThan(initial.upstreamGeneration);
    expect(sdk.getState().timelines.conv?.stream?.responses[0]?.content).toBe("半派");
    expect(mind.domain.sent.slice(before).map(call => call.type)).toEqual(expect.arrayContaining([
      "face.capabilities.get", "face.subscribe", "face.conversation.snapshot", "face.chat.receipt.get",
      "face.chat.stream.get", "face.report.list",
    ]));
  });

  it("keeps same-token tabs connected with independent command sessions", async () => {
    const mind = mindHTTP();
    const channelFactory = vi.fn(() => undefined);
    const options = { fetch: mind.fetch, broadcastChannelFactory: channelFactory };
    const first = makeSDK(options);
    const second = makeSDK(options);
    await Promise.all([first.connect(credentials), second.connect(credentials)]);
    first.chat.updateDraft("保留旧标签页草稿");
    const firstMind = mind.feeds.get("session-1")!.domain;
    const secondMind = mind.feeds.get("session-2")!.domain;
    firstMind.overrides.set("face.hand.list", () => {});
    const firstCommand = first.hands.list();
    await expect(second.hands.list()).resolves.toEqual([]);
    firstMind.result(firstMind.last("face.hand.list"), { hands: [] });
    await expect(firstCommand).resolves.toEqual([]);
    expect(secondMind.last("face.hand.list").payload.request_id).toBe(firstMind.last("face.hand.list").payload.request_id);
    await second.claimActiveTab();
    expect(mind.getSignals.map(signal => signal.aborted)).toEqual([false, false]);
    expect(channelFactory).not.toHaveBeenCalled();
    expect(first.getState().mindStatus).toBe("ready");
    expect(second.getState().mindStatus).toBe("ready");
    expect(first.getState().drafts[first.getState().selection.id]?.text).toBe("保留旧标签页草稿");
    await first.disconnect();
    expect(mind.getSignals.map(signal => signal.aborted)).toEqual([true, false]);
    await expect(second.hands.list()).resolves.toEqual([]);
  });

  it("surfaces an SSE 409 as an HTTP error without retaining a failed connection", async () => {
    const mind = mindHTTP();
    mind.getFailures.push(409);
    const sdk = makeSDK({ fetch: mind.fetch });
    await expect(sdk.connect(credentials)).rejects.toMatchObject({ code: "http_error", status: 409 });
    expect(sdk.getState()).toMatchObject({ authenticated: false, notice: { code: "http_error" } });
    expect(mind.getSignals).toHaveLength(1);
  });

  it("reconnects after a command 409 and wipes state on command 401", async () => {
    const mind = mindHTTP();
    const sdk = makeSDK({ fetch: mind.fetch });
    await sdk.connect(credentials);
    sdk.chat.updateDraft("保留草稿");
    mind.postFailures.push(409);
    await expect(sdk.hands.list()).rejects.toMatchObject({ code: "disconnected" });
    await eventually(() => expect(sdk.getState()).toMatchObject({ mindStatus: "ready", upstreamGeneration: 2 }));
    expect(sdk.getState().drafts[sdk.getState().selection.id]?.text).toBe("保留草稿");
    mind.postFailures.push(401);
    await expect(sdk.hands.list()).rejects.toMatchObject({ code: "unauthorized" });
    expect(sdk.getState()).toMatchObject({ authenticated: false, notice: { code: "unauthorized" } });
    expect(sdk.getState().serverUrl).toBeUndefined();
    expect(mind.getSignals[1]?.aborted).toBe(true);
    expect(sdk.getState().drafts).toEqual({});
  });

});

describe("chat lifecycle", () => {
  it.each(["stream-end-first", "result-first"])("records a correlated Chat failure with %s delivery", async order => {
    const { sdk, transport } = await auth();
    await sdk.conversations.select("conv");
    const sending = expect(sdk.chat.send("first message")).rejects.toMatchObject({ code: "context_limit" });
    await eventually(() => expect(sdk.getState().timelines.conv?.stream?.httpAccepted).toBe(true));
    const call = transport.last("face.chat");
    if (order === "stream-end-first") {
      transport.emit("face.chat.stream.end", {
        conversation_id: "conv", request_id: "chat-id", last_seq: 0, response_count: 0, complete: false, status: "failed",
      });
      transport.event("chat.failed", { request_id: "chat-id", code: "internal_error" }, 1, "chat-id");
      expect(sdk.getState().timelines.conv?.lastChatFailure).toMatchObject({ code: "internal_error" });
    }
    transport.result(call, undefined, { chat_id: "chat-id", status: "failed", error_code: "context_limit", error: "Context limit reached" });
    await sending;
    if (order === "result-first") {
      transport.event("chat.failed", { request_id: "chat-id", code: "internal_error" }, 1, "chat-id");
    }
    expect(sdk.getState().timelines.conv).toMatchObject({
      stream: undefined, lastChatStatus: "failed",
      lastChatFailure: { requestId: call.payload.request_id, chatId: "chat-id", code: "context_limit", message: "Context limit reached" },
    });
    const next = expect(sdk.chat.send("next message")).resolves.toMatchObject({ status: "succeeded" });
    await eventually(() => expect(sdk.getState().timelines.conv?.stream?.httpAccepted).toBe(true));
    expect(sdk.getState().timelines.conv?.lastChatFailure).toBeUndefined();
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id" });
    await next;
  });

  it("records a failed Chat already pending when the conversation was opened", async () => {
    const { sdk, transport } = await auth();
    transport.snapshot = { ...snapshots, pending_chats: [{ request_id: "existing-chat", started_at: time }] };
    await sdk.conversations.select("conv");
    transport.event("chat.failed", { request_id: "unrelated-chat", code: "internal_error" }, 1, "unrelated-chat");
    expect(sdk.getState().timelines.conv?.lastChatFailure).toBeUndefined();
    transport.event("chat.failed", { request_id: "existing-chat", code: "timeout" }, 2, "existing-chat");
    expect(sdk.getState().timelines.conv).toMatchObject({ pendingChats: [], lastChatStatus: "timed_out",
      lastChatFailure: { requestId: "existing-chat", code: "timeout" },
    });
  });

  it.each([false, true])("applies steers exactly once when the event precedes the result: %s", async eventFirst => {
    const transport = new MockMindTransport();
    transport.capFeatures.push(F.ChatSteer);
    const { sdk } = await auth(transport);
    expect(transport.last("face.capabilities.get").payload.accept_features).toContain(F.ChatSteer);
    await sdk.conversations.select("conv");
    await expect(sdk.chat.steer("idle")).rejects.toMatchObject({ code: "conflict" });
    const send = sdk.chat.send("initial");
    await eventually(() => expect(sdk.getState().timelines.conv?.stream?.chatId).toBe("chat-id"));
    await expect(sdk.chat.steer("  ")).rejects.toMatchObject({ code: "invalid_command" });
    await expect(sdk.chat.steer("界".repeat(90000))).rejects.toMatchObject({ code: "invalid_command" });

    transport.overrides.set("face.chat.steer", () => {});
    const steering = sdk.chat.steer(" raw steer ", "conv");
    await eventually(() => expect(transport.sent.some(call => call.type === "face.chat.steer")).toBe(true));
    const command = transport.last("face.chat.steer");
    const { steer_id } = command.payload;
    expect(command.payload).toMatchObject({
      conversation_id: "conv", target_request_id: "chat-id", steer_id: expect.any(String), content: " raw steer ",
    });
    const data = { conversation_id: "conv", target_request_id: "chat-id", steer_id, accepted: true };
    const event = { conversation_id: "conv", request_id: "chat-id", steer_id, content: "admitted steer", message_seq: 3, applied_at: time };
    if (eventFirst) transport.event("chat.steered", event, 1, "chat-id");
    transport.result(command, data);
    await expect(steering).resolves.toEqual(data);
    if (!eventFirst) {
      expect(sdk.getState().timelines.conv?.stream?.pendingSteers).toEqual([{ steerId: steer_id, content: " raw steer " }]);
      transport.event("chat.steered", event, 1, "chat-id");
    }
    expect(sdk.getState().timelines.conv?.stream?.pendingSteers ?? []).toEqual([]);
    expect(sdk.getState().timelines.conv?.messages).toMatchObject([{ content: "admitted steer", role: "user", seq: 3 }]);

    const persisted = { id: 27, role: "user", content: "admitted steer", request_id: "chat-id", seq: 3, created_at: time };
    transport.snapshot = { ...snapshots, messages: [persisted] };
    await sdk.conversations.select("conv");
    transport.overrides.set("face.conversation.messages", call => transport.result(call, { messages: [persisted], has_more: false }));
    transport.event("chat.steered", event, 2, "chat-id");
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id", content: "complete" });
    await send;
    await eventually(() => expect(sdk.getState().timelines.conv?.messages).toEqual([persisted]));
    expect(sdk.getState().timelines.conv?.stream).toBeUndefined();
  });

  it("validates steer commands, nested results and steered event correlation", () => {
    const command = { request_id: "request", conversation_id: "conv", target_request_id: "chat-id", steer_id: "s", content: "follow up" };
    expect(commandPath("face.chat.steer")).toBe("chat/steer");
    expect(validateCommand("face.chat.steer", command)).toBe(true);
    expect(validateCommand("face.chat.steer", { ...command, content: " \n" })).toBe(false);
    expect(validateCommand("face.chat.steer", { ...command, content: "界".repeat(90000) })).toBe(false);
    expect(validateCommand("face.chat.steer", { ...command, target_request_id: "chat\u0000" })).toBe(false);
    expect(validateResultData("chat.steer", {
      conversation_id: "conv", target_request_id: "chat-id", steer_id: "s", accepted: false, applied: true,
    })).toBe(false);
    const data = { conversation_id: "conv", request_id: "chat-id", steer_id: "s", content: "follow up", message_seq: 3, applied_at: time };
    const event = { type: "chat.steered", event_seq: 1, conversation_id: "conv", request_id: "chat-id",
      timestamp: time, message: "applied", level: "info", source: "mind", data };
    expect(validateServerMessage("face.event", event)).toBe(true);
    for (const invalid of [
      { conversation_id: "other" }, { request_id: "other" }, { steer_id: "\t" },
      { content: " " }, { content: "界".repeat(90000) }, { message_seq: -1 }, { applied_at: "invalid" },
    ]) {
      expect(validateServerMessage("face.event", { ...event, data: { ...data, ...invalid } })).toBe(false);
    }
  });

  it("creates a conversation only on first send and stops on an authoritative terminal", async () => {
    const { sdk, transport } = await auth();
    const draft = sdk.conversations.startNewDraft();
    sdk.chat.updateDraft("first message");
    sdk.chat.saveScrollAnchor({ messageSeq: 2, offset: 44 });
    const offset = transport.sent.length;
    const send = sdk.chat.send();
    await eventually(() => expect(transport.last("face.chat")).toBeTruthy());
    const call = transport.last("face.chat");
    expect(transport.sent.slice(offset).filter(c => c.type !== "face.subscribe" || c.payload.conversation_ids?.toString() === "conv").map(c => c.type))
      .toEqual(["face.conversation.create", "face.subscribe", "face.conversation.snapshot", "face.chat"]);
    expect(sdk.getState().drafts[draft]).toBeUndefined();
    expect(sdk.getState().drafts.conv?.scrollAnchor?.offset).toBe(44);
    expect(sdk.getState().timelines.conv?.stream?.originDraftId).toBe(draft);
    expect(call.payload).toMatchObject({ conversation_id: "conv", content: "first message" });
    await sdk.chat.cancel();
    expect(sdk.getState().timelines.conv?.stream?.cancelling).toBe(true);
    expect(transport.last("face.chat.cancel").payload.target_request_id).toBe("chat-id");
    sdk.chat.updateDraft("next question");
    transport.emit("face.chat.stream.end", {
      conversation_id: "conv", request_id: "chat-id", last_seq: 0, response_count: 0, complete: true, status: "succeeded",
    });
    transport.result(call, undefined, { chat_id: "chat-id", content: "complete" });
    await expect(send).resolves.toMatchObject({ status: "succeeded" });
    expect(sdk.getState().timelines.conv?.stream).toBeUndefined();
    expect(sdk.getState().drafts.conv?.text).toBe("next question");
  });

  it("dispatches an explicit background send using that conversation's draft and subscription", async () => {
    const { sdk, transport } = await auth();
    const draft = sdk.conversations.startNewDraft();
    sdk.chat.updateDraft("unrelated draft");
    sdk.chat.updateDraft("pinned content", "conv");
    const sending = sdk.chat.send(undefined, { conversationId: "conv" });
    await eventually(() => expect(transport.last("face.chat")).toBeTruthy());
    const call = transport.last("face.chat");
    expect(call.payload).toMatchObject({ conversation_id: "conv", content: "pinned content" });
    expect(transport.last("face.subscribe").payload.conversation_ids).toContain("conv");
    transport.result(call, undefined, { chat_id: "chat-id", content: "done" });
    await expect(sending).resolves.toMatchObject({ status: "succeeded" });
    expect(sdk.getState().selection).toEqual({ id: draft, isDraftNew: true });
    expect(sdk.getState().drafts[draft]?.text).toBe("unrelated draft");
  });

  it("recovers the pinned draft if background subscription fails before sending", async () => {
    const { sdk, transport } = await auth();
    sdk.conversations.startNewDraft();
    sdk.chat.updateDraft("pinned content", "conv");
    transport.overrides.set("face.subscribe", () => {});
    const sending = sdk.chat.send(undefined, { conversationId: "conv" });
    await eventually(() => expect(transport.last("face.subscribe").payload.conversation_ids).toContain("conv"));
    const subscription = transport.last("face.subscribe");
    sdk.chat.updateDraft("", "conv"); // The composer cleared the submitting text.
    transport.fail(subscription, "busy");
    await expect(sending).rejects.toMatchObject({ code: "busy" });
    expect(sdk.getState().drafts.conv?.text).toBe("pinned content");
    expect(sdk.getState().timelines.conv?.stream).toBeUndefined();
    expect(transport.sent.some(call => call.type === "face.chat")).toBe(false);
  });

  it("keeps a draft when its Hand binding is rejected and sends only after a bound creation succeeds", async () => {
    const { sdk, transport } = await auth();
    const draft = sdk.conversations.startNewDraft();
    sdk.chat.updateDraft("use the selected Hand");
    transport.overrides.set("face.conversation.create", call => transport.fail(call, "hand_offline"));
    await expect(sdk.chat.send(undefined, { activeHandId: "chosen" })).rejects.toMatchObject({ code: "hand_offline" });
    expect(transport.last("face.conversation.create").payload.active_hand_id).toBe("chosen");
    expect(transport.sent.some(call => call.type === "face.chat")).toBe(false);
    expect(sdk.getState().selection).toEqual({ id: draft, isDraftNew: true });
    expect(sdk.getState().drafts[draft]?.text).toBe("use the selected Hand");
    transport.overrides.delete("face.conversation.create");
    const sending = sdk.chat.send(undefined, { activeHandId: "chosen" });
    await eventually(() => expect(transport.last("face.chat")).toBeTruthy());
    expect(sdk.getState().conversations[0]?.active_hand).toBe("chosen");
    transport.result(transport.last("face.chat"), undefined, { chat_id: "chat-id", content: "done" });
    await expect(sending).resolves.toMatchObject({ status: "succeeded" });
  });

  it.each(["cancelled", "interrupted", "legacy checkpoint"] as const)(
    "reconciles a retained partial from %s without marking the reply successful", async outcome => {
      const { sdk, transport } = await auth();
      await sdk.conversations.select("conv");
      transport.overrides.set("face.chat", () => {});
      const sending = sdk.chat.send("keep original");
      const rejected = expect(sending).rejects.toMatchObject({ code: "disconnected" });
      await eventually(() => expect(sdk.getState().timelines.conv?.stream?.httpAccepted).toBe(true));
      const requestId = transport.last("face.chat").payload.request_id;
      transport.overrides.set("face.chat.receipt.get", call => {
        const base = { target_request_id: requestId, chat_id: "chat-id" };
        transport.result(call, outcome === "cancelled" ? {
          ...base, state: "terminal", history_seq: 5,
          result: { request_id: requestId, chat_id: "chat-id", conversation_id: "conv", status: "cancelled",
            error_code: "cancelled", error: "Chat cancelled" },
        } : outcome === "interrupted" ? { ...base, state: "interrupted" } :
          { ...base, state: "history_committed", history_seq: 5 });
      });
      transport.overrides.set("face.conversation.messages", call => {
        transport.result(call, { messages: [{ ...message(5, "partial"), request_id: "chat-id", aborted: true }], has_more: false });
      });
      await reconnect(sdk, transport);
      await rejected;
      const timeline = sdk.getState().timelines.conv;
      expect(timeline?.stream).toBeUndefined();
      expect(timeline?.messages.at(-1)).toMatchObject({ content: "partial", aborted: true });
      expect(timeline?.lastChatStatus).toBe(outcome === "cancelled" ? "cancelled" : undefined);
      if (outcome !== "cancelled") expect(sdk.getState().notice?.code).toBe("chat_receipt_interrupted");
      expect(transport.sent.filter(call => call.type === "face.chat")).toHaveLength(1);
    },
  );

  it.each(["active", "terminal", "history_committed", "unknown", "interrupted", "expired", "missing"] as const)(
    "recovers a 202 without acceptance using the %s receipt state", async receiptState => {
      const { sdk, transport } = await auth();
      await sdk.conversations.select("conv");
      const sendMode = vi.fn();
      transport.overrides.set("face.chat", sendMode);
      const sending = sdk.chat.send("keep original");
      const rejected = expect(sending).rejects.toMatchObject({ code: "disconnected" });
      await eventually(() => expect(sdk.getState().timelines.conv?.stream).toMatchObject({ phase: "submitting", httpAccepted: true }));
      const original = transport.last("face.chat");
      const target = original.payload.request_id;
      if (receiptState === "missing") transport.capFeatures = transport.capFeatures.filter(f => f !== F.ChatReceipts);
      else transport.overrides.set("face.chat.receipt.get", call => {
        expect(call.payload.target_request_id).toBe(target);
        const common = { state: receiptState, target_request_id: target };
        transport.result(call, receiptState === "terminal" ? {
          ...common, chat_id: "chat-id", history_seq: 5,
          result: { request_id: target, chat_id: "chat-id", conversation_id: "conv", status: "succeeded", content: "done" },
        } : receiptState === "active" ? { ...common, chat_id: "chat-id" } :
          receiptState === "history_committed" ? { ...common, history_seq: 5 } : common);
      });
      transport.overrides.set("face.chat.stream.get", call => {
        expect(call.payload.target_request_id).toBe("chat-id");
        transport.result(call, {
          target_request_id: "chat-id", last_seq: 1, terminal: false,
          responses: [{ response_index: 1, content: "你", complete: false }],
        });
      });
      transport.overrides.set("face.conversation.messages", call => {
        transport.result(call, { messages: [message(5, "done")], has_more: false });
      });
      await reconnect(sdk, transport);
      await rejected;
      if (receiptState === "active") {
        expect(transport.last("face.chat").payload).toEqual(original.payload);
        expect(sendMode).toHaveBeenCalledTimes(2);
        transport.emit("face.chat.delta", {
          conversation_id: "conv", request_id: "chat-id", seq: 2, response_index: 1, offset: 3, delta: "好",
        });
        expect(sdk.getState().timelines.conv?.stream).toMatchObject({
          chatId: "chat-id", phase: "streaming", responses: [{ content: "你好" }],
        });
      } else if (receiptState === "terminal" || receiptState === "history_committed") {
        expect(sdk.getState().timelines.conv?.stream).toBeUndefined();
        expect(sdk.getState().timelines.conv?.messages.at(-1)?.content).toBe("done");
        expect(sdk.getState().drafts.conv?.text).toBe("");
      } else {
        expect(sdk.getState().timelines.conv?.stream).toBeUndefined();
        expect(sdk.getState().drafts.conv?.text).toBe("keep original");
        expect(sdk.getState().notice?.code).toBe(receiptState === "missing"
          ? "chat_receipts_unavailable" : "chat_receipt_" + receiptState);
        expect(sendMode).toHaveBeenCalledTimes(1);
      }
    },
  );
});

describe("domain actions", () => {
  it("accepts an empty Hand binding on a Mind without Hand selection", async () => {
    const transport = new MockMindTransport();
    transport.capFeatures = transport.capFeatures.filter(feature => feature !== F.HandSelection);
    const { sdk } = await auth(transport);
    await expect(sdk.conversations.create({ activeHandId: "" })).resolves.toMatchObject({ conversation_id: "conv" });
  });

  it("keeps the confirmed Hand through a busy rejection and updates only on success", async () => {
    const { sdk, transport } = await auth();
    transport.overrides.set("face.hand.select", () => {});
    const changing = sdk.hands.select("conv", "new");
    const rejected = expect(changing).rejects.toMatchObject({ code: "busy" });
    expect(sdk.getState().conversations[0]?.active_hand).toBe("old");
    expect(sdk.getState().handSelections.conv).toBe("new");
    await eventually(() => expect(transport.last("face.hand.select")).toBeTruthy());
    transport.fail(transport.last("face.hand.select"), "busy");
    await rejected;
    expect(sdk.getState().conversations[0]?.active_hand).toBe("old");
    expect(sdk.getState().handSelections.conv).toBeUndefined();
    expect(sdk.getState().notice?.code).toBe("busy");
    transport.overrides.set("face.hand.select", call => transport.result(call, { conversation_id: "conv", active_hand: "new" }));
    await sdk.hands.select("conv", "new");
    expect(sdk.getState().conversations[0]?.active_hand).toBe("new");
  });

  it("locks an approval immediately and refreshes the race outcome", async () => {
    const { sdk, transport } = await auth();
    transport.snapshot = { ...snapshots, pending_approvals: [approval] };
    await sdk.conversations.select("conv");
    transport.overrides.set("face.approval.resolve", () => {});
    const resolving = sdk.approvals.resolve("approval", "deny_once");
    const rejected = expect(resolving).rejects.toMatchObject({ code: "request_conflict" });
    expect(sdk.getState().approvals.approval?.submitting).toBe(true);
    await expect(sdk.approvals.resolve("approval", "allow_once")).rejects.toMatchObject({ code: "operation_pending" });
    await eventually(() => expect(transport.last("face.approval.resolve")).toBeTruthy());
    transport.snapshot = snapshots;
    transport.event("approval.resolved", { approval_id: "approval", decision: "allow_once", actor: "other" });
    transport.fail(transport.last("face.approval.resolve"), "request_conflict");
    await rejected;
    expect(sdk.getState().approvals.approval).toMatchObject({ submitting: false, resolution: { actor: "other", decision: "allow_once" } });
    expect(transport.sent.filter(c => c.type === "face.approval.resolve")).toHaveLength(1);
    expect(sdk.getState().notice?.code).toBe("request_conflict");
  });

  it("uses Work expected_version and refreshes a conflict before unlocking", async () => {
    const { sdk, transport } = await auth();
    const steps = [
      { ordinal: 1, hand_id: "first", task_id: "failed", status: "running" },
      { ordinal: 2, hand_id: "second", task_id: "baseline", status: "queued" },
    ];
    const base = { work_id: "work", version: 7, status: "running", control_allowed: true, steps };
    transport.overrides.set("face.work.get", call => transport.result(call, base));
    await sdk.work.get("conv", "work");
    transport.overrides.set("face.work.takeover", () => {});
    const taking = sdk.work.takeover("conv", "work");
    const rejected = expect(taking).rejects.toMatchObject({ code: "request_conflict" });
    expect(sdk.getState().work.work?.phase).toBe("pausing");
    await eventually(() => expect(transport.last("face.work.takeover").payload.expected_version).toBe(7));
    transport.overrides.set("face.work.get", call => transport.result(call, { ...base, version: 8, control_state: "stopping" }));
    transport.fail(transport.last("face.work.takeover"), "request_conflict");
    await rejected;
    expect(sdk.getState().work.work).toMatchObject({ phase: "pausing", submitting: false, detail: { version: 8, control_state: "stopping" } });
    expect(sdk.getState().notice?.code).toBe("request_conflict");
    transport.overrides.set("face.work.cancel", call => transport.result(call, {
      ...base, version: 9, control_state: "cancelling", control_allowed: false,
    }));
    await sdk.work.cancel("conv", "work");
    expect(transport.last("face.work.cancel").payload.expected_version).toBe(8);
    expect(sdk.getState().work.work).toMatchObject({ phase: "cancelling", submitting: false, detail: { version: 9 } });
    transport.overrides.set("face.work.get", call => transport.result(call, {
      ...base, version: 10, status: "cancelled", control_allowed: false, report_id: "report",
    }));
    const stop = sdk.work.watchWork("work", { intervalMs: 250, maxPolls: 2 });
    await eventually(() => expect(sdk.getState().work.work?.detail.status).toBe("cancelled"));
    expect(sdk.getState().work.work?.phase).toBeUndefined();
    stop();
  });

  it("merges overlapping report pages and preserves the newer cursor", async () => {
    const { sdk, transport } = await auth();
    const report = (id: string) => ({
      report_id: id, subject_id: "task", subject_kind: "task", report_kind: "task_terminal", outcome: "failed",
      needs_action: false, evidence: [], created_at: time, finished_at: time,
    });
    transport.overrides.set("face.report.list", call => transport.result(call, {
      reports: call.payload.before ? [report("r1"), report("r2")] : [report("r2"), report("r3")],
      older_cursor: call.payload.before ? undefined : "r2", newer_cursor: call.payload.before ? "r2" : "r3",
      has_more: !call.payload.before,
    }));
    await sdk.reports.list("conv");
    await sdk.reports.loadMore("conv");
    expect(sdk.getState().reports.conv?.items.map(r => r.report_id)).toEqual(["r1", "r2", "r3"]);
    expect(sdk.getState().reports.conv?.newerCursor).toBe("r3");
    expect(sdk.getState().reports.conv?.olderCursor).toBeUndefined();
  });
});

describe("extension registry", () => {
  it("negotiates features, sends only validated events to extensions and resets on downgrade/invalidation", async () => {
    const transport = new MockMindTransport();
    transport.capFeatures.push("roles.v1");
    const sdk = makeSDK({ transport });
    const onEvent = vi.fn();
    const onCapabilitiesChanged = vi.fn();
    const onReset = vi.fn();
    sdk.registerExtension({
      id: "roles", requestedFeatures: ["roles.v1"],
      validatePayload: (type, data) => type === "role.changed" && typeof (data as { role_id?: unknown })?.role_id === "string",
      onEvent, onCapabilitiesChanged, onReset,
    });
    await sdk.connect(credentials);
    onReset.mockClear();
    expect(transport.last("face.capabilities.get").payload.accept_features).toContain("roles.v1");
    expect(onCapabilitiesChanged).toHaveBeenCalledOnce();
    transport.event("role.changed", { role_id: 42 }, 1);
    transport.event("role.changed", { role_id: "role-a" }, 2);
    expect(onEvent).toHaveBeenCalledOnce();
    expect(onEvent.mock.calls[0]?.[0].data).toEqual({ role_id: "role-a" });
    transport.profile = "observer";
    await reconnect(sdk, transport);
    expect(onReset).toHaveBeenCalledOnce();
    transport.principal = "different";
    transport.disconnect();
    await eventually(() => expect(sdk.getState().notice?.code).toBe("principal_changed"));
    expect(onReset).toHaveBeenCalledTimes(2);
  });
});
