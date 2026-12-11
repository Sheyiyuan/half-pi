import { nonempty, object, utf8Bytes } from "../protocol/schema.js";
import { validArtifactFilename, validArtifactID } from "../protocol/artifacts.js";
import type { ArtifactRef } from "../protocol/wire.js";
import { commandPath, type CommandPayload, type CommandType } from "../protocol/validators.js";
import { readArtifact, readUploadedArtifact, toTransferProgress, validateUploadedArtifactText } from "./artifact.js";
import {
  SDKError,
  TransportError,
  type ArtifactBlob,
  type ArtifactTransferProgressCallback,
  type ConnectCredentials,
  type EventStreamListener,
  type FaceSession,
  type MindTransport,
} from "./transport.js";

const registeredSchema = object({ session_id: nonempty, client_id: nonempty, server_id: nonempty });
const sessionHeader = "Half-Pi-Session-ID";
const maxFrameLength = 8 * 1024 * 1024;
const retryDelays = [25, 75];

interface Connection {
  readonly controller: AbortController;
  readonly listener: EventStreamListener;
  sessionId?: string;
  tail: Promise<void>;
}

export function normalizeCredentials(value: ConnectCredentials): ConnectCredentials {
  const root = (value.serverUrl.trim() || globalThis.location?.origin || "").replace(/\/+$/, "");
  let serverUrl: string;
  try {
    // Check the raw authority before URL parsing can normalize away path segments or userinfo.
    if (!/^https?:\/\/[^/?#@\\\s]+$/i.test(root)) throw new TransportError("invalid_server_url");
    serverUrl = new URL(root).origin;
  } catch {
    throw new TransportError("invalid_server_url");
  }
  if (!/^[0-9a-f]{32}$/.test(value.token)) throw new TransportError("invalid_credentials");
  return { serverUrl, token: value.token };
}

export interface DirectMindTransportOptions {
  readonly fetch?: typeof fetch;
}

export class DirectMindTransport implements MindTransport {
  #credentials?: ConnectCredentials;
  #connection?: Connection;
  private readonly request: typeof fetch;

  constructor(options: DirectMindTransportOptions = {}) {
    this.request = options.fetch ?? ((input, init) => globalThis.fetch(input, init));
  }

  setCredentials(credentials: ConnectCredentials): void {
    const normalized = normalizeCredentials(credentials);
    this.close();
    this.#credentials = normalized;
  }

  clearCredentials(): void {
    this.#credentials = undefined;
    this.close();
  }

  close(): void {
    this.closeWith();
  }

  private closeWith(error = new TransportError("disconnected")): void {
    const previous = this.#connection;
    this.#connection = undefined;
    previous?.controller.abort(error);
  }

  openEvents(listener: EventStreamListener): Promise<FaceSession> {
    this.close();
    if (!this.#credentials) return Promise.reject(new TransportError("unauthorized"));
    const link: Connection = { controller: new AbortController(), listener, tail: Promise.resolve() };
    this.#connection = link;
    return new Promise((resolve, reject) => {
      void this.read(link, resolve).catch(cause => {
        const error = this.#connection !== link ? new TransportError("disconnected") :
          cause instanceof TransportError ? cause : new TransportError("upstream_unavailable");
        if (this.#connection === link) {
          if (error.code === "unauthorized") this.clearCredentials();
          else this.close();
          if (link.sessionId) listener.onError(error);
        }
        reject(error);
      });
    });
  }

  send<K extends CommandType>(type: K, payload: CommandPayload<K>, commandSignal: AbortSignal): Promise<void> {
    const link = this.#connection;
    if (!link?.sessionId) return Promise.reject(new TransportError("disconnected"));
    const signal = AbortSignal.any([commandSignal, link.controller.signal]);
    const path = commandPath(type);
    const body = JSON.stringify(payload);
    const posted = link.tail.then(() => this.post(link, path, body, signal));
    link.tail = posted.catch(() => {});
    return abortable(posted, signal);
  }

  fetchArtifact(
    artifactId: string,
    maxBytes: number,
    callerSignal?: AbortSignal,
    onProgress?: ArtifactTransferProgressCallback,
  ): Promise<ArtifactBlob> {
    if (!validArtifactID(artifactId)) return Promise.reject(new SDKError("invalid_command"));
    const link = this.#connection;
    if (!link?.sessionId) return Promise.reject(new TransportError("disconnected"));
    const signal = callerSignal ? AbortSignal.any([callerSignal, link.controller.signal]) : link.controller.signal;
    return abortable(this.getArtifact(link, artifactId, maxBytes, signal, onProgress), signal);
  }

  uploadArtifact(
    conversationId: string,
    blob: Blob,
    filename: string,
    callerSignal?: AbortSignal,
    onProgress?: ArtifactTransferProgressCallback,
  ): Promise<ArtifactRef> {
    if (!conversationId.trim() || utf8Bytes(conversationId) > 512 || /[\u0000-\u001f\u007f-\u009f]/.test(conversationId) ||
      !validArtifactFilename(filename)) {
      return Promise.reject(new SDKError("invalid_command"));
    }
    const link = this.#connection;
    if (!link?.sessionId) return Promise.reject(new TransportError("disconnected"));
    const signal = callerSignal ? AbortSignal.any([callerSignal, link.controller.signal]) : link.controller.signal;
    const operation = onProgress && typeof XMLHttpRequest !== "undefined"
      ? this.postArtifactXHR(link, conversationId, blob, filename, signal, onProgress)
      : this.postArtifact(link, conversationId, blob, filename, signal);
    return abortable(operation, signal);
  }

  private async getArtifact(
    link: Connection,
    artifactId: string,
    maxBytes: number,
    signal: AbortSignal,
    onProgress?: ArtifactTransferProgressCallback,
  ): Promise<ArtifactBlob> {
    if (signal.aborted) throw new TransportError("disconnected");
    const response = await this.fetch("/api/v1/artifacts/" + encodeURIComponent(artifactId), { method: "GET", signal });
    if (this.#connection !== link) {
      void response.body?.cancel().catch(() => {});
      throw new TransportError("disconnected");
    }
    if (response.status === 401) throw this.endLink(link, "unauthorized", 401);
    if (response.status === 404) throw new TransportError("artifact_not_found", 404);
    if (response.status === 410) throw new TransportError("artifact_gone", 410);
    if (response.status !== 200) throw new TransportError("http_error", response.status);
    return readArtifact(response, maxBytes, signal, onProgress);
  }

  private async postArtifact(
    link: Connection, conversationId: string, blob: Blob, filename: string, signal: AbortSignal,
  ): Promise<ArtifactRef> {
    if (signal.aborted) throw new TransportError("disconnected");
    const body = new FormData();
    body.set("conversation_id", conversationId);
    body.set("file", blob, filename);
    const response = await this.fetch("/api/v1/artifacts", { method: "POST", body, signal }, true);
    if (this.#connection !== link) {
      void response.body?.cancel().catch(() => {});
      throw new TransportError("disconnected");
    }
    if (response.status === 401) throw this.endLink(link, "unauthorized", 401);
    if (response.status === 404) throw new TransportError("artifact_not_found", 404);
    if (response.status === 413) throw new TransportError("artifact_too_large", 413);
    if (response.status !== 201 && response.status !== 200) throw new TransportError("http_error", response.status);
    return readUploadedArtifact(response, conversationId, blob.size, signal);
  }

  private postArtifactXHR(
    link: Connection,
    conversationId: string,
    blob: Blob,
    filename: string,
    signal: AbortSignal,
    onProgress: ArtifactTransferProgressCallback,
  ): Promise<ArtifactRef> {
    if (signal.aborted) return Promise.reject(new TransportError("disconnected"));
    const credentials = this.#credentials;
    if (!credentials) return Promise.reject(new TransportError("unauthorized"));
    const url = credentials.serverUrl + "/api/v1/artifacts";

    return new Promise<ArtifactRef>((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      let settled = false;
      const abort = () => {
        try {
          xhr.abort();
        } catch { /* ignore */ }
        fail(signal.reason instanceof TransportError ? signal.reason : new TransportError("disconnected"));
      };
      const cleanup = () => {
        signal.removeEventListener("abort", abort);
        if (xhr.upload) xhr.upload.onprogress = null;
        xhr.onload = null;
        xhr.onerror = null;
        xhr.onabort = null;
        xhr.ontimeout = null;
      };
      const done = (ref: ArtifactRef) => {
        if (settled) return;
        settled = true;
        cleanup();
        resolve(ref);
      };
      const fail = (error: TransportError) => {
        if (settled) return;
        settled = true;
        cleanup();
        reject(error);
      };

      signal.addEventListener("abort", abort, { once: true });

      if (xhr.upload) {
        xhr.upload.onprogress = (event: ProgressEvent) => {
          if (settled || signal.aborted || this.#connection !== link) return;
          const total = event.lengthComputable && event.total > 0 ? event.total : undefined;
          onProgress(toTransferProgress(event.loaded, total));
        };
      }

      xhr.onabort = () => fail(new TransportError("disconnected"));
      xhr.onerror = () => fail(new TransportError(signal.aborted ? "disconnected" : "upstream_unavailable"));
      xhr.ontimeout = () => fail(new TransportError(signal.aborted ? "disconnected" : "upstream_unavailable"));
      xhr.onload = () => {
        if (settled) return;
        if (this.#connection !== link || signal.aborted) {
          fail(new TransportError("disconnected"));
          return;
        }
        if (xhr.responseURL && xhr.responseURL !== url) {
          fail(new TransportError("upstream_unavailable"));
          return;
        }
        if (xhr.status === 401) {
          fail(this.endLink(link, "unauthorized", 401));
          return;
        }
        if (xhr.status === 404) {
          fail(new TransportError("artifact_not_found", 404));
          return;
        }
        if (xhr.status === 413) {
          fail(new TransportError("artifact_too_large", 413));
          return;
        }
        if (xhr.status !== 201 && xhr.status !== 200) {
          fail(new TransportError("http_error", xhr.status));
          return;
        }
        try {
          const raw = typeof xhr.responseText === "string" ? xhr.responseText : "";
          const ref = validateUploadedArtifactText(
            raw,
            xhr.getResponseHeader("Content-Type"),
            xhr.getResponseHeader("Content-Length"),
            xhr.status,
            conversationId,
            blob.size,
          );
          done(ref);
        } catch (error) {
          fail(error instanceof TransportError ? error : new TransportError("invalid_response", xhr.status));
        }
      };

      try {
        xhr.open("POST", url, true);
        xhr.withCredentials = false;
        xhr.responseType = "text";
        xhr.setRequestHeader("Authorization", `Bearer ${credentials.token}`);
        const asciiHeaderSafe = /^[\x20-\x7e]+$/.test(conversationId) && /^[\x20-\x7e]+$/.test(filename);
        if (asciiHeaderSafe) {
          xhr.setRequestHeader("Content-Type", "application/octet-stream");
          xhr.setRequestHeader("X-Conversation-ID", conversationId);
          xhr.setRequestHeader("X-Filename", filename);
          xhr.send(blob);
        } else {
          const form = new FormData();
          form.set("conversation_id", conversationId);
          form.set("file", blob, filename);
          xhr.send(form);
        }
      } catch {
        fail(new TransportError(signal.aborted ? "disconnected" : "upstream_unavailable"));
      }
    });
  }

  private async read(link: Connection, registered: (session: FaceSession) => void): Promise<void> {
    const signal = link.controller.signal;
    const response = await this.fetch("/api/v1/events", {
      method: "GET", headers: { Accept: "text/event-stream" }, signal,
    });
    if (signal.aborted) throw new TransportError("disconnected");
    if (response.status !== 200) {
      const code = response.status === 401 ? "unauthorized" :
        response.status === 503 ? "upstream_unavailable" : "http_error";
      throw new TransportError(code, response.status);
    }
    if (!response.body || response.headers.get("Content-Type")?.split(";")[0]?.trim().toLowerCase() !== "text/event-stream") {
      throw new TransportError("invalid_response");
    }
    const header = response.headers.get(sessionHeader);
    const reader = response.body.getReader();
    const cancel = () => { void reader.cancel().catch(() => {}); };
    signal.addEventListener("abort", cancel, { once: true });
    const decoder = new TextDecoder("utf-8");
    const frames = new SSEFrames((type, data) => {
      if (signal.aborted) return;
      if (link.sessionId) {
        link.listener.onEvent(type, data);
        return;
      }
      let value: unknown;
      try { value = JSON.parse(data); } catch { throw new TransportError("invalid_response"); }
      if (type !== "registered" || !registeredSchema(value) || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(value.client_id) ||
          !/^[\x21-\x7e]+$/.test(value.session_id) ||
          (header !== null && header !== value.session_id)) throw new TransportError("invalid_response");
      link.sessionId = value.session_id;
      registered(value);
    });
    try {
      while (!signal.aborted) {
        const chunk = await reader.read();
        if (chunk.done) {
          frames.push(decoder.decode());
          break;
        }
        frames.push(decoder.decode(chunk.value, { stream: true }));
      }
      throw new TransportError("upstream_unavailable");
    } finally {
      signal.removeEventListener("abort", cancel);
      cancel();
      reader.releaseLock();
    }
  }

  private async post(link: Connection, path: string, body: string, signal: AbortSignal): Promise<void> {
    for (let attempt = 0; ; attempt++) {
      if (signal.aborted) throw new TransportError("disconnected");
      const response = await this.fetch("/api/v1/" + path, {
        method: "POST", headers: { "Content-Type": "application/json", [sessionHeader]: link.sessionId! },
        body, signal,
      });
      if (this.#connection !== link) throw new TransportError("disconnected");
      if (response.status === 401 || response.status === 409) {
        throw this.endLink(link, response.status === 401 ? "unauthorized" : "disconnected", response.status);
      }
      if (signal.aborted) throw new TransportError("disconnected");
      if (response.status === 202) return;
      if (response.status !== 503) throw new TransportError("http_error", response.status);
      const delay = retryDelays[attempt];
      if (delay === undefined) throw new TransportError("upstream_busy", 503);
      await wait(delay, signal);
    }
  }

  private endLink(link: Connection, code: "unauthorized" | "disconnected", status: number): TransportError {
    const error = new TransportError(code, status);
    if (code === "unauthorized") this.#credentials = undefined;
    this.closeWith(error);
    link.listener.onError(error);
    return error;
  }

  private async fetch(path: string, init: RequestInit, keepBody = init.method === "GET"): Promise<Response> {
    if (!this.#credentials) throw new TransportError("unauthorized");
    try {
      const response = await this.request(this.#credentials.serverUrl + path, {
        ...init, cache: "no-store", credentials: "omit", redirect: "error",
        headers: { ...init.headers, Authorization: `Bearer ${this.#credentials.token}` },
      });
      if (!keepBody || (response.status !== 200 && response.status !== 201)) {
        void response.body?.cancel().catch(() => {});
      }
      return response;
    } catch {
      throw new TransportError(init.signal?.aborted ? "disconnected" : "upstream_unavailable");
    }
  }
}

// Holds only a partial line and the current event. A CR at a chunk boundary is
// consumed with its LF when the next chunk arrives.
class SSEFrames {
  private line = "";
  private type = "";
  private data: string[] = [];
  private length = 0;
  private skipLF = false;
  constructor(private readonly dispatch: (type: string, data: string) => void) {}

  push(chunk: string): void {
    if (!chunk) return;
    let offset = this.skipLF && chunk[0] === "\n" ? 1 : 0;
    this.skipLF = false;
    for (let i = offset; i < chunk.length; i++) {
      const char = chunk[i];
      if (char !== "\n" && char !== "\r") continue;
      this.line += chunk.slice(offset, i);
      this.consumeLine();
      this.line = "";
      if (char === "\r") {
        if (chunk[i + 1] === "\n") i++;
        else if (i + 1 === chunk.length) this.skipLF = true;
      }
      offset = i + 1;
    }
    this.line += chunk.slice(offset);
    if (this.line.length > maxFrameLength) throw new TransportError("invalid_response");
  }

  private consumeLine(): void {
    if (!this.line) {
      if (this.data.length) this.dispatch(this.type || "message", this.data.join("\n"));
      this.type = "";
      this.data = [];
      this.length = 0;
      return;
    }
    const colon = this.line.indexOf(":");
    const field = colon < 0 ? this.line : this.line.slice(0, colon);
    const value = colon < 0 ? "" : this.line.slice(colon + 1).replace(/^ /, "");
    if (field === "event") this.type = value;
    if (field === "data") {
      this.length += value.length + 1;
      if (this.length > maxFrameLength) throw new TransportError("invalid_response");
      this.data.push(value);
    }
  }
}

function abortable<T>(operation: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(signal.reason instanceof TransportError ? signal.reason : new TransportError("disconnected"));
    if (signal.aborted) abort();
    else signal.addEventListener("abort", abort, { once: true });
    void operation.then(resolve, reject).finally(() => signal.removeEventListener("abort", abort));
  });
}

function wait(ms: number, signal: AbortSignal): Promise<void> {
  let timer: ReturnType<typeof setTimeout>;
  return abortable(new Promise<void>(resolve => { timer = setTimeout(resolve, ms); }), signal)
    .finally(() => clearTimeout(timer));
}
