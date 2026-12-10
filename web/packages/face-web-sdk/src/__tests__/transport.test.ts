import { afterEach, describe, expect, it, vi } from "vitest";
import { DirectMindTransport } from "../index.js";
import { CommandChannel } from "../transport/commands.js";
import { normalizeCredentials } from "../transport/direct.js";
import { eventFeed, MockMindTransport } from "./mock.js";

const credentials = {
  serverUrl: " https://mind.example:15707/// ", token: "a".repeat(32),
};
const auth = `Bearer ${credentials.token}`;
const listener = () => ({ onError: vi.fn(), onEvent: vi.fn() });
const signal = () => new AbortController().signal;
const transports: DirectMindTransport[] = [];

function direct(request: typeof fetch) {
  const transport = new DirectMindTransport({ fetch: request });
  transports.push(transport);
  transport.setCredentials(credentials);
  return transport;
}

afterEach(() => {
  for (const transport of transports.splice(0)) transport.clearCredentials();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("direct Mind transport", () => {
  it("normalizes the service origin and validates the lowercase token", () => {
    vi.stubGlobal("location", { origin: "http://localhost:15707" });
    expect(normalizeCredentials(credentials)).toEqual({ serverUrl: "https://mind.example:15707", token: credentials.token });
    expect(normalizeCredentials({ ...credentials, serverUrl: " " }).serverUrl).toBe("http://localhost:15707");
    for (const serverUrl of ["ftp://mind", "https://@mind", "https://person:secret@mind", "https://mind/a/..",
      "https://mind/?", "https://mind/#", "https://mind/hi", "https://mind\\evil", "https://", "//mind"]) {
      expect(() => normalizeCredentials({ ...credentials, serverUrl })).toThrow("invalid_server_url");
    }
    for (const token of ["", "A".repeat(32), "a".repeat(31), "a".repeat(33), "z".repeat(32)]) {
      expect(() => normalizeCredentials({ ...credentials, token })).toThrow("invalid_credentials");
    }
  });

  it("registers after split UTF-8, CRLF, comments and multi-line data", async () => {
    const input = [
      ": keepalive\r\n\r\n", "event: registered\r\ndata: {\"session_id\":\"sse-1\",\r\n",
      "data: \"client_id\":\"mind-issued-label\",\"server_id\":\"半派\"}\r\n\r\n", ": keepalive\n\n",
      "event: face.chat.delta\ndata: {\"delta\":\"你好\"}\n\n",
    ].join("");
    const bytes = new TextEncoder().encode(input);
    const body = new ReadableStream<Uint8Array>({ start(controller) {
      for (const byte of bytes) controller.enqueue(Uint8Array.of(byte));
    } });
    const request = vi.fn<typeof fetch>().mockResolvedValueOnce(new Response(body, {
      headers: { "Content-Type": "text/event-stream; charset=utf-8", "Half-Pi-Session-ID": "sse-1" },
    })).mockResolvedValueOnce(new Response(null, { status: 202 }));
    const transport = direct(request);
    const events = listener();
    await expect(transport.openEvents(events)).resolves.toEqual({ session_id: "sse-1", client_id: "mind-issued-label", server_id: "半派" });
    await vi.waitFor(() => expect(events.onEvent).toHaveBeenCalledExactlyOnceWith("face.chat.delta", '{"delta":"你好"}'));
    expect(events.onError).not.toHaveBeenCalled();
    expect(request).toHaveBeenNthCalledWith(1, "https://mind.example:15707/api/v1/events", {
      method: "GET", headers: { Authorization: auth, Accept: "text/event-stream" },
      cache: "no-store", credentials: "omit", redirect: "error", signal: expect.any(AbortSignal),
    });
    await transport.send("face.conversation.list", { request_id: "r" }, signal());
    expect(request).toHaveBeenNthCalledWith(2, "https://mind.example:15707/api/v1/conversation/list", {
      method: "POST", body: '{"request_id":"r"}', cache: "no-store", credentials: "omit", redirect: "error", signal: expect.any(AbortSignal),
      headers: { "Content-Type": "application/json", "Half-Pi-Session-ID": "sse-1", Authorization: auth },
    });
  });

  it.each([
    ["registered", { session_id: "s", client_id: "operator", server_id: "mind" }, "other"],
    ["registered", { session_id: "s", client_id: "", server_id: "mind" }, "s"],
    ["registered", { session_id: "s", client_id: "client\x00id", server_id: "mind" }, "s"],
    ["registered", { session_id: "", client_id: "operator", server_id: "mind" }, undefined],
    ["registered", { session_id: "s", client_id: "operator", server_id: "" }, undefined],
    ["face.event", { session_id: "s", client_id: "operator", server_id: "mind" }, undefined],
  ])("rejects invalid initial %s (case %#)", async (type, payload, header) => {
    const headers: Record<string, string> = { "Content-Type": "text/event-stream" };
    if (header !== undefined) headers["Half-Pi-Session-ID"] = header;
    const transport = direct(vi.fn<typeof fetch>().mockResolvedValue(new Response(
      `event: ${type}\ndata: ${JSON.stringify(payload)}\n\n`, { headers },
    )));
    await expect(transport.openEvents(listener())).rejects.toMatchObject({ code: "invalid_response" });
  });

  it("accepts a valid registration when CORS hides the session header", async () => {
    const { response } = eventFeed();
    response.headers.delete("Half-Pi-Session-ID");
    await expect(direct(vi.fn<typeof fetch>().mockResolvedValue(response)).openEvents(listener())).resolves.toEqual({
      session_id: "session", client_id: "operator", server_id: "mind",
    });
  });

  it.each([[401, "unauthorized"], [409, "http_error"], [503, "upstream_unavailable"]] as const)(
    "maps stream HTTP %s to %s", async (status, code) => {
      const request = vi.fn<typeof fetch>().mockResolvedValue(new Response("private response", { status }));
      const transport = direct(request);
      await expect(transport.openEvents(listener())).rejects.toMatchObject({ code, message: code, status });
      if (status === 401) {
        await expect(transport.openEvents(listener())).rejects.toMatchObject({ code });
        expect(request).toHaveBeenCalledTimes(1);
      }
    },
  );

  it("binds commands to independent streams opened with the same token", async () => {
    const request = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(eventFeed("first-session").response)
      .mockResolvedValueOnce(eventFeed("second-session").response)
      .mockImplementation(async () => new Response(null, { status: 202 }));
    const first = direct(request);
    const second = direct(request);
    const [firstSession, secondSession] = await Promise.all([first.openEvents(listener()), second.openEvents(listener())]);
    expect(firstSession.client_id).toBe(secondSession.client_id);

    await first.send("face.hand.list", { request_id: "first" }, signal());
    first.close();
    await second.send("face.hand.list", { request_id: "second" }, signal());

    expect(request.mock.calls.slice(2).map(([, init]) => init?.headers)).toEqual([
      { "Content-Type": "application/json", "Half-Pi-Session-ID": "first-session", Authorization: auth },
      { "Content-Type": "application/json", "Half-Pi-Session-ID": "second-session", Authorization: auth },
    ]);
  });

  it("serializes concurrent sends and bounds busy retries before sending the next command", async () => {
    vi.useFakeTimers();
    const request = vi.fn<typeof fetch>().mockResolvedValueOnce(eventFeed().response);
    const posts: string[] = [];
    request.mockImplementation(async (_url, options) => {
      posts.push(JSON.parse(String(options?.body)).request_id);
      return new Response(null, { status: posts.length <= 3 ? 503 : 202 });
    });
    const transport = direct(request);
    await transport.openEvents(listener());
    const first = transport.send("face.hand.list", { request_id: "first" }, signal());
    const second = transport.send("face.hand.list", { request_id: "second" }, signal());
    const rejected = expect(first).rejects.toMatchObject({ code: "upstream_busy", status: 503 });
    await vi.advanceTimersByTimeAsync(24);
    expect(posts).toEqual(["first"]);
    await vi.advanceTimersByTimeAsync(1);
    expect(posts).toEqual(["first", "first"]);
    await vi.advanceTimersByTimeAsync(74);
    expect(posts).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(1);
    await rejected;
    await second;
    expect(posts).toEqual(["first", "first", "first", "second"]);
  });

  it("retries transient busy and aborts both in-flight retries and queued commands on close", async () => {
    vi.useFakeTimers();
    const request = vi.fn<typeof fetch>().mockResolvedValueOnce(eventFeed().response)
      .mockResolvedValueOnce(new Response(null, { status: 503 }))
      .mockResolvedValueOnce(new Response(null, { status: 202 }))
      .mockResolvedValue(new Response(null, { status: 503 }));
    const transport = direct(request);
    await transport.openEvents(listener());
    const success = transport.send("face.hand.list", { request_id: "retry" }, signal());
    await vi.advanceTimersByTimeAsync(25);
    await success;
    const inFlight = expect(transport.send("face.hand.list", { request_id: "one" }, signal())).rejects.toMatchObject({ code: "disconnected" });
    const queued = expect(transport.send("face.hand.list", { request_id: "two" }, signal())).rejects.toMatchObject({ code: "disconnected" });
    await vi.advanceTimersByTimeAsync(1);
    transport.close();
    await Promise.all([inFlight, queued]);
    await vi.runAllTimersAsync();
    expect(request).toHaveBeenCalledTimes(4);
  });

  it("wipes authorization immediately on command 401, aborts SSE and drops queued calls", async () => {
    const request = vi.fn<typeof fetch>().mockResolvedValueOnce(eventFeed().response)
      .mockResolvedValueOnce(new Response(null, { status: 401 }));
    const transport = direct(request);
    const events = listener();
    await transport.openEvents(events);
    const send = expect(transport.send("face.hand.list", { request_id: "one" }, signal())).rejects.toMatchObject({ code: "unauthorized" });
    const queued = expect(transport.send("face.hand.list", { request_id: "two" }, signal())).rejects.toMatchObject({ code: "unauthorized" });
    await Promise.all([send, queued]);
    expect(request.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
    expect(events.onError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ code: "unauthorized" }));
    await expect(transport.openEvents(listener())).rejects.toMatchObject({ code: "unauthorized" });
    expect(request).toHaveBeenCalledTimes(2);
  });

  it("waits for HTTP 202 even when SSE acceptance and result arrive early", async () => {
    const transport = new MockMindTransport();
    const channel = new CommandChannel(transport, () => 1, () => {}, 1000);
    let posted!: () => void;
    transport.overrides.set("face.hand.list", () => new Promise<void>(resolve => { posted = resolve; }));
    const onAccepted = vi.fn();
    const terminal = vi.fn();
    const promise = channel.send("face.hand.list", { request_id: "r" }, { onAccepted }).then(terminal);
    await Promise.resolve();
    channel.receive({ type: "face.accepted", payload: { request_id: "r", operation: "hand.list" } });
    channel.receive({ type: "face.result", payload: { request_id: "r", status: "succeeded", data: { hands: [] } } });
    await Promise.resolve();
    expect(onAccepted).toHaveBeenCalledOnce();
    expect(terminal).not.toHaveBeenCalled();
    posted();
    await promise;
    expect(terminal).toHaveBeenCalledOnce();
  });
});
