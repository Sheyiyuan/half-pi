import type { Engine } from "../engine/sdk.js";
import { utf8Bytes } from "../protocol/schema.js";
import { parseArtifactRef, validArtifactFilename, validArtifactID, validArtifactRef } from "../protocol/artifacts.js";
import { FaceFeature, type ArtifactRef } from "../protocol/wire.js";
import {
  SDKError,
  TransportError,
  type ArtifactTransferOptions,
  type MindTransport,
} from "../transport/transport.js";
import { hasScope } from "./reducer.js";
import type { ArtifactView } from "./state.js";

export type ArtifactUploadFile = (Blob & { readonly name: string }) | {
  readonly blob: Blob;
  readonly filename: string;
};

const defaultMaxBytes = 50 * 1024 * 1024;
const maxSupportedBytes = 256 * 1024 * 1024;

function isAbortSignal(value: unknown): value is AbortSignal {
  return Boolean(
    value &&
    typeof value === "object" &&
    "aborted" in value &&
    typeof (value as AbortSignal).addEventListener === "function",
  );
}

function normalizeTransferOptions(input?: AbortSignal | ArtifactTransferOptions): ArtifactTransferOptions {
  if (!input) return {};
  if (isAbortSignal(input)) return { signal: input };
  return input;
}

function artifactEntry(artifact: ArtifactRef, status: ArtifactView["status"] = "ready"): [string, ArtifactView] {
  return [artifact.artifact_id, { artifact, conversationId: artifact.conversation_id, status }];
}

export class ArtifactsActions {
  private controller = new AbortController();

  constructor(
    private readonly engine: Engine,
    private readonly transport: MindTransport,
    private readonly invalidateCredentials: () => void,
  ) {}

  readonly list = async (conversationId: string, cursor?: string) => {
    const generation = this.engine.ready("face:sessions:read", FaceFeature.Artifacts);
    const page = await this.engine.data("artifact.list", { conversation_id: conversationId, cursor });
    this.engine.checkGeneration(generation);
    if (page.artifacts.some(a => a.conversation_id !== conversationId)) throw new SDKError("invalid_response");
    this.engine.dispatch({ type: "artifacts", entries: page.artifacts.map(artifact => artifactEntry(artifact)) });
    return page;
  };

  readonly get = async (artifactId: string) => {
    const generation = this.engine.ready("face:sessions:read", FaceFeature.Artifacts);
    const conversationId = this.conversationId(artifactId);
    const result = await this.engine.data("artifact.get", { conversation_id: conversationId, artifact_id: artifactId });
    this.engine.checkGeneration(generation);
    if (result.artifact.artifact_id !== artifactId || result.artifact.conversation_id !== conversationId) {
      throw new SDKError("invalid_response");
    }
    this.engine.dispatch({ type: "artifacts", entries: [artifactEntry(result.artifact, result.status)] });
    return result;
  };

  readonly delete = async (artifactId: string) => {
    const generation = this.engine.ready("face:sessions:read", FaceFeature.Artifacts);
    const conversationId = this.conversationId(artifactId);
    const result = await this.engine.data("artifact.delete", { conversation_id: conversationId, artifact_id: artifactId });
    this.engine.checkGeneration(generation);
    if (result.artifact_id !== artifactId) throw new SDKError("invalid_response");
    this.engine.dispatch({ type: "artifacts", entries: [[artifactId, { conversationId, status: result.status }]] });
    return result;
  };

  readonly fetchBlob = async (artifactId: string, signalOrOptions?: AbortSignal | ArtifactTransferOptions) => {
    const { signal, onProgress } = normalizeTransferOptions(signalOrOptions);
    const generation = this.engine.ready("face:sessions:read", FaceFeature.Artifacts);
    if (!validArtifactID(artifactId)) throw new SDKError("invalid_command");
    if (!this.transport.fetchArtifact) throw new SDKError("feature_unavailable");
    if (signal?.aborted) throw new TransportError("disconnected");
    const advertised = this.engine.state().capabilities?.limits.max_artifact_bytes;
    const known = this.findKnownArtifact(artifactId);
    const maxBytes = Math.min(advertised ?? defaultMaxBytes, maxSupportedBytes, known?.artifact?.size_bytes ?? Infinity);
    const active = this.controller.signal;
    const transferSignal = signal ? AbortSignal.any([signal, active]) : active;
    try {
      const response = onProgress
        ? await this.transport.fetchArtifact(artifactId, maxBytes, transferSignal, onProgress)
        : await this.transport.fetchArtifact(artifactId, maxBytes, transferSignal);
      this.engine.checkGeneration(generation);
      if (transferSignal.aborted) throw new TransportError("disconnected");
      if (response.blob.size > maxBytes) throw new TransportError("artifact_too_large", 200);
      const artifact = known?.artifact;
      if (artifact && (artifact.size_bytes !== response.blob.size || artifact.sha256 !== response.sha256)) {
        throw new TransportError("invalid_response", 200);
      }
      return response;
    } catch (error) {
      if (this.engine.generation() === generation && error instanceof TransportError) {
        if (error.code === "unauthorized") this.invalidateCredentials();
        if (error.code === "artifact_gone") {
          if (known) {
            this.engine.dispatch({ type: "artifacts", entries: [[artifactId, { ...known, status: "expired" }]] });
          }
        }
      }
      throw error;
    }
  };

  readonly download = async (artifactId: string, options?: ArtifactTransferOptions): Promise<void> => {
    const generation = this.engine.generation();
    const { blob, filename } = await this.fetchBlob(artifactId, options);
    this.engine.checkGeneration(generation);
    if (options?.signal?.aborted) throw new TransportError("disconnected");
    const link = document.createElement("a");
    const url = URL.createObjectURL(blob);
    try {
      link.href = url;
      link.download = filename;
      document.body.append(link);
      link.click();
    } finally {
      link.remove();
      URL.revokeObjectURL(url);
    }
  };

  readonly upload = async (
    conversationId: string,
    file: ArtifactUploadFile,
    signalOrOptions?: AbortSignal | ArtifactTransferOptions,
  ): Promise<ArtifactRef> => {
    const { signal, onProgress } = normalizeTransferOptions(signalOrOptions);
    const generation = this.engine.ready("face:chat", FaceFeature.Artifacts);
    const state = this.engine.state();
    if (!hasScope(state, "face:sessions:write")) throw new SDKError("not_permitted");
    const blob = file instanceof Blob ? file : file?.blob;
    const filename = (file instanceof Blob ? file.name : file?.filename) ?? "";
    if (!conversationId.trim() || utf8Bytes(conversationId) > 512 || /[\u0000-\u001f\u007f-\u009f]/.test(conversationId) ||
      (state.selection.isDraftNew && conversationId === state.selection.id) ||
      !(blob instanceof Blob) || !validArtifactFilename(filename)) {
      throw new SDKError("invalid_command");
    }
    if (!this.transport.uploadArtifact) throw new SDKError("feature_unavailable");
    if (signal?.aborted) throw new TransportError("disconnected");
    const advertised = state.capabilities?.limits.max_artifact_bytes;
    const maxBytes = Math.min(advertised ?? defaultMaxBytes, maxSupportedBytes);
    if (blob.size > maxBytes) throw new TransportError("artifact_too_large", 413);
    const active = this.controller.signal;
    const transferSignal = signal ? AbortSignal.any([signal, active]) : active;
    try {
      const artifact = onProgress
        ? await this.transport.uploadArtifact(conversationId, blob, filename, transferSignal, onProgress)
        : await this.transport.uploadArtifact(conversationId, blob, filename, transferSignal);
      this.engine.checkGeneration(generation);
      if (transferSignal.aborted) throw new TransportError("disconnected");
      if (!validArtifactRef(artifact) || artifact.conversation_id !== conversationId ||
        artifact.direction !== "face_to_hand" || artifact.size_bytes !== blob.size) {
        throw new TransportError("invalid_response", 201);
      }
      this.engine.dispatch({ type: "artifacts", entries: [artifactEntry(artifact)] });
      return artifact;
    } catch (error) {
      if (this.engine.generation() === generation && error instanceof TransportError && error.code === "unauthorized") {
        this.invalidateCredentials();
      }
      throw error;
    }
  };

  onConnectionChanged(error?: Error): void {
    this.controller.abort(error);
    this.controller = new AbortController();
  }

  private conversationId(artifactId: string): string {
    const known = this.findKnownArtifact(artifactId);
    if (known) return known.conversationId;
    const selection = this.engine.state().selection;
    if (selection.isDraftNew) throw new SDKError("invalid_command");
    return selection.id;
  }

  private findKnownArtifact(artifactId: string): Pick<ArtifactView, "artifact" | "conversationId"> | undefined {
    const state = this.engine.state();
    const known = state.artifacts[artifactId];
    if (known?.artifact) return known;
    for (const [conversationId, timeline] of Object.entries(state.timelines)) {
      if (!timeline) continue;
      const outputs = [
        ...timeline.toolHistory.map(tool => tool.result),
        ...timeline.liveTools.map(tool => tool.completed?.result),
      ];
      for (const output of outputs) {
        for (const block of output?.blocks ?? []) {
          const artifact = block.kind === "artifact" ? parseArtifactRef(block.content) : undefined;
          if (artifact?.artifact_id === artifactId) return { artifact, conversationId };
        }
      }
    }
    return known;
  }
}
