import { Download, Eye, FileText } from "lucide-react";
import { useLayoutEffect, useState } from "react";
import { FaceFeature, type ArtifactRef, type ArtifactStatus } from "@half-pi/face-web-sdk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { useArtifactPreview } from "./ArtifactPreviewContext";
import { getArtifactPreviewFormat } from "./artifactPreviewFormats";

const sizeFormat = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 });

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 ** 2) return `${sizeFormat.format(bytes / 1024)} KiB`;
  return `${sizeFormat.format(bytes / 1024 ** 2)} MiB`;
}

function unavailableMessage(code: string): string | undefined {
  if (code === "artifact_gone") return "文件已过期或删除。";
  if (code === "artifact_not_found") return "文件不可用。";
}

export function ArtifactCard({ artifact }: { artifact: ArtifactRef }) {
  const state = useFaceState();
  if (!state.authenticated || !can(state, "face:sessions:read") || !supports(state, FaceFeature.Artifacts)) return null;
  const view = state.artifacts[artifact.artifact_id];
  const current = view?.conversationId === artifact.conversation_id ? view : undefined;
  const file = current?.artifact ?? artifact;
  const key = JSON.stringify([state.connectionGeneration, file.conversation_id, file.artifact_id,
    file.sha256, file.size_bytes, file.media_type, file.previewable]);
  return <ArtifactCardContent key={key} artifact={file} status={current?.status} available={ready(state)} />;
}

function ArtifactCardContent({ artifact, status, available }: {
  artifact: ArtifactRef;
  status?: ArtifactStatus;
  available: boolean;
}) {
  const { artifacts } = useSDK();
  const { artifact_id: id, media_type: mediaType, size_bytes: sizeBytes } = artifact;
  const filename = displayText(artifact.filename);
  const openPreview = useArtifactPreview();
  const format = getArtifactPreviewFormat(artifact.filename, mediaType, sizeBytes);
  const canPreview = Boolean(format && (format.kind !== "bitmap" || artifact.previewable));
  const download = useOperation();
  const [unavailableError, setUnavailableError] = useState<string>();
  const [thumbnail, setThumbnail] = useState<{ url: string; signal: AbortSignal }>();
  const [thumbnailError, setThumbnailError] = useState<AbortSignal>();
  const unavailable = status === "expired" ? "文件已过期。" : status === "deleted" ? "文件已删除。" : unavailableError;
  const thumbnailMedia = available && !unavailable && artifact.previewable && format?.kind === "bitmap"
    ? format.mediaType : undefined;
  const thumbnailURL = thumbnailMedia && !thumbnail?.signal.aborted ? thumbnail?.url : undefined;

  useLayoutEffect(() => {
    if (!thumbnailMedia) return;
    const controller = new AbortController();
    const { signal } = controller;
    let url: string | undefined;
    void artifacts.fetchBlob(id, signal).then(file => {
      if (signal.aborted) return;
      const actual = getArtifactPreviewFormat(artifact.filename, file.mediaType, file.blob.size);
      if (actual?.kind !== "bitmap" || file.mediaType !== thumbnailMedia || file.blob.type !== thumbnailMedia) {
        setThumbnailError(signal);
        return;
      }
      url = URL.createObjectURL(file.blob);
      setThumbnail({ url, signal });
    }).catch(error => {
      if (signal.aborted) return;
      const message = unavailableMessage(errorCode(error));
      if (message) setUnavailableError(message);
      else setThumbnailError(signal);
    });
    return () => {
      controller.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [artifact.filename, artifacts, id, thumbnailMedia]);

  const thumbnailImage = thumbnailURL &&
    <img src={thumbnailURL} alt={filename} className="max-h-40 max-w-full rounded-sm object-contain" />;

  return <article className="relative z-10 grid min-w-0 gap-2.5 rounded-xl border border-border bg-card p-3 text-card-foreground shadow-xs">
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
      <div className="flex size-9 shrink-0 items-center justify-center rounded-lg border border-hp-border-subtle bg-hp-sidebar text-hp-accent-text" aria-hidden="true">
        <FileText size={18} />
      </div>
      <div className="grid min-w-0 flex-1 basis-[12ch] gap-0.5 wrap-anywhere">
        <p className="text-sm font-semibold">{filename}</p>
        {artifact.title && <p className="text-xs text-hp-text-secondary">{displayText(artifact.title)}</p>}
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-hp-text-muted">
          <span className="tabular-nums">{formatSize(sizeBytes)}</span>
          {artifact.hand_id && <Badge variant="secondary" className="max-w-full whitespace-normal wrap-anywhere">
            {displayText(artifact.hand_id)}
          </Badge>}
        </div>
      </div>
      <div className="flex items-center gap-1.5">
        {openPreview && canPreview && <Button size="sm" variant="quiet" className="rounded-lg text-xs" disabled={!available || Boolean(unavailable)}
          onClick={() => openPreview(artifact)}>
          <Eye size={14} aria-hidden="true" />预览
        </Button>}
        <Button size="sm" className="rounded-lg text-xs" disabled={!available || Boolean(unavailable) || download.busy}
          onClick={() => void download.run(() => artifacts.download(id), code => {
            const message = unavailableMessage(code);
            if (message) setUnavailableError(message);
            return message ?? (code === "artifact_too_large" ? "文件超过下载大小限制。" : "下载失败，请重试。");
          })}>
          <Download size={14} aria-hidden="true" />{download.busy ? "下载中…" : "下载"}
        </Button>
      </div>
    </div>
    {thumbnailImage && (openPreview ? <Button aria-label={`放大预览 ${filename}`} variant="outline"
      className="max-w-full justify-self-start overflow-hidden rounded-lg border-border bg-hp-sidebar p-1" onClick={() => openPreview(artifact)}>
      {thumbnailImage}
    </Button> : thumbnailImage)}
    {(unavailable || download.issue) ? <p className="text-sm text-hp-warning" role="status">{unavailable ?? download.issue}</p> :
      thumbnailMedia && thumbnailError && !thumbnailError.aborted &&
        <p className="text-sm text-hp-text-secondary" role="status">无法加载缩略图。</p>}
    <details className="min-w-0 space-y-1 border-t border-hp-border-subtle pt-1.5">
      <summary className="w-fit cursor-pointer rounded-sm px-1.5 py-0.5 text-[11px] text-hp-text-muted hover:bg-accent hover:text-hp-text-secondary max-md:min-h-11 max-md:py-3">SHA-256</summary>
      <code className="font-mono text-xs text-hp-text-secondary wrap-anywhere">{artifact.sha256}</code>
    </details>
  </article>;
}
