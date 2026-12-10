import { str, utf8Bytes } from "./schema.js";
import { ArtifactRef, MAX_CHAT_ARTIFACT_IDS } from "./wire.js";

const bitmapTypes = new Set(["image/png", "image/jpeg", "image/webp", "image/gif"]);
const control = /[\u0000-\u001f\u007f-\u009f]/;
const mimeType = /^[!#$%&'*+.^_`|~\w-]+\/[!#$%&'*+.^_`|~\w-]+(?:\s*;\s*[!#$%&'*+.^_`|~\w-]+\s*=\s*(?:[!#$%&'*+.^_`|~\w-]+|"(?:[^"\\]|\\.)*"))*\s*;?$/;

export function isArtifactPreviewMediaType(value: string): boolean {
  return bitmapTypes.has(value);
}

export function validArtifactID(value: string): boolean {
  return value.startsWith("art_") && value.length > 4 && value.length <= 128 && !/[^A-Za-z0-9]/.test(value.slice(4));
}

export function validChatArtifactIDs(ids: readonly string[]): boolean {
  return ids.length <= MAX_CHAT_ARTIFACT_IDS && new Set(ids).size === ids.length && ids.every(validArtifactID);
}

export function validArtifactSHA256(value: string): boolean {
  return value.length === 64 && !/[^a-f0-9]/.test(value);
}

function validArtifactText(value: string): boolean {
  return str(value) && utf8Bytes(value) <= 1024 && !control.test(value);
}

export function validArtifactFilename(value: string): boolean {
  return validArtifactText(value) && !!value.trim() && value !== "." && value !== ".." && !/[\/\\:]/.test(value);
}

export function validArtifactRef(ref: ArtifactRef): boolean {
  const created = Date.parse(ref.created_at);
  const expires = Date.parse(ref.expires_at);
  const subMilliseconds = (value: string) => (value.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0").slice(3);
  return validArtifactID(ref.artifact_id) && validArtifactFilename(ref.filename) &&
    validArtifactSHA256(ref.sha256) && validArtifactText(ref.title ?? "") &&
    validArtifactText(ref.media_type) && mimeType.test(ref.media_type.trim()) &&
    [ref.conversation_id, ref.hand_id, ref.run_id].every(value =>
      !value || (!!value.trim() && utf8Bytes(value) <= 512 && !control.test(value))) &&
    (!ref.previewable || isArtifactPreviewMediaType(ref.media_type)) &&
    (expires > created || (expires === created && subMilliseconds(ref.expires_at) > subMilliseconds(ref.created_at)));
}

export function parseArtifactRef(content: string): ArtifactRef | undefined {
  try {
    const value: unknown = JSON.parse(content);
    return ArtifactRef(value) && validArtifactRef(value) ? value : undefined;
  } catch {
    return undefined;
  }
}
