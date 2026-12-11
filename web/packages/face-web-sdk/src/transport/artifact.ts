import { utf8Bytes } from "../protocol/schema.js";
import { isArtifactPreviewMediaType, parseArtifactRef, validArtifactFilename, validArtifactSHA256 } from "../protocol/artifacts.js";
import type { ArtifactRef } from "../protocol/wire.js";
import {
  TransportError,
  type ArtifactBlob,
  type ArtifactTransferProgress,
  type ArtifactTransferProgressCallback,
} from "./transport.js";

const binaryType = "application/octet-stream";
const maxMetadataBytes = 16 * 1024;

export function toTransferProgress(loaded: number, total?: number): ArtifactTransferProgress {
  const safeLoaded = Math.max(0, loaded);
  if (total !== undefined && Number.isFinite(total) && total > 0) {
    return {
      loaded: safeLoaded,
      total,
      percent: Math.min(100, Math.max(0, Math.round((safeLoaded / total) * 100))),
    };
  }
  return { loaded: safeLoaded };
}

export function validateUploadedArtifactText(
  raw: string,
  contentType: string | null,
  contentLength: string | null,
  status: number,
  conversationId: string,
  expectedBytes: number,
): ArtifactRef {
  const invalid = () => new TransportError("invalid_response", status);
  const mediaType = contentType?.split(";")[0]?.trim().toLowerCase();
  if (mediaType !== "application/json") throw invalid();
  if (contentLength !== null && (!/^\d+$/.test(contentLength) || Number(contentLength) > maxMetadataBytes)) {
    throw invalid();
  }
  if (utf8Bytes(raw) > maxMetadataBytes) throw invalid();
  const ref = parseArtifactRef(raw);
  if (!ref || ref.conversation_id !== conversationId || ref.direction !== "face_to_hand" || ref.size_bytes !== expectedBytes) {
    throw invalid();
  }
  return ref;
}

export async function readUploadedArtifact(
  response: Response, conversationId: string, expectedBytes: number, signal: AbortSignal,
): Promise<ArtifactRef> {
  const invalid = () => new TransportError("invalid_response", response.status);
  const reader = response.body?.getReader();
  const cancel = () => { void reader?.cancel().catch(() => {}); };
  signal.addEventListener("abort", cancel, { once: true });
  try {
    if (signal.aborted) throw new TransportError("disconnected");
    const contentType = response.headers.get("Content-Type");
    const mediaType = contentType?.split(";")[0]?.trim().toLowerCase();
    if (mediaType !== "application/json" || !reader) throw invalid();
    const length = response.headers.get("Content-Length");
    if (length !== null && (!/^\d+$/.test(length) || Number(length) > maxMetadataBytes)) throw invalid();
    const chunks: Uint8Array[] = [];
    let bytes = 0;
    for (;;) {
      const part = await reader.read();
      if (signal.aborted) throw new TransportError("disconnected");
      if (part.done) break;
      bytes += part.value.byteLength;
      if (bytes > maxMetadataBytes) throw invalid();
      chunks.push(part.value);
    }
    const combined = new Uint8Array(bytes);
    let offset = 0;
    for (const chunk of chunks) {
      combined.set(chunk, offset);
      offset += chunk.byteLength;
    }
    let raw: string;
    try {
      raw = new TextDecoder("utf-8", { fatal: true }).decode(combined);
    } catch {
      throw invalid();
    }
    return validateUploadedArtifactText(raw, contentType, length, response.status, conversationId, expectedBytes);
  } catch (error) {
    cancel();
    if (error instanceof TransportError) throw error;
    throw new TransportError(signal.aborted ? "disconnected" : "upstream_unavailable");
  } finally {
    signal.removeEventListener("abort", cancel);
    reader?.releaseLock();
  }
}

export async function readArtifact(
  response: Response,
  maxBytes: number,
  signal: AbortSignal,
  onProgress?: ArtifactTransferProgressCallback,
): Promise<ArtifactBlob> {
  const invalid = () => new TransportError("invalid_response", response.status);
  const tooLarge = () => new TransportError("artifact_too_large", response.status);
  const reader = response.body?.getReader();
  const cancel = () => { void reader?.cancel().catch(() => {}); };
  signal.addEventListener("abort", cancel, { once: true });
  try {
    if (signal.aborted) throw new TransportError("disconnected");
    const length = response.headers.get("Content-Length");
    if (length !== null && !/^\d+$/.test(length)) throw invalid();
    const declaredBytes = length === null ? undefined : Number(length);
    if (declaredBytes !== undefined && declaredBytes > maxBytes) throw tooLarge();
    const total = declaredBytes !== undefined && declaredBytes > 0 ? declaredBytes : undefined;
    const filename = attachmentFilename(response.headers.get("Content-Disposition") ?? "");
    const mediaType = response.headers.get("Content-Type") ?? binaryType;
    const etag = response.headers.get("ETag")?.match(/^"([a-f0-9]{64})"$/)?.[1];
    const sha256 = response.headers.get("X-Artifact-SHA256") ?? etag;
    if (!filename || !sha256 || !validArtifactSHA256(sha256) || (etag && etag !== sha256)) throw invalid();

    const chunks: BlobPart[] = [];
    let bytes = 0;
    let emitted = false;
    if (!reader && declaredBytes !== 0) throw invalid();
    while (reader) {
      const part = await reader.read();
      if (signal.aborted) throw new TransportError("disconnected");
      if (part.done) break;
      bytes += part.value.byteLength;
      if (bytes > maxBytes) throw tooLarge();
      if (declaredBytes !== undefined && bytes > declaredBytes) throw invalid();
      chunks.push(part.value);
      if (onProgress && part.value.byteLength > 0) {
        emitted = true;
        onProgress(toTransferProgress(bytes, total));
      }
    }
    if (declaredBytes !== undefined && bytes !== declaredBytes) throw invalid();
    if (onProgress && !emitted) {
      onProgress(toTransferProgress(bytes, total));
    }
    const blob = new Blob(chunks, { type: isArtifactPreviewMediaType(mediaType) ? mediaType : binaryType });
    return { blob, filename, mediaType, sha256 };
  } catch (error) {
    cancel();
    if (error instanceof TransportError) throw error;
    throw new TransportError(signal.aborted ? "disconnected" : "upstream_unavailable");
  } finally {
    signal.removeEventListener("abort", cancel);
    reader?.releaseLock();
  }
}

function attachmentFilename(disposition: string): string | undefined {
  // Read whole parameter values so a semicolon inside a quoted ASCII name is not treated as a delimiter.
  let ascii: string | undefined;
  for (const [, name, value] of disposition.matchAll(/;\s*([\w*.-]+)\s*=\s*("(?:[^"\\]|\\.)*"|[^;]*)/g)) {
    if (name?.toLowerCase() === "filename*" && value) {
      const extended = value.trim().match(/^UTF-8'[^']*'(.+)$/i)?.[1];
      if (extended) {
        try {
          const decoded = decodeURIComponent(extended);
          if (validArtifactFilename(decoded)) return decoded;
        } catch { /* Use the ASCII fallback for a malformed extended filename. */ }
      }
    } else if (name?.toLowerCase() === "filename" && value) {
      const trimmed = value.trim();
      const decoded = trimmed.startsWith('"') ? trimmed.slice(1, -1).replace(/\\(.)/g, "$1") : trimmed;
      if (validArtifactFilename(decoded)) ascii = decoded;
    }
  }
  return ascii;
}
