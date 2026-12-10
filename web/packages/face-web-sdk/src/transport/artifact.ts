import { isArtifactPreviewMediaType, validArtifactFilename, validArtifactSHA256 } from "../protocol/artifacts.js";
import { TransportError, type ArtifactBlob } from "./transport.js";

const binaryType = "application/octet-stream";

export async function readArtifact(response: Response, maxBytes: number, signal: AbortSignal): Promise<ArtifactBlob> {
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
    const filename = attachmentFilename(response.headers.get("Content-Disposition") ?? "");
    const mediaType = response.headers.get("Content-Type") ?? binaryType;
    const etag = response.headers.get("ETag")?.match(/^"([a-f0-9]{64})"$/)?.[1];
    const sha256 = response.headers.get("X-Artifact-SHA256") ?? etag;
    if (!filename || !sha256 || !validArtifactSHA256(sha256) || (etag && etag !== sha256)) throw invalid();

    const chunks: BlobPart[] = [];
    let bytes = 0;
    if (!reader && declaredBytes !== 0) throw invalid();
    while (reader) {
      const part = await reader.read();
      if (signal.aborted) throw new TransportError("disconnected");
      if (part.done) break;
      bytes += part.value.byteLength;
      if (bytes > maxBytes) throw tooLarge();
      if (declaredBytes !== undefined && bytes > declaredBytes) throw invalid();
      chunks.push(part.value);
    }
    if (declaredBytes !== undefined && bytes !== declaredBytes) throw invalid();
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
