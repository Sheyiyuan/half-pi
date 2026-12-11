import {
  FaceFeature,
  MAX_CHAT_ARTIFACT_IDS,
  validArtifactFilename,
  type ArtifactTransferProgress,
  type FaceSDKState,
  type FaceWebSDK,
} from "@half-pi/face-web-sdk";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isSafeLocalBitmap } from "@/components/agent/artifactFileVisuals";
import type { ComposerAttachment } from "@/components/agent/PromptComposer";
import { can, errorCode, ready, supports } from "../../sdk/presentation";

interface ManagedAttachment extends ComposerAttachment {
  readonly file: File;
  readonly controller?: AbortController;
}

const extensionByType: Record<string, string> = {
  "image/png": "png",
  "image/jpeg": "jpg",
  "image/webp": "webp",
  "image/gif": "gif",
  "text/plain": "txt",
  "application/pdf": "pdf",
};

const emptyAttachments: readonly ComposerAttachment[] = [];
const emptyPendingIds: ReadonlySet<string> = new Set();

let nextAttachmentSeq = 0;

function normalizeFilename(file: File, seq: number): string {
  const leaf = file.name.split(/[\\/]/).pop()?.trim() ?? "";
  if (leaf) return leaf;
  const ext = extensionByType[file.type.toLowerCase()] ?? "bin";
  return `paste-${seq}.${ext}`;
}

function uploadErrorLabel(code: string): string {
  if (code === "artifact_too_large") return "超过大小限制";
  if (code === "not_permitted" || code === "forbidden") return "没有上传权限";
  if (code === "invalid_command") return "文件名无效";
  return "上传失败";
}

function releaseAttachment(item: Pick<ManagedAttachment, "controller" | "thumbnailUrl">): void {
  item.controller?.abort();
  if (item.thumbnailUrl && typeof URL.revokeObjectURL === "function") {
    URL.revokeObjectURL(item.thumbnailUrl);
  }
}

export function canAttachFiles(state: FaceSDKState): boolean {
  return supports(state, FaceFeature.Artifacts) &&
    can(state, "face:chat") &&
    can(state, "face:sessions:write");
}

export function useComposerAttachments(sdk: FaceWebSDK, state: FaceSDKState) {
  const [byConversation, setByConversation] = useState<ReadonlyMap<string, readonly ManagedAttachment[]>>(new Map());
  const [issues, setIssues] = useState<ReadonlyMap<string, string>>(new Map());
  const mapRef = useRef(byConversation);
  const { id, isDraftNew } = state.selection;
  const attachAllowed = canAttachFiles(state);
  const maxBytes = state.capabilities?.limits.max_artifact_bytes;

  const commitMap = useCallback((next: Map<string, readonly ManagedAttachment[]>) => {
    mapRef.current = next;
    setByConversation(next);
  }, []);

  const setIssue = useCallback((conversationId: string, message?: string) => {
    setIssues(previous => {
      if (previous.get(conversationId) === message) return previous;
      const next = new Map(previous);
      if (message) next.set(conversationId, message);
      else next.delete(conversationId);
      return next;
    });
  }, []);

  const updateItem = useCallback((conversationId: string, itemId: string, patch: Partial<ManagedAttachment>) => {
    const list = mapRef.current.get(conversationId);
    if (!list) return;
    const index = list.findIndex(item => item.id === itemId);
    if (index < 0) return;
    const nextList = list.map((item, idx) => idx === index ? { ...item, ...patch } : item);
    const next = new Map(mapRef.current);
    next.set(conversationId, nextList);
    commitMap(next);
  }, [commitMap]);

  const startUpload = useCallback(async (conversationId: string, item: ManagedAttachment): Promise<string | undefined> => {
    const controller = new AbortController();
    const initialProgress: ArtifactTransferProgress = item.sizeBytes > 0
      ? { loaded: 0, total: item.sizeBytes, percent: 0 }
      : { loaded: 0 };
    updateItem(conversationId, item.id, {
      status: "uploading",
      uploadProgress: initialProgress,
      error: undefined,
      controller,
    });
    try {
      const ref = await sdk.artifacts.upload(
        conversationId,
        { blob: item.file, filename: item.filename },
        {
          signal: controller.signal,
          onProgress: progress => {
            if (!controller.signal.aborted) {
              updateItem(conversationId, item.id, { uploadProgress: progress });
            }
          },
        },
      );
      if (controller.signal.aborted) return undefined;
      updateItem(conversationId, item.id, {
        status: "ready",
        artifactId: ref.artifact_id,
        artifact: ref,
        mediaType: ref.media_type,
        uploadProgress: undefined,
        error: undefined,
        controller: undefined,
      });
      return ref.artifact_id;
    } catch (error) {
      if (controller.signal.aborted) return undefined;
      updateItem(conversationId, item.id, {
        status: "error",
        uploadProgress: undefined,
        error: uploadErrorLabel(errorCode(error)),
        controller: undefined,
      });
      return undefined;
    }
  }, [sdk, updateItem]);

  // Clear all local attachment buffers, abort uploads, and revoke ObjectURLs if credentials are cleared.
  useEffect(() => {
    if (state.authenticated) return;
    for (const list of mapRef.current.values()) {
      for (const item of list) releaseAttachment(item);
    }
    if (mapRef.current.size) commitMap(new Map());
    setIssues(previous => previous.size ? new Map() : previous);
  }, [commitMap, state.authenticated]);

  // Always revoke any active local thumbnail ObjectURLs and abort uploads on unmount.
  useEffect(() => () => {
    for (const list of mapRef.current.values()) {
      for (const item of list) releaseAttachment(item);
    }
  }, []);

  const addFiles = useCallback((incoming: readonly File[]) => {
    const current = sdk.getState();
    if (!incoming.length || !canAttachFiles(current) || !ready(current)) return;
    const conversationId = current.selection.id;
    const draft = current.selection.isDraftNew;
    const limit = current.capabilities?.limits.max_artifact_bytes;
    const existing = mapRef.current.get(conversationId) ?? [];
    const remaining = MAX_CHAT_ARTIFACT_IDS - existing.length;
    if (remaining <= 0) {
      setIssue(conversationId, `单次最多附加 ${MAX_CHAT_ARTIFACT_IDS} 个文件`);
      return;
    }
    const accepted = incoming.slice(0, remaining);
    if (incoming.length > remaining) {
      setIssue(conversationId, `单次最多附加 ${MAX_CHAT_ARTIFACT_IDS} 个文件，超出部分已忽略`);
    } else {
      setIssue(conversationId, undefined);
    }

    const created: ManagedAttachment[] = [];
    const toUpload: ManagedAttachment[] = [];
    for (const rawFile of accepted) {
      const seq = ++nextAttachmentSeq;
      const itemId = `att-${seq}`;
      const filename = normalizeFilename(rawFile, seq);
      if (!validArtifactFilename(filename)) {
        created.push({
          id: itemId, file: rawFile, filename: filename || "未命名文件",
          mediaType: rawFile.type, sizeBytes: rawFile.size, status: "error", error: "文件名无效",
        });
        continue;
      }
      if (limit !== undefined && rawFile.size > limit) {
        created.push({
          id: itemId, file: rawFile, filename,
          mediaType: rawFile.type, sizeBytes: rawFile.size, status: "error", error: "超过大小限制",
        });
        continue;
      }
      const normalized = rawFile.name === filename ? rawFile : new File([rawFile], filename, { type: rawFile.type });
      const thumbnailUrl = isSafeLocalBitmap(rawFile.type, rawFile.size) && typeof URL.createObjectURL === "function"
        ? URL.createObjectURL(rawFile) : undefined;
      const entry: ManagedAttachment = {
        id: itemId, file: normalized, filename, mediaType: rawFile.type, sizeBytes: rawFile.size,
        thumbnailUrl,
        status: draft ? "staged" : "uploading",
      };
      created.push(entry);
      if (!draft) toUpload.push(entry);
    }

    const next = new Map(mapRef.current);
    next.set(conversationId, [...existing, ...created]);
    commitMap(next);
    for (const item of toUpload) void startUpload(conversationId, item);
  }, [commitMap, sdk, setIssue, startUpload]);

  const removeAttachment = useCallback((itemId: string, conversationId = sdk.getState().selection.id) => {
    const existing = mapRef.current.get(conversationId);
    if (!existing) return;
    const target = existing.find(item => item.id === itemId);
    if (target) releaseAttachment(target);
    const filtered = existing.filter(item => item.id !== itemId);
    const next = new Map(mapRef.current);
    if (filtered.length) next.set(conversationId, filtered);
    else next.delete(conversationId);
    commitMap(next);
    if (filtered.length < MAX_CHAT_ARTIFACT_IDS) setIssue(conversationId, undefined);
  }, [commitMap, sdk, setIssue]);

  const moveConversationAttachments = useCallback((fromId: string, toId: string) => {
    if (fromId === toId) return;
    const list = mapRef.current.get(fromId);
    if (list?.length) {
      const next = new Map(mapRef.current);
      next.delete(fromId);
      next.set(toId, [...(next.get(toId) ?? []), ...list]);
      commitMap(next);
    }
    setIssues(previous => {
      const issue = previous.get(fromId);
      if (!issue) return previous;
      const next = new Map(previous);
      next.delete(fromId);
      next.set(toId, issue);
      return next;
    });
  }, [commitMap]);

  const uploadPendingForConversation = useCallback(async (conversationId: string): Promise<string[] | undefined> => {
    const list = mapRef.current.get(conversationId) ?? [];
    if (!list.length) return [];
    if (list.some(item => item.status === "error" || item.status === "uploading")) return undefined;
    const results = await Promise.all(list.map(item =>
      item.status === "ready" && item.artifactId ? Promise.resolve(item.artifactId) : startUpload(conversationId, item),
    ));
    if (results.some(id => !id)) return undefined;
    return results as string[];
  }, [startUpload]);

  const clearSubmittedArtifacts = useCallback((conversationId: string, artifactIds: readonly string[]) => {
    if (!artifactIds.length) return;
    const existing = mapRef.current.get(conversationId);
    if (!existing?.length) return;
    const submittedSet = new Set(artifactIds);
    const remaining: ManagedAttachment[] = [];
    for (const item of existing) {
      if (item.artifactId && submittedSet.has(item.artifactId)) {
        releaseAttachment(item);
      } else {
        remaining.push(item);
      }
    }
    const next = new Map(mapRef.current);
    if (remaining.length) next.set(conversationId, remaining);
    else next.delete(conversationId);
    commitMap(next);
    setIssue(conversationId, undefined);
  }, [commitMap, setIssue]);

  const attachments: readonly ComposerAttachment[] = attachAllowed
    ? (byConversation.get(id) ?? emptyAttachments)
    : emptyAttachments;
  const attachmentIssue = attachAllowed ? issues.get(id) : undefined;
  const pendingKey = attachments.flatMap(item => item.artifactId ? [item.artifactId] : []).join("\n");
  const pendingArtifactIds = useMemo<ReadonlySet<string>>(
    () => pendingKey ? new Set(pendingKey.split("\n")) : emptyPendingIds,
    [pendingKey],
  );

  return {
    canAttach: attachAllowed,
    maxArtifactBytes: maxBytes,
    isDraftNew,
    attachments,
    attachmentIssue,
    pendingArtifactIds,
    getAttachments: (conversationId: string) => mapRef.current.get(conversationId) ?? [],
    addFiles,
    removeAttachment,
    moveConversationAttachments,
    uploadPendingForConversation,
    clearSubmittedArtifacts,
  };
}
