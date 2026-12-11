import { Download, Eye } from "lucide-react";
import { useLayoutEffect, useState } from "react";
import { FaceFeature, type ArtifactRef, type ArtifactStatus, type ArtifactTransferProgress } from "@half-pi/face-web-sdk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, formatBytes, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { canPreviewArtifactRef, getArtifactFileVisual } from "./artifactFileVisuals";
import { useArtifactPreview } from "./ArtifactPreviewContext";
import { getArtifactPreviewFormat } from "./artifactPreviewFormats";
import { ArtifactTransferProgressBar } from "./ArtifactTransferProgressBar";

function unavailableMessage(code: string): string | undefined {
  if (code === "artifact_gone") return "文件已过期或删除。";
  if (code === "artifact_not_found") return "文件不可用。";
}

function useBitmapThumbnail(artifact: ArtifactRef, status: ArtifactStatus | undefined, available: boolean) {
  const { artifacts } = useSDK();
  const { artifact_id: id, media_type: mediaType, size_bytes: sizeBytes } = artifact;
  const format = getArtifactPreviewFormat(artifact.filename, mediaType, sizeBytes);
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

  return { unavailable, setUnavailableError, thumbnailMedia, thumbnailURL, thumbnailError };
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
  const canPreview = canPreviewArtifactRef(artifact);
  const visual = getArtifactFileVisual(artifact.filename, mediaType, sizeBytes);
  const FileIcon = visual.Icon;
  const download = useOperation();
  const [downloadProgress, setDownloadProgress] = useState<ArtifactTransferProgress>();
  const { unavailable, setUnavailableError, thumbnailMedia, thumbnailURL, thumbnailError } =
    useBitmapThumbnail(artifact, status, available);

  const thumbnailImage = thumbnailURL &&
    <img src={thumbnailURL} alt={filename} className="max-h-40 max-w-full rounded-md object-contain" />;

  return <article data-file-category={visual.category}
    className="relative z-10 grid min-w-0 gap-2.5 rounded-xl border border-border bg-card p-3 text-card-foreground shadow-xs">
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
      <div className={cn(
        "flex size-9 shrink-0 items-center justify-center rounded-lg border border-hp-border-subtle bg-hp-sidebar",
        visual.category === "spreadsheet" ? "text-hp-success" :
          visual.category === "pdf" ? "text-hp-warning" :
            "text-hp-accent-text",
      )} aria-hidden="true">
        <FileIcon size={18} />
      </div>
      <div className="grid min-w-0 flex-1 basis-[12ch] gap-0.5 wrap-anywhere">
        <p className="text-sm font-semibold">{filename}</p>
        {artifact.title && <p className="text-xs text-hp-text-secondary">{displayText(artifact.title)}</p>}
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-hp-text-muted">
          <Badge variant="secondary" className="min-h-[18px] px-1.5 text-[10px] font-semibold">
            {visual.badge}
          </Badge>
          <span className="tabular-nums">{formatBytes(sizeBytes)}</span>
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
          onClick={() => {
            setDownloadProgress({
              loaded: 0,
              ...(sizeBytes > 0 ? { total: sizeBytes, percent: 0 } : {}),
            });
            void download.run(
              () => artifacts.download(id, { onProgress: progress => setDownloadProgress(progress) }),
              code => {
                const message = unavailableMessage(code);
                if (message) setUnavailableError(message);
                return message ?? (code === "artifact_too_large" ? "文件超过下载大小限制。" : "下载失败，请重试。");
              },
            ).finally(() => setDownloadProgress(undefined));
          }}>
          <Download size={14} aria-hidden="true" />{download.busy ? "下载中…" : "下载"}
        </Button>
      </div>
    </div>
    {download.busy && (
      <ArtifactTransferProgressBar
        label={`下载进度 ${filename}`}
        progress={downloadProgress}
        fallbackTotal={sizeBytes}
      />
    )}
    {thumbnailImage && (openPreview ? <Button aria-label={`放大预览 ${filename}`} variant="outline"
      className="max-w-full justify-self-start overflow-hidden rounded-lg border-hp-border-subtle bg-hp-sidebar p-1.5 shadow-xs" onClick={() => openPreview(artifact)}>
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

export function UserAttachmentCard({ artifact }: { artifact: ArtifactRef }) {
  const state = useFaceState();
  if (!state.authenticated || !can(state, "face:sessions:read") || !supports(state, FaceFeature.Artifacts)) return null;
  const view = state.artifacts[artifact.artifact_id];
  const current = view?.conversationId === artifact.conversation_id ? view : undefined;
  const file = current?.artifact ?? artifact;
  const key = JSON.stringify([state.connectionGeneration, file.conversation_id, file.artifact_id,
    file.sha256, file.size_bytes, file.media_type, file.previewable]);
  return <UserAttachmentCardContent key={key} artifact={file} status={current?.status} available={ready(state)} />;
}

function UserAttachmentCardContent({ artifact, status, available }: {
  artifact: ArtifactRef;
  status?: ArtifactStatus;
  available: boolean;
}) {
  const { artifacts } = useSDK();
  const filename = displayText(artifact.filename) || "附件";
  const openPreview = useArtifactPreview();
  const canPreview = Boolean(openPreview && canPreviewArtifactRef(artifact));
  const visual = getArtifactFileVisual(artifact.filename, artifact.media_type, artifact.size_bytes);
  const FileIcon = visual.Icon;
  const download = useOperation();
  const { unavailable, setUnavailableError, thumbnailURL } = useBitmapThumbnail(artifact, status, available);
  const disabled = !available || Boolean(unavailable) || download.busy;

  function activate() {
    if (disabled) return;
    if (canPreview && openPreview) {
      openPreview(artifact);
      return;
    }
    void download.run(() => artifacts.download(artifact.artifact_id), code => {
      const message = unavailableMessage(code);
      if (message) setUnavailableError(message);
      return message ?? "下载失败";
    });
  }

  if (thumbnailURL) {
    return <button type="button" data-file-category={visual.category}
      aria-label={canPreview ? `预览附件 ${filename}` : `下载附件 ${filename}`}
      disabled={disabled}
      onClick={activate}
      className="group/att flex max-w-60 min-w-0 flex-col overflow-hidden rounded-xl border border-border bg-card p-1 text-start shadow-xs transition-colors hover:not-disabled:border-hp-accent/45 focus-visible:shadow-[var(--hp-focus-ring)]">
      <img src={thumbnailURL} alt={filename} className="max-h-36 w-full rounded-lg bg-hp-sidebar object-cover" />
      <span className="flex w-full min-w-0 items-center justify-between gap-1.5 px-1.5 pt-1 pb-0.5 text-[11px]">
        <span className="min-w-0 truncate font-medium text-foreground">{filename}</span>
        <span className="shrink-0 tabular-nums text-hp-text-muted">{formatBytes(artifact.size_bytes)}</span>
      </span>
    </button>;
  }

  return <button type="button" data-file-category={visual.category}
    aria-label={canPreview ? `预览附件 ${filename}` : `下载附件 ${filename}`}
    disabled={disabled}
    onClick={activate}
    className="flex max-w-full min-w-0 items-center gap-2 rounded-xl border border-border bg-card px-2.5 py-2 text-start text-xs shadow-xs transition-colors hover:not-disabled:border-hp-accent/45 hover:not-disabled:bg-hp-surface-hover focus-visible:shadow-[var(--hp-focus-ring)]">
    <span className={cn(
      "flex size-8 shrink-0 items-center justify-center rounded-lg border border-hp-border-subtle bg-hp-sidebar",
      visual.category === "spreadsheet" ? "text-hp-success" :
        visual.category === "pdf" ? "text-hp-warning" :
          "text-hp-accent-text",
    )} aria-hidden="true">
      <FileIcon size={16} />
    </span>
    <span className="grid min-w-0 gap-0.5">
      <span className="max-w-[24ch] min-w-0 truncate font-medium text-foreground" title={filename}>{filename}</span>
      <span className="flex items-center gap-1.5 text-[11px] text-hp-text-muted">
        <Badge variant="secondary" className="min-h-4 px-1 py-0 text-[10px] font-semibold">{visual.badge}</Badge>
        <span className="tabular-nums">{formatBytes(artifact.size_bytes)}</span>
        {unavailable && <span className="text-hp-warning">{unavailable}</span>}
      </span>
    </span>
  </button>;
}
