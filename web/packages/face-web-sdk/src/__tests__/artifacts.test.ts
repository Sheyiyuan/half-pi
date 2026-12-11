import { afterEach, describe, expect, it, vi } from "vitest";
import {
  commandPath, createFaceWebSDK, FaceFeature as F, validateCommand, validateResultData, validateServerMessage,
  type ArtifactRef, type ArtifactTransferProgress, type CommandType, type FaceWebSDK,
} from "../index.js";
import { digest, eventFeed, MockMindTransport, snapshots, time } from "./mock.js";

const credentials = {
  serverUrl: "https://mind.example:15707", token: "a".repeat(32),
};
const authorization = `Bearer ${credentials.token}`;
const artifact: ArtifactRef = {
  artifact_id: "art_chart123", conversation_id: "conv", direction: "hand_to_face", filename: "图表.png",
  title: "Build chart", media_type: "image/png", size_bytes: 3, sha256: "a".repeat(64),
  hand_id: "hand-1", run_id: "run-1", previewable: true,
  created_at: time, expires_at: "2026-12-15T01:00:00Z",
};
const maxArtifactBytes = 16;
const clients: FaceWebSDK[] = [];

afterEach(() => {
  for (const sdk of clients.splice(0)) sdk.dispose();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function mind(options: { artifacts?: boolean; limit?: number } = {}) {
  const domain = new MockMindTransport();
  if (options.artifacts !== false) {
    domain.capFeatures.push(F.Artifacts);
    const original = domain.capabilities.bind(domain);
    vi.spyOn(domain, "capabilities").mockImplementation(() => {
      const caps = original();
      if (!caps.features.includes(F.Artifacts)) return caps;
      return { ...caps, limits: { ...caps.limits, max_artifact_bytes: options.limit ?? maxArtifactBytes } };
    });
  }
  const downloads = vi.fn<typeof fetch>();
  const uploads = vi.fn<typeof fetch>();
  let feed: ReturnType<typeof eventFeed> | undefined;
  let eventsSignal: AbortSignal | null | undefined;
  let session = 0;
  const fetch = vi.fn<typeof globalThis.fetch>().mockImplementation(async (url, init) => {
    const path = new URL(String(url)).pathname;
    if (path === "/api/v1/events") {
      eventsSignal = init?.signal;
      const events = eventFeed(`artifact-session-${++session}`);
      feed = events;
      await domain.openEvents({ onEvent: events.frame, onError: () => {} });
      return events.response;
    }
    if (path === "/api/v1/artifacts") return uploads(url, init);
    if (path.startsWith("/api/v1/artifacts/")) return downloads(url, init);
    const command = ("face." + path.slice("/api/v1/".length).replaceAll("/", ".")) as CommandType;
    await domain.send(command, JSON.parse(String(init?.body)));
    return new Response(null, { status: 202 });
  });
  let id = 0;
  const sdk = createFaceWebSDK({
    fetch, commandTimeoutMs: 500, broadcastChannelFactory: () => undefined, randomId: () => `request-${++id}`,
    reconnectMinMs: 1, reconnectMaxMs: 8,
  });
  clients.push(sdk);
  return { sdk, domain, downloads, uploads, eventsSignal: () => eventsSignal, drop: () => feed?.end() };
}

function artifactBlock(value: unknown = artifact) {
  const content = JSON.stringify(value);
  return { kind: "artifact", content, bytes: new TextEncoder().encode(content).byteLength };
}

function downloadResponse(body: BodyInit | null = Uint8Array.of(1, 2, 3), headers: HeadersInit = {}) {
  const resultHeaders = new Headers({
    "Content-Type": artifact.media_type,
    "Content-Disposition": `attachment; filename="fallback.png"; filename*=UTF-8''${encodeURIComponent(artifact.filename)}`,
    "X-Artifact-SHA256": artifact.sha256,
  });
  for (const [name, value] of new Headers(headers)) resultHeaders.set(name, value);
  return new Response(body, { headers: resultHeaders });
}

describe("artifact wire validation", () => {
  it("validates operation paths, required conversation bindings and artifact statuses", () => {
    const query = { request_id: "req", conversation_id: artifact.conversation_id, artifact_id: artifact.artifact_id };
    for (const operation of ["get", "delete"] as const) {
      const command = `face.artifact.${operation}` as const;
      expect(commandPath(command)).toBe(`artifact/${operation}`);
      expect(validateCommand(command, query)).toBe(true);
      expect(validateCommand(command, { ...query, conversation_id: "" })).toBe(false);
      expect(validateCommand(command, { ...query, artifact_id: "art_../other?secret=x" })).toBe(false);
      expect(validateServerMessage("face.accepted", { ...query, operation: `artifact.${operation}` })).toBe(false);
      expect(validateServerMessage("face.accepted", {
        request_id: query.request_id, conversation_id: query.conversation_id, operation: `artifact.${operation}`,
      })).toBe(true);
    }
    expect(commandPath("face.artifact.list")).toBe("artifact/list");
    expect(validateCommand("face.artifact.list", { request_id: "req", conversation_id: "conv", cursor: "opaque", limit: 128 })).toBe(true);
    expect(validateCommand("face.artifact.list", { request_id: "req", conversation_id: "conv", limit: 129 })).toBe(false);
    expect(validateResultData("artifact.list", { artifacts: [], next_cursor: "unexpected" })).toBe(false);
    expect(validateResultData("artifact.list", { artifacts: [artifact, artifact] })).toBe(false);
    expect(validateResultData("artifact.list", {
      artifacts: [artifact, { ...artifact, artifact_id: "art_other", conversation_id: "elsewhere" }],
    })).toBe(false);
    for (const status of ["ready", "expired", "deleted"]) {
      expect(validateResultData("artifact.get", { artifact, status })).toBe(true);
    }
    expect(validateResultData("artifact.get", { artifact, status: "uploading" })).toBe(false);
    expect(validateResultData("artifact.delete", { artifact_id: artifact.artifact_id, status: "ready" })).toBe(false);
    expect(validateResultData("artifact.delete", { artifact_id: artifact.artifact_id, status: "deleted" })).toBe(true);
    expect(validateServerMessage("face.error", { code: "artifact_not_found", message: "Unavailable", retryable: false })).toBe(true);
  });

  it("recognizes committed artifact events and nested tool result blocks", () => {
    const event = {
      type: "artifact.ready", conversation_id: artifact.conversation_id, event_seq: 1, source: "artifact",
      level: "info", timestamp: time, message: "Artifact ready", data: artifact,
    };
    const result = { task_id: "task-1", blocks: [artifactBlock()] };
    expect(validateServerMessage("face.event", event)).toBe(true);
    expect(validateServerMessage("face.event", { ...event, conversation_id: "elsewhere" })).toBe(false);
    expect(validateResultData("task.result", result)).toBe(true);
    expect(validateResultData("task.result", { ...result, blocks: [{ ...artifactBlock(), truncated: true }] })).toBe(false);
    expect(validateResultData("task.result", {
      ...result, blocks: [{ ...artifactBlock(), bytes: artifactBlock().content.length }],
    })).toBe(false);
    for (const patch of [
      { filename: "../chart.png" }, { sha256: "A".repeat(64) }, { expires_at: time }, { direction: "elsewhere" },
      { size_bytes: undefined }, { size_bytes: -1 }, { previewable: undefined },
    ]) {
      const malformed = { ...artifact, ...patch };
      expect(validateServerMessage("face.event", { ...event, data: malformed })).toBe(false);
      expect(validateResultData("task.result", { ...result, blocks: [artifactBlock(malformed)] })).toBe(false);
    }
    for (const media_type of ["image/svg+xml", "text/html", "application/javascript", "application/xml", "image/png; q=1"]) {
      expect(validateResultData("task.result", { ...result, blocks: [artifactBlock({ ...artifact, media_type })] })).toBe(false);
      const downloadOnly = { ...artifact, media_type, previewable: false };
      expect(validateServerMessage("face.event", { ...event, data: downloadOnly })).toBe(true);
      expect(validateResultData("task.result", { ...result, blocks: [artifactBlock(downloadOnly)] })).toBe(true);
    }
  });
});

describe("artifact SDK commands and state", () => {
  it("negotiates artifacts.v1 and surfaces the optional advertised byte limit", async () => {
    const enabled = mind();
    await enabled.sdk.connect(credentials);
    expect(enabled.domain.last("face.capabilities.get").payload.accept_features).toContain("artifacts.v1");
    expect(enabled.sdk.getState().capabilities).toMatchObject({
      features: expect.arrayContaining(["artifacts.v1"]), limits: { max_artifact_bytes: maxArtifactBytes },
    });
    const caps = enabled.domain.capabilities();
    for (const limit of [0, -1, 1.5, Infinity]) {
      expect(validateResultData("capabilities.get", { ...caps, limits: { ...caps.limits, max_artifact_bytes: limit } })).toBe(false);
    }

    const legacy = mind({ artifacts: false });
    await legacy.sdk.connect(credentials);
    expect(legacy.sdk.getState().capabilities?.limits.max_artifact_bytes).toBeUndefined();
    await expect(legacy.sdk.artifacts.list("conv")).rejects.toMatchObject({ code: "feature_unavailable" });
    expect(legacy.downloads).not.toHaveBeenCalled();
  });

  it("passes pagination cursors and uses the listed artifact's conversation for get and delete", async () => {
    const { sdk, domain } = mind();
    const listed = { ...artifact, conversation_id: "another-conversation" };
    const page = { artifacts: [listed], next_cursor: "next-page" };
    domain.overrides.set("face.artifact.list", call => domain.result(call, page));
    domain.overrides.set("face.artifact.get", call => domain.result(call, { artifact: listed, status: "expired" }));
    domain.overrides.set("face.artifact.delete", call => domain.result(call, { artifact_id: listed.artifact_id, status: "deleted" }));
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    await expect(sdk.artifacts.list(listed.conversation_id, "opaque-page")).resolves.toEqual(page);
    expect(domain.last("face.artifact.list").payload).toMatchObject({ conversation_id: listed.conversation_id, cursor: "opaque-page" });
    await expect(sdk.artifacts.get(listed.artifact_id)).resolves.toEqual({ artifact: listed, status: "expired" });
    expect(domain.last("face.artifact.get").payload).toMatchObject({
      conversation_id: listed.conversation_id, artifact_id: listed.artifact_id,
    });
    expect(sdk.getState().artifacts[listed.artifact_id]?.status).toBe("expired");
    await expect(sdk.artifacts.delete(listed.artifact_id)).resolves.toEqual({ artifact_id: listed.artifact_id, status: "deleted" });
    expect(domain.last("face.artifact.delete").payload).toMatchObject({
      conversation_id: listed.conversation_id, artifact_id: listed.artifact_id,
    });
    expect(sdk.getState().artifacts[listed.artifact_id]?.status).toBe("deleted");
  });

  it("records authorized artifact.ready events and uses the active conversation for unknown IDs", async () => {
    const { sdk, domain } = mind();
    domain.overrides.set("face.artifact.get", call => domain.result(call, { artifact, status: "ready" }));
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    await expect(sdk.artifacts.get(artifact.artifact_id)).resolves.toEqual({ artifact, status: "ready" });
    expect(domain.last("face.artifact.get").payload).toMatchObject({ conversation_id: "conv", artifact_id: artifact.artifact_id });

    const published = { ...artifact, artifact_id: "art_new" };
    domain.event("artifact.ready", published, snapshots.snapshot_version + 1);
    await vi.waitFor(() => expect(sdk.getState().artifacts[published.artifact_id]).toMatchObject({
      artifact: published, conversationId: "conv", status: "ready",
    }));
    const mismatched = { ...published, artifact_id: "art_mismatch", conversation_id: "different" };
    domain.event("artifact.ready", mismatched, snapshots.snapshot_version + 2);
    await vi.waitFor(() => expect(sdk.getState().diagnostics).toContainEqual(expect.objectContaining({
      type: "face.event", code: "invalid_payload",
    })));
    expect(sdk.getState().artifacts[mismatched.artifact_id]).toBeUndefined();
  });

  it("retains the artifact block in summary history and live tools while scrubbing other details", async () => {
    const { sdk, domain } = mind();
    domain.profile = "observer";
    const block = artifactBlock();
    const result = {
      stdout: "private output", stdout_bytes: 14, stderr_bytes: 0, output_bytes: 14,
      digest, truncated: false, warnings: [], blocks: [block, { kind: "diff", content: "private diff", bytes: 12 }],
    };
    const completion = {
      request_id: "chat-id", tool: "publish_file", success: true, projection_version: "tool-display.v1",
      output_bytes: result.output_bytes, output_digest: digest, result,
    };
    const historyItem = {
      ...completion, detail_mode: "summary", args_digest: digest, ordinal: 1, complete: true, created_at: time, completed_at: time,
    };
    domain.snapshot = { ...snapshots, tool_history: [historyItem], history: { tool_next_cursor: "older" } };
    const older = { ...historyItem, request_id: "older-chat", created_at: "2026-12-08T00:55:00Z" };
    domain.overrides.set("face.conversation.tool_history", call => domain.result(call, { tool_history: [older] }));
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    expect(sdk.getState().detailMode).toBe("summary");
    const timeline = () => sdk.getState().timelines.conv;
    expect(timeline()?.toolHistory[0]?.result?.blocks).toEqual([block]);
    await sdk.conversations.loadOlderToolHistory();
    expect(timeline()?.toolHistory).toHaveLength(2);
    expect(timeline()?.toolHistory[0]?.result?.blocks).toEqual([block]);
    domain.event("chat.tool_completed", completion, snapshots.snapshot_version + 1, completion.request_id);
    await vi.waitFor(() => expect(timeline()?.liveTools[0]?.completed?.result?.blocks).toEqual([block]));
    expect(JSON.stringify(timeline())).not.toContain("private output");
    expect(JSON.stringify(timeline())).not.toContain("private diff");
  });

  it("clears artifact notifications when the reconnect stops negotiating artifacts.v1", async () => {
    const { sdk, domain, drop } = mind();
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    domain.event("artifact.ready", artifact, snapshots.snapshot_version + 1);
    await vi.waitFor(() => expect(sdk.getState().artifacts[artifact.artifact_id]).toBeDefined());
    domain.capFeatures = domain.capFeatures.filter(feature => feature !== F.Artifacts);
    drop();
    await vi.waitFor(() => expect(sdk.getState()).toMatchObject({ mindStatus: "ready", upstreamGeneration: 2, artifacts: {} }));
    expect(sdk.getState().capabilities?.features).not.toContain(F.Artifacts);
    domain.event("artifact.ready", artifact, snapshots.snapshot_version + 2);
    await expect(sdk.hands.list()).resolves.toEqual([]);
    expect(sdk.getState().artifacts[artifact.artifact_id]).toBeUndefined();
  });

  it.each(["feature", "scope"])("hides task result artifact blocks without the artifact %s", async missing => {
    const { sdk, domain } = mind({ artifacts: missing !== "feature" });
    if (missing === "scope") domain.scopes = domain.scopes.filter(scope => scope !== "face:sessions:read");
    const diff = { kind: "diff", content: "Diff", bytes: 4 };
    domain.overrides.set("face.task.result", call => domain.result(call, {
      task_id: "task-1", blocks: [artifactBlock(), diff],
    }));
    await sdk.connect(credentials);
    await expect(sdk.executions.getTaskResult("conv", "task-1")).resolves.toEqual({ task_id: "task-1", blocks: [diff] });
    expect(sdk.getState().taskResults["task-1"]).toEqual([diff]);
  });
});

describe("artifact binary downloads", () => {
  it("fetches complete bytes with Bearer authorization and prefers the UTF-8 filename", async () => {
    const { sdk, downloads } = mind();
    downloads.mockResolvedValue(downloadResponse(undefined, { "Content-Length": "3" }));
    await sdk.connect(credentials);
    const result = await sdk.artifacts.fetchBlob(artifact.artifact_id);
    expect(downloads).toHaveBeenCalledExactlyOnceWith(`${credentials.serverUrl}/api/v1/artifacts/${encodeURIComponent(artifact.artifact_id)}`, {
      method: "GET", headers: { Authorization: authorization }, cache: "no-store", credentials: "omit", redirect: "error",
      signal: expect.any(AbortSignal),
    });
    expect(result).toMatchObject({ filename: artifact.filename, mediaType: artifact.media_type, sha256: artifact.sha256 });
    expect(result.blob.type).toBe(artifact.media_type);
    expect(new Uint8Array(await result.blob.arrayBuffer())).toEqual(Uint8Array.of(1, 2, 3));
  });

  it("does not send invalid artifact IDs as path or query input", async () => {
    const { sdk, downloads } = mind();
    await sdk.connect(credentials);
    for (const id of ["art_../../events", "art_1?token=abc", "art_1#fragment"]) {
      await expect(sdk.artifacts.fetchBlob(id)).rejects.toBeDefined();
    }
    expect(downloads).not.toHaveBeenCalled();
  });

  it("keeps an unsafe response MIME type out of the Blob and accepts ASCII and ETag fallbacks", async () => {
    const { sdk, downloads } = mind();
    const response = downloadResponse("<svg>", {
      "Content-Type": "image/svg+xml", "Content-Disposition": 'attachment; filename="graph;final.svg"', ETag: `"${artifact.sha256}"`,
    });
    response.headers.delete("X-Artifact-SHA256");
    downloads.mockResolvedValue(response);
    await sdk.connect(credentials);
    const result = await sdk.artifacts.fetchBlob(artifact.artifact_id);
    expect(result).toMatchObject({ filename: "graph;final.svg", mediaType: "image/svg+xml", sha256: artifact.sha256 });
    expect(result.blob.type).toBe("application/octet-stream");
    await expect(result.blob.text()).resolves.toBe("<svg>");
  });

  it("invalidates credentials, closes the SSE stream and clears retained state on HTTP 401", async () => {
    const { sdk, domain, downloads, eventsSignal } = mind();
    downloads.mockResolvedValue(new Response("private detail", { status: 401 }));
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    sdk.chat.updateDraft("sensitive draft");
    domain.event("artifact.ready", artifact, snapshots.snapshot_version + 1);
    await vi.waitFor(() => expect(sdk.getState().artifacts[artifact.artifact_id]).toBeDefined());
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "unauthorized", status: 401 });
    expect(eventsSignal()?.aborted).toBe(true);
    expect(sdk.getState()).toMatchObject({ authenticated: false, notice: { code: "unauthorized" }, drafts: {}, artifacts: {} });
    expect(sdk.getState().capabilities).toBeUndefined();
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "unauthorized" });
    expect(downloads).toHaveBeenCalledTimes(1);
  });

  it("keeps the replacement credentials when a download from an older connection returns 401", async () => {
    const { sdk, downloads, eventsSignal } = mind();
    let complete!: (response: Response) => void;
    downloads.mockImplementation(() => new Promise<Response>(resolve => { complete = resolve; }));
    await sdk.connect(credentials);
    const originalEventsSignal = eventsSignal();
    const pending = expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "disconnected" });
    await vi.waitFor(() => expect(downloads).toHaveBeenCalledOnce());
    await sdk.connect({ ...credentials, token: "c".repeat(32) });
    complete(new Response(null, { status: 401 }));
    await pending;
    expect(sdk.getState()).toMatchObject({ authenticated: true, mindStatus: "ready" });
    expect(originalEventsSignal?.aborted).toBe(true);
    expect(eventsSignal()?.aborted).toBe(false);
  });

  it.each([[404, "artifact_not_found"], [410, "artifact_gone"]] as const)("surfaces HTTP %s without ending the session", async (status, code) => {
    const { sdk, downloads } = mind();
    downloads.mockResolvedValue(new Response("private detail", { status }));
    await sdk.connect(credentials);
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code, status });
    expect(sdk.getState().authenticated).toBe(true);
  });

  it("rejects oversized Content-Length before reading the body", async () => {
    const { sdk, downloads } = mind();
    const cancel = vi.fn();
    const pull = vi.fn();
    const body = new ReadableStream<Uint8Array>({ cancel, pull }, { highWaterMark: 0 });
    downloads.mockResolvedValue(downloadResponse(body, { "Content-Length": String(maxArtifactBytes + 1) }));
    await sdk.connect(credentials);
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "artifact_too_large" });
    expect(pull).not.toHaveBeenCalled();
    expect(cancel).toHaveBeenCalledOnce();
  });

  it("bounds streamed bytes when Content-Length is missing and cancels the unread response", async () => {
    const { sdk, downloads } = mind();
    const cancel = vi.fn();
    const first = new Uint8Array(maxArtifactBytes);
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(first);
        controller.enqueue(Uint8Array.of(1));
      },
      cancel,
    });
    downloads.mockResolvedValue(downloadResponse(body));
    await sdk.connect(credentials);
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "artifact_too_large" });
    expect(cancel).toHaveBeenCalledOnce();
  });

  it("uses known artifact metadata to bound a response below the server's maximum", async () => {
    const { sdk, domain, downloads } = mind();
    const cancel = vi.fn();
    const body = new ReadableStream<Uint8Array>({
      start(controller) { controller.enqueue(Uint8Array.of(1, 2, 3, 4)); },
      cancel,
    });
    downloads.mockResolvedValue(downloadResponse(body));
    await sdk.connect(credentials);
    domain.event("artifact.ready", artifact);
    await vi.waitFor(() => expect(sdk.getState().artifacts[artifact.artifact_id]?.status).toBe("ready"));
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "artifact_too_large" });
    expect(cancel).toHaveBeenCalledOnce();
  });

  it("preserves HTTP 410 unavailability across a late ready event and list response", async () => {
    const { sdk, domain, downloads } = mind();
    downloads.mockResolvedValue(new Response(null, { status: 410 }));
    domain.overrides.set("face.artifact.list", call => domain.result(call, { artifacts: [artifact] }));
    await sdk.connect(credentials);
    await sdk.artifacts.list("conv");
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "artifact_gone" });
    expect(sdk.getState().artifacts[artifact.artifact_id]?.status).toBe("expired");
    domain.event("artifact.ready", artifact);
    await sdk.artifacts.list("conv");
    expect(sdk.getState().artifacts[artifact.artifact_id]).toMatchObject({ announced: true, status: "expired" });
  });

  it("rejects a partial download or a truncated body", async () => {
    const { sdk, downloads } = mind();
    downloads.mockResolvedValueOnce(new Response(Uint8Array.of(1), { status: 206 }))
      .mockResolvedValueOnce(downloadResponse(undefined, { "Content-Length": "4" }));
    await sdk.connect(credentials);
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toBeDefined();
    await expect(sdk.artifacts.fetchBlob(artifact.artifact_id)).rejects.toMatchObject({ code: "invalid_response" });
  });

  it("aborts a caller-cancelled body and keeps the current credentials", async () => {
    const { sdk, downloads } = mind();
    const cancel = vi.fn();
    const pull = vi.fn();
    const body = new ReadableStream<Uint8Array>({ cancel, pull }, { highWaterMark: 0 });
    downloads.mockResolvedValue(downloadResponse(body));
    await sdk.connect(credentials);
    const controller = new AbortController();
    const result = expect(sdk.artifacts.fetchBlob(artifact.artifact_id, controller.signal)).rejects.toMatchObject({ code: "disconnected" });
    await vi.waitFor(() => expect(pull).toHaveBeenCalledOnce());
    controller.abort();
    await result;
    expect(downloads.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
    expect(cancel).toHaveBeenCalledOnce();
    expect(sdk.getState().authenticated).toBe(true);
  });

  it.each([false, true])("immediately revokes the ObjectURL when clicking an anchor (throws: %s)", async clickThrows => {
    const { sdk, downloads } = mind();
    downloads.mockResolvedValue(downloadResponse());
    await sdk.connect(credentials);
    const actions: string[] = [];
    const anchor = { href: "", download: "", click: vi.fn(() => {
      actions.push("click");
      if (clickThrows) throw new Error("click failed");
    }), remove: vi.fn() };
    const createObjectURL = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:artifact-test");
    const revokeObjectURL = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => { actions.push("revoke"); });
    vi.stubGlobal("document", {
      createElement: vi.fn().mockReturnValue(anchor), body: { append: vi.fn(), appendChild: vi.fn() },
    });
    const download = sdk.artifacts.download(artifact.artifact_id);
    if (clickThrows) await expect(download).rejects.toThrow("click failed");
    else await expect(download).resolves.toBeUndefined();
    expect(createObjectURL).toHaveBeenCalledExactlyOnceWith(expect.any(Blob));
    expect(anchor).toMatchObject({ href: "blob:artifact-test", download: artifact.filename });
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:artifact-test");
    expect(anchor.remove).toHaveBeenCalledOnce();
    expect(actions).toEqual(["click", "revoke"]);
  });

  it("streams ReadableStream download progress with and without Content-Length and supports aborting download(options)", async () => {
    const { sdk, downloads } = mind();
    await sdk.connect(credentials);

    // 1. With Content-Length > 0: emits { loaded, total, percent } per chunk and assembles full Blob.
    const progressWithLength: ArtifactTransferProgress[] = [];
    const chunkedBody = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(Uint8Array.of(10, 20));
        controller.enqueue(Uint8Array.of(30));
        controller.close();
      },
    });
    downloads.mockResolvedValueOnce(downloadResponse(chunkedBody, { "Content-Length": "3" }));
    const fetched = await sdk.artifacts.fetchBlob(artifact.artifact_id, {
      onProgress: progress => progressWithLength.push(progress),
    });
    expect(progressWithLength).toEqual([
      { loaded: 2, total: 3, percent: 67 },
      { loaded: 3, total: 3, percent: 100 },
    ]);
    expect(new Uint8Array(await fetched.blob.arrayBuffer())).toEqual(Uint8Array.of(10, 20, 30));

    // 2. Without Content-Length: emits { loaded } without total/percent.
    const progressWithoutLength: ArtifactTransferProgress[] = [];
    const unlengthedBody = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(Uint8Array.of(7));
        controller.enqueue(Uint8Array.of(8, 9));
        controller.close();
      },
    });
    downloads.mockResolvedValueOnce(downloadResponse(unlengthedBody));
    const unlengthed = await sdk.artifacts.fetchBlob(artifact.artifact_id, {
      onProgress: progress => progressWithoutLength.push(progress),
    });
    expect(progressWithoutLength).toEqual([{ loaded: 1 }, { loaded: 3 }]);
    expect(new Uint8Array(await unlengthed.blob.arrayBuffer())).toEqual(Uint8Array.of(7, 8, 9));

    // 3. download(artifactId, { signal, onProgress }) forwards progress and aborts mid-stream without clicking anchor.
    const anchor = { href: "", download: "", click: vi.fn(), remove: vi.fn() };
    const createObjectURL = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:download-progress");
    const revokeObjectURL = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    vi.stubGlobal("document", {
      createElement: vi.fn().mockReturnValue(anchor),
      body: { append: vi.fn(), appendChild: vi.fn() },
    });

    const dlProgress: ArtifactTransferProgress[] = [];
    downloads.mockResolvedValueOnce(downloadResponse(new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(Uint8Array.of(1));
        controller.enqueue(Uint8Array.of(2, 3));
        controller.close();
      },
    }), { "Content-Length": "3" }));
    await sdk.artifacts.download(artifact.artifact_id, { onProgress: p => dlProgress.push(p) });
    expect(dlProgress).toEqual([
      { loaded: 1, total: 3, percent: 33 },
      { loaded: 3, total: 3, percent: 100 },
    ]);
    expect(anchor.click).toHaveBeenCalledOnce();
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:download-progress");

    createObjectURL.mockClear();
    anchor.click.mockClear();
    const cancel = vi.fn();
    let streamController!: ReadableStreamDefaultController<Uint8Array>;
    downloads.mockResolvedValueOnce(downloadResponse(new ReadableStream<Uint8Array>({
      start(c) {
        streamController = c;
        c.enqueue(Uint8Array.of(1));
      },
      cancel,
    }), { "Content-Length": "3" }));
    const abortController = new AbortController();
    const abortedProgress: ArtifactTransferProgress[] = [];
    const pendingDownload = expect(sdk.artifacts.download(artifact.artifact_id, {
      signal: abortController.signal,
      onProgress: p => {
        abortedProgress.push(p);
        abortController.abort();
      },
    })).rejects.toMatchObject({ code: "disconnected" });
    await pendingDownload;
    expect(abortedProgress).toEqual([{ loaded: 1, total: 3, percent: 33 }]);
    expect(cancel).toHaveBeenCalledOnce();
    expect(createObjectURL).not.toHaveBeenCalled();
    expect(anchor.click).not.toHaveBeenCalled();
    void streamController;
  });
});

describe("artifact uploads and chat attachments", () => {
  const uploaded: ArtifactRef = {
    ...artifact, artifact_id: "art_upload01", direction: "face_to_hand",
    hand_id: undefined, run_id: undefined, title: undefined, size_bytes: 5,
  };

  function uploadResponse(value: unknown = uploaded, status = 201) {
    return new Response(JSON.stringify(value), {
      status, headers: { "Content-Type": "application/json; charset=utf-8" },
    });
  }

  it("validates face.chat artifact_ids format, uniqueness and 16-item cap", () => {
    const chat = { request_id: "req", conversation_id: "conv", content: "Inspect file" };
    const maxIds = Array.from({ length: 16 }, (_, index) => `art_file${index}`);
    expect(validateCommand("face.chat", chat)).toBe(true);
    expect(validateCommand("face.chat", { ...chat, artifact_ids: maxIds })).toBe(true);
    expect(validateCommand("face.chat", { ...chat, artifact_ids: [...maxIds, "art_extra"] })).toBe(false);
    expect(validateCommand("face.chat", { ...chat, artifact_ids: ["art_dup", "art_dup"] })).toBe(false);
    expect(validateCommand("face.chat", { ...chat, artifact_ids: ["art_../bad"] })).toBe(false);
  });

  it("uploads multipart form data with Bearer auth, validates 201 ArtifactRef and records state", async () => {
    const { sdk, domain, uploads } = mind();
    domain.scopes = ["face:chat", "face:sessions:write"];
    uploads.mockResolvedValue(uploadResponse());
    await sdk.connect(credentials);

    const file = new File(["hello"], "图表.png", { type: "image/png" });
    const ref = await sdk.artifacts.upload("conv", file);
    expect(ref).toEqual(uploaded);
    expect(uploads).toHaveBeenCalledOnce();
    const [requestUrl, init] = uploads.mock.calls[0]!;
    expect(String(requestUrl)).toBe(`${credentials.serverUrl}/api/v1/artifacts`);
    expect(new URL(String(requestUrl)).search).toBe("");
    expect(init).toMatchObject({
      method: "POST", headers: { Authorization: authorization },
      cache: "no-store", credentials: "omit", redirect: "error", signal: expect.any(AbortSignal),
    });
    const form = init?.body as FormData;
    expect(form).toBeInstanceOf(FormData);
    expect(form.get("conversation_id")).toBe("conv");
    const sentFile = form.get("file") as File;
    expect(sentFile.name).toBe("图表.png");
    expect(await sentFile.text()).toBe("hello");
    expect(sdk.getState().artifacts[uploaded.artifact_id]).toEqual({
      artifact: uploaded, conversationId: "conv", status: "ready",
    });
  });

  it("rejects invalid filenames, draft conversation IDs, missing scopes/features and oversized files before upload", async () => {
    const { sdk, uploads } = mind();
    await sdk.connect(credentials);
    const draftId = sdk.conversations.startNewDraft();
    await expect(sdk.artifacts.upload(draftId, new File(["a"], "ok.txt"))).rejects.toMatchObject({ code: "invalid_command" });
    for (const badName of ["", "  ", ".", "..", "../a.txt", "a/b.txt", "a\\b.txt", "C:a.txt", "bad\u0000.txt"]) {
      await expect(sdk.artifacts.upload("conv", { blob: new Blob(["a"]), filename: badName })).rejects.toMatchObject({ code: "invalid_command" });
    }
    const oversized = new File([new Uint8Array(maxArtifactBytes + 1)], "large.bin");
    await expect(sdk.artifacts.upload("conv", oversized)).rejects.toMatchObject({ code: "artifact_too_large" });
    expect(uploads).not.toHaveBeenCalled();

    const readOnly = mind();
    readOnly.domain.scopes = ["face:chat", "face:sessions:read"];
    await readOnly.sdk.connect(credentials);
    await expect(readOnly.sdk.artifacts.upload("conv", new File(["a"], "ok.txt"))).rejects.toMatchObject({ code: "not_permitted" });

    const legacy = mind({ artifacts: false });
    await legacy.sdk.connect(credentials);
    await expect(legacy.sdk.artifacts.upload("conv", new File(["a"], "ok.txt"))).rejects.toMatchObject({ code: "feature_unavailable" });
  });

  it("handles HTTP 401 credential invalidation, HTTP 413 size rejections and malformed responses", async () => {
    const { sdk, uploads, eventsSignal } = mind();
    uploads.mockResolvedValueOnce(new Response("quota exceeded", { status: 413 }))
      .mockResolvedValueOnce(uploadResponse({ ...uploaded, direction: "hand_to_face" }))
      .mockResolvedValueOnce(uploadResponse({ ...uploaded, conversation_id: "other" }))
      .mockResolvedValueOnce(uploadResponse({ ...uploaded, size_bytes: 9 }))
      .mockResolvedValueOnce(new Response("unauthorized", { status: 401 }));
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    sdk.chat.updateDraft("keep until 401");

    const file = new File(["hello"], "notes.txt");
    await expect(sdk.artifacts.upload("conv", file)).rejects.toMatchObject({ code: "artifact_too_large", status: 413 });
    expect(sdk.getState().authenticated).toBe(true);
    await expect(sdk.artifacts.upload("conv", file)).rejects.toMatchObject({ code: "invalid_response" });
    await expect(sdk.artifacts.upload("conv", file)).rejects.toMatchObject({ code: "invalid_response" });
    await expect(sdk.artifacts.upload("conv", file)).rejects.toMatchObject({ code: "invalid_response" });

    await expect(sdk.artifacts.upload("conv", file)).rejects.toMatchObject({ code: "unauthorized", status: 401 });
    expect(eventsSignal()?.aborted).toBe(true);
    expect(sdk.getState()).toMatchObject({ authenticated: false, notice: { code: "unauthorized" }, drafts: {}, artifacts: {} });
  });

  it("forwards non-empty artifactIds on face.chat and validates limits and feature negotiation", async () => {
    const { sdk, domain } = mind();
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");

    const many = Array.from({ length: 17 }, (_, index) => `art_f${index}`);
    await expect(sdk.chat.send("Too many", { artifactIds: many })).rejects.toMatchObject({ code: "invalid_command" });
    await expect(sdk.chat.send("Duplicate", { artifactIds: ["art_1", "art_1"] })).rejects.toMatchObject({ code: "invalid_command" });
    await expect(sdk.chat.send("Malformed", { artifactIds: ["bad"] })).rejects.toMatchObject({ code: "invalid_command" });

    const withAttachments = sdk.chat.send("Analyze files", { artifactIds: ["art_a1", "art_b2"] });
    await vi.waitFor(() => expect(sdk.getState().timelines.conv?.stream?.httpAccepted).toBe(true));
    expect(domain.last("face.chat").payload).toMatchObject({
      conversation_id: "conv", content: "Analyze files", artifact_ids: ["art_a1", "art_b2"],
    });
    domain.result(domain.last("face.chat"), undefined, { chat_id: "chat-id" });
    await withAttachments;

    const withoutAttachments = sdk.chat.send("Plain message", { artifactIds: [] });
    await vi.waitFor(() => expect(sdk.getState().timelines.conv?.stream?.httpAccepted).toBe(true));
    expect(domain.last("face.chat").payload.content).toBe("Plain message");
    expect(domain.last("face.chat").payload).not.toHaveProperty("artifact_ids");
    domain.result(domain.last("face.chat"), undefined, { chat_id: "chat-id" });
    await withoutAttachments;

    const legacy = mind({ artifacts: false });
    await legacy.sdk.connect(credentials);
    await legacy.sdk.conversations.select("conv");
    await expect(legacy.sdk.chat.send("Unsupported", { artifactIds: ["art_a1"] })).rejects.toMatchObject({ code: "feature_unavailable" });
  });

  it("streams real-time XMLHttpRequest upload progress with Bearer & X-Conversation-ID / X-Filename headers, supports UTF-8 fallback, abort, 401 and fetch fallback", async () => {
    class MockXHR {
      static instances: MockXHR[] = [];
      method = "";
      url = "";
      async = false;
      withCredentials = false;
      responseType = "";
      status = 0;
      responseText = "";
      responseURL = "";
      aborted = false;
      sentBody: unknown = undefined;
      readonly requestHeaders = new Map<string, string>();
      readonly responseHeaders = new Map<string, string>();
      readonly upload: { onprogress: ((event: ProgressEvent) => void) | null } = { onprogress: null };
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      onabort: (() => void) | null = null;
      ontimeout: (() => void) | null = null;

      constructor() {
        MockXHR.instances.push(this);
      }

      open(method: string, url: string, async = true) {
        this.method = method;
        this.url = url;
        this.async = async;
      }

      setRequestHeader(name: string, value: string) {
        for (let i = 0; i < value.length; i++) {
          if (value.charCodeAt(i) > 0xff) {
            throw new TypeError("String contains non ISO-8859-1 code point");
          }
        }
        this.requestHeaders.set(name, value);
      }

      getResponseHeader(name: string): string | null {
        for (const [k, v] of this.requestResponseEntries()) {
          if (k.toLowerCase() === name.toLowerCase()) return v;
        }
        return null;
      }

      private requestResponseEntries() {
        return this.responseHeaders.entries();
      }

      send(body?: unknown) {
        this.sentBody = body;
      }

      abort() {
        this.aborted = true;
        this.onabort?.();
      }

      emitProgress(loaded: number, total = 0, lengthComputable = total > 0) {
        this.upload.onprogress?.({ loaded, total, lengthComputable } as ProgressEvent);
      }

      respond(status: number, body: string, headers: Record<string, string> = { "Content-Type": "application/json; charset=utf-8" }) {
        this.status = status;
        this.responseText = body;
        this.responseURL = this.url;
        this.responseHeaders.clear();
        for (const [k, v] of Object.entries(headers)) this.responseHeaders.set(k, v);
        this.onload?.();
      }
    }

    vi.stubGlobal("XMLHttpRequest", MockXHR);
    const { sdk, uploads, eventsSignal } = mind();
    await sdk.connect(credentials);
    await sdk.conversations.select("conv");
    sdk.chat.updateDraft("keep until 401");

    // 1. ASCII filename with onProgress -> uses XHR with Authorization, Content-Type: application/octet-stream, X-Conversation-ID, X-Filename (no query token!).
    const asciiUploaded: ArtifactRef = { ...uploaded, filename: "report.csv" };
    const progressEvents: ArtifactTransferProgress[] = [];
    const pendingAscii = sdk.artifacts.upload("conv", new File(["hello"], "report.csv", { type: "text/csv" }), {
      onProgress: p => progressEvents.push(p),
    });
    await vi.waitFor(() => expect(MockXHR.instances).toHaveLength(1));
    const xhr1 = MockXHR.instances[0]!;
    expect(xhr1.method).toBe("POST");
    expect(xhr1.url).toBe(`${credentials.serverUrl}/api/v1/artifacts`);
    expect(new URL(xhr1.url).search).toBe("");
    expect(xhr1.withCredentials).toBe(false);
    expect(Object.fromEntries(xhr1.requestHeaders)).toEqual({
      Authorization: authorization,
      "Content-Type": "application/octet-stream",
      "X-Conversation-ID": "conv",
      "X-Filename": "report.csv",
    });
    expect(xhr1.sentBody).toBeInstanceOf(Blob);
    expect(uploads).not.toHaveBeenCalled();

    xhr1.emitProgress(2, 5, true);
    xhr1.emitProgress(5, 5, true);
    xhr1.respond(201, JSON.stringify(asciiUploaded));
    await expect(pendingAscii).resolves.toEqual(asciiUploaded);
    expect(progressEvents).toEqual([
      { loaded: 2, total: 5, percent: 40 },
      { loaded: 5, total: 5, percent: 100 },
    ]);
    expect(sdk.getState().artifacts[asciiUploaded.artifact_id]?.artifact).toEqual(asciiUploaded);

    // 2. Non-ASCII UTF-8 filename with onProgress -> safely sends FormData over XHR without ByteString header crash.
    const utf8Progress: ArtifactTransferProgress[] = [];
    const pendingUtf8 = sdk.artifacts.upload("conv", new File(["hello"], "图表.png", { type: "image/png" }), {
      onProgress: p => utf8Progress.push(p),
    });
    await vi.waitFor(() => expect(MockXHR.instances).toHaveLength(2));
    const xhr2 = MockXHR.instances[1]!;
    expect(xhr2.requestHeaders.get("Authorization")).toBe(authorization);
    expect(xhr2.sentBody).toBeInstanceOf(FormData);
    expect((xhr2.sentBody as FormData).get("conversation_id")).toBe("conv");
    expect(((xhr2.sentBody as FormData).get("file") as File).name).toBe("图表.png");
    xhr2.emitProgress(3, 0, false);
    xhr2.respond(201, JSON.stringify(uploaded));
    await expect(pendingUtf8).resolves.toEqual(uploaded);
    expect(utf8Progress).toEqual([{ loaded: 3 }]);

    // 3. Caller signal.abort() calls xhr.abort() and rejects with disconnected while keeping session authenticated.
    const abortCtrl = new AbortController();
    const pendingAbort = expect(sdk.artifacts.upload("conv", new File(["hello"], "abort.txt"), {
      signal: abortCtrl.signal,
      onProgress: () => {},
    })).rejects.toMatchObject({ code: "disconnected" });
    await vi.waitFor(() => expect(MockXHR.instances).toHaveLength(3));
    const xhr3 = MockXHR.instances[2]!;
    abortCtrl.abort();
    await pendingAbort;
    expect(xhr3.aborted).toBe(true);
    expect(sdk.getState().authenticated).toBe(true);

    // 4. Malformed JSON / wrong size_bytes / HTTP 413 over XHR match fetch validation.
    const pendingBadJson = expect(sdk.artifacts.upload("conv", new File(["hello"], "bad.txt"), {
      onProgress: () => {},
    })).rejects.toMatchObject({ code: "invalid_response" });
    await vi.waitFor(() => expect(MockXHR.instances).toHaveLength(4));
    MockXHR.instances[3]!.respond(201, JSON.stringify({ ...uploaded, size_bytes: 999 }));
    await pendingBadJson;

    const pending413 = expect(sdk.artifacts.upload("conv", new File(["hello"], "big.txt"), {
      onProgress: () => {},
    })).rejects.toMatchObject({ code: "artifact_too_large", status: 413 });
    await vi.waitFor(() => expect(MockXHR.instances).toHaveLength(5));
    MockXHR.instances[4]!.respond(413, "quota exceeded", { "Content-Type": "text/plain" });
    await pending413;

    // 5. Fallback to fetch when XMLHttpRequest is unavailable even if onProgress is provided.
    vi.stubGlobal("XMLHttpRequest", undefined);
    uploads.mockResolvedValueOnce(uploadResponse());
    await expect(sdk.artifacts.upload("conv", new File(["hello"], "fallback.txt"), {
      onProgress: () => {},
    })).resolves.toEqual(uploaded);
    expect(uploads).toHaveBeenCalledOnce();

    // 6. XHR HTTP 401 invalidates credentials, closes SSE stream and clears drafts/artifacts identically to fetch.
    vi.stubGlobal("XMLHttpRequest", MockXHR);
    const pending401 = expect(sdk.artifacts.upload("conv", new File(["hello"], "expired.txt"), {
      onProgress: () => {},
    })).rejects.toMatchObject({ code: "unauthorized", status: 401 });
    await vi.waitFor(() => expect(MockXHR.instances).toHaveLength(6));
    MockXHR.instances[5]!.respond(401, "unauthorized", { "Content-Type": "text/plain" });
    await pending401;
    expect(eventsSignal()?.aborted).toBe(true);
    expect(sdk.getState()).toMatchObject({ authenticated: false, notice: { code: "unauthorized" }, drafts: {}, artifacts: {} });
  });
});
