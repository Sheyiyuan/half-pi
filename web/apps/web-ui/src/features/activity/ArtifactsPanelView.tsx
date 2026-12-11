import { FaceFeature, type ArtifactDirection, type ArtifactRef, type ArtifactStatus, type ArtifactTransferProgress } from "@half-pi/face-web-sdk";
import { Download, Eye, Trash2 } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { canPreviewArtifactRef, getArtifactFileVisual } from "@/components/agent/artifactFileVisuals";
import { useArtifactPreview } from "@/components/agent/ArtifactPreviewContext";
import { ArtifactTransferProgressBar } from "@/components/agent/ArtifactTransferProgressBar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, formatBytes, ready, supports } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";

type ArtifactFilter = "all" | ArtifactDirection;

interface MergedArtifactItem {
  readonly artifact: ArtifactRef;
  readonly status: ArtifactStatus;
}

function unavailableDownloadMessage(code: string): string | undefined {
  if (code === "artifact_gone") return "文件已过期或删除。";
  if (code === "artifact_not_found") return "文件不可用。";
}

function computeExpiryState(artifact: ArtifactRef, status: ArtifactStatus, locallyExpired: boolean): {
  expired: boolean;
  label?: string;
} {
  if (locallyExpired || status === "expired") {
    return { expired: true, label: "已过期" };
  }
  const expiresMs = Date.parse(artifact.expires_at);
  if (!Number.isFinite(expiresMs)) {
    return { expired: false };
  }
  const remainingMs = expiresMs - Date.now();
  if (remainingMs <= 0) {
    return { expired: true, label: "已过期" };
  }
  const minutes = Math.ceil(remainingMs / 60_000);
  if (minutes < 60) {
    return { expired: false, label: `${Math.max(1, minutes)} 分钟后过期` };
  }
  const hours = Math.ceil(remainingMs / 3_600_000);
  if (hours < 24) {
    return { expired: false, label: `${hours} 小时后过期` };
  }
  const days = Math.ceil(remainingMs / 86_400_000);
  if (days <= 30) {
    return { expired: false, label: `${days} 天后过期` };
  }
  return { expired: false, label: `有效期至 ${new Date(expiresMs).toLocaleDateString("zh-CN")}` };
}

export function ArtifactsPanelView({ conversationId }: { conversationId?: string }) {
  const sdk = useSDK();
  const state = useFaceState();
  const loadMoreOp = useOperation();
  const allowed = can(state, "face:sessions:read") && supports(state, FaceFeature.Artifacts);
  const canWrite = can(state, "face:sessions:write");
  const available = ready(state);

  const [fetched, setFetched] = useState<{
    conversationId: string;
    items: readonly ArtifactRef[];
    nextCursor?: string;
    loading: boolean;
    issue?: string;
  }>();
  const [filterState, setFilterState] = useState<{ conversationId?: string; filter: ArtifactFilter }>({
    conversationId,
    filter: "all",
  });
  const [deletedByConversation, setDeletedByConversation] = useState<ReadonlyMap<string, ReadonlySet<string>>>(new Map());
  const [expiredByConversation, setExpiredByConversation] = useState<ReadonlyMap<string, ReadonlySet<string>>>(new Map());

  const activeFilter: ArtifactFilter = filterState.conversationId === conversationId ? filterState.filter : "all";

  useEffect(() => {
    if (!allowed || !available || !conversationId) return;
    let current = true;
    setFetched(prev => ({
      conversationId,
      items: prev?.conversationId === conversationId ? prev.items : [],
      nextCursor: prev?.conversationId === conversationId ? prev.nextCursor : undefined,
      loading: true,
      issue: undefined,
    }));
    void sdk.artifacts.list(conversationId).then(page => {
      if (!current) return;
      setFetched({
        conversationId,
        items: page.artifacts,
        nextCursor: page.next_cursor,
        loading: false,
        issue: undefined,
      });
    }).catch(error => {
      if (!current) return;
      setFetched(prev => ({
        conversationId,
        items: prev?.conversationId === conversationId ? prev.items : [],
        nextCursor: prev?.conversationId === conversationId ? prev.nextCursor : undefined,
        loading: false,
        issue: errorMessage(errorCode(error)),
      }));
    });
    return () => {
      current = false;
    };
  }, [allowed, available, conversationId, sdk]);

  const currentFetched = fetched?.conversationId === conversationId ? fetched : undefined;
  const deletedIds = conversationId ? deletedByConversation.get(conversationId) : undefined;
  const expiredIds = conversationId ? expiredByConversation.get(conversationId) : undefined;

  const allItems = useMemo<readonly MergedArtifactItem[]>(() => {
    if (!conversationId) return [];
    const byId = new Map<string, MergedArtifactItem>();
    for (const item of currentFetched?.items ?? []) {
      if (item.conversation_id !== conversationId) continue;
      if (deletedIds?.has(item.artifact_id)) continue;
      byId.set(item.artifact_id, { artifact: item, status: "ready" });
    }
    for (const [artifactId, view] of Object.entries(state.artifacts)) {
      if (!view || view.conversationId !== conversationId) continue;
      if (view.status === "deleted" || deletedIds?.has(artifactId)) {
        byId.delete(artifactId);
        continue;
      }
      const existing = byId.get(artifactId);
      const artifact = view.artifact ?? existing?.artifact;
      if (!artifact) continue;
      byId.set(artifactId, {
        artifact,
        status: view.status === "expired" || existing?.status === "expired" ? "expired" : view.status,
      });
    }
    return [...byId.values()].sort((a, b) => {
      const diff = Date.parse(b.artifact.created_at) - Date.parse(a.artifact.created_at);
      if (Number.isFinite(diff) && diff !== 0) return diff;
      return b.artifact.artifact_id.localeCompare(a.artifact.artifact_id);
    });
  }, [conversationId, currentFetched?.items, deletedIds, state.artifacts]);

  if (!allowed) return null;
  if (!conversationId) {
    return <p className="panel-empty">选择对话后查看本会话文件</p>;
  }

  const fromHandCount = allItems.filter(item => item.artifact.direction === "hand_to_face").length;
  const fromFaceCount = allItems.filter(item => item.artifact.direction === "face_to_hand").length;
  const filteredItems = activeFilter === "all"
    ? allItems
    : allItems.filter(item => item.artifact.direction === activeFilter);

  const filterOptions: readonly { id: ArtifactFilter; label: string; count: number }[] = [
    { id: "all", label: "全部", count: allItems.length },
    { id: "hand_to_face", label: "来自设备", count: fromHandCount },
    { id: "face_to_hand", label: "我上传的", count: fromFaceCount },
  ];

  function markDeleted(artifactId: string) {
    if (!conversationId) return;
    setDeletedByConversation(prev => {
      const next = new Map(prev);
      const set = new Set(next.get(conversationId));
      set.add(artifactId);
      next.set(conversationId, set);
      return next;
    });
  }

  function markExpired(artifactId: string) {
    if (!conversationId) return;
    setExpiredByConversation(prev => {
      const next = new Map(prev);
      const set = new Set(next.get(conversationId));
      set.add(artifactId);
      next.set(conversationId, set);
      return next;
    });
  }

  const issue = loadMoreOp.issue ?? currentFetched?.issue;

  return (
    <div className="detail-stack grid min-w-0 gap-2.5">
      <div role="group" aria-label="文件来源筛选" className="flex flex-wrap items-center gap-1.5">
        {filterOptions.map(option => {
          const active = activeFilter === option.id;
          return (
            <button
              key={option.id}
              type="button"
              aria-pressed={active}
              onClick={() => setFilterState({ conversationId, filter: option.id })}
              className={cn(
                "inline-flex min-h-7 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs transition-colors",
                active
                  ? "border-hp-accent/35 bg-hp-accent-soft font-medium text-hp-accent-text"
                  : "border-hp-border-subtle bg-card text-hp-text-secondary hover:bg-hp-surface-hover hover:text-foreground",
              )}
            >
              <span>{option.label}</span>
              <span className="tabular-nums opacity-80">{option.count}</span>
            </button>
          );
        })}
      </div>

      {issue && <p className="form-error" role="status">{issue}</p>}

      {allItems.length === 0 ? (
        <p className="panel-empty">
          {currentFetched?.loading ? "正在加载文件列表…" : "当前对话暂无文件产物"}
        </p>
      ) : filteredItems.length === 0 ? (
        <p className="panel-empty">
          {activeFilter === "hand_to_face" ? "当前对话暂无来自设备的文件" : "当前对话暂无我上传的文件"}
        </p>
      ) : (
        <ul aria-label="本会话文件列表" className="m-0 grid list-none gap-2 p-0">
          {filteredItems.map(({ artifact, status }) => (
            <ArtifactPanelRow
              key={artifact.artifact_id}
              artifact={artifact}
              status={status}
              locallyExpired={expiredIds?.has(artifact.artifact_id) === true}
              available={available}
              canWrite={canWrite}
              onDeleted={() => markDeleted(artifact.artifact_id)}
              onExpired={() => markExpired(artifact.artifact_id)}
            />
          ))}
        </ul>
      )}

      {currentFetched?.nextCursor && (
        <Button
          size="sm"
          className="justify-self-start whitespace-normal"
          disabled={!available || loadMoreOp.busy}
          onClick={() => {
            const cursor = currentFetched.nextCursor;
            if (!cursor) return;
            void loadMoreOp.run(async () => {
              const page = await sdk.artifacts.list(conversationId, cursor);
              setFetched(prev => {
                const existing = prev?.conversationId === conversationId ? prev.items : [];
                const merged = [...new Map([...existing, ...page.artifacts].map(a => [a.artifact_id, a])).values()];
                return {
                  conversationId,
                  items: merged,
                  nextCursor: page.next_cursor,
                  loading: false,
                  issue: undefined,
                };
              });
            });
          }}
        >
          加载更多文件
        </Button>
      )}
    </div>
  );
}

function ArtifactPanelRow({
  artifact,
  status,
  locallyExpired,
  available,
  canWrite,
  onDeleted,
  onExpired,
}: {
  artifact: ArtifactRef;
  status: ArtifactStatus;
  locallyExpired: boolean;
  available: boolean;
  canWrite: boolean;
  onDeleted: () => void;
  onExpired: () => void;
}) {
  const { artifacts } = useSDK();
  const openPreview = useArtifactPreview();
  const downloadOp = useOperation();
  const deleteOp = useOperation();
  const [downloadProgress, setDownloadProgress] = useState<ArtifactTransferProgress>();
  const [confirmingDelete, setConfirmingDelete] = useState(false);

  const filename = displayText(artifact.filename) || "未命名文件";
  const visual = getArtifactFileVisual(artifact.filename, artifact.media_type, artifact.size_bytes);
  const FileIcon = visual.Icon;
  const canPreview = Boolean(openPreview && canPreviewArtifactRef(artifact));
  const { expired, label: expiryLabel } = computeExpiryState(artifact, status, locallyExpired);
  const directionLabel = artifact.direction === "hand_to_face" ? "来自设备" : "我上传的";
  const issue = deleteOp.issue ?? downloadOp.issue;

  function handleDownload() {
    setDownloadProgress({
      loaded: 0,
      ...(artifact.size_bytes > 0 ? { total: artifact.size_bytes, percent: 0 } : {}),
    });
    void downloadOp.run(
      () => artifacts.download(artifact.artifact_id, {
        onProgress: progress => setDownloadProgress(progress),
      }),
      code => {
        if (code === "artifact_gone") onExpired();
        const message = unavailableDownloadMessage(code);
        return message ?? (code === "artifact_too_large" ? "文件超过下载大小限制。" : "下载失败，请重试。");
      },
    ).finally(() => {
      setDownloadProgress(undefined);
    });
  }

  function handleConfirmDelete() {
    void deleteOp.run(async () => {
      await artifacts.delete(artifact.artifact_id);
      setConfirmingDelete(false);
      onDeleted();
    });
  }

  return (
    <li
      data-file-category={visual.category}
      data-direction={artifact.direction}
      data-expired={expired || undefined}
      className={cn(
        "grid min-w-0 gap-2 rounded-xl border p-2.5 shadow-xs transition-opacity",
        expired
          ? "border-hp-border-subtle bg-hp-sidebar/70 text-hp-text-secondary opacity-70"
          : "border-border bg-card text-card-foreground",
      )}
    >
      <div className="flex min-w-0 items-start gap-2.5">
        <div
          className={cn(
            "mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-hp-border-subtle bg-hp-sidebar",
            expired ? "text-hp-text-muted" :
              visual.category === "spreadsheet" ? "text-hp-success" :
                visual.category === "pdf" ? "text-hp-warning" :
                  "text-hp-accent-text",
          )}
          aria-hidden="true"
        >
          <FileIcon size={16} />
        </div>
        <div className="grid min-w-0 flex-1 gap-0.5 wrap-anywhere">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <p className={cn("text-[13px] font-semibold leading-snug", expired && "line-through decoration-hp-text-muted/60")}>
              {filename}
            </p>
            {expired && (
              <Badge variant="warning" className="min-h-[18px] px-1.5 text-[10px]">
                已过期
              </Badge>
            )}
          </div>
          {artifact.title && (
            <p className="text-xs text-hp-text-secondary">{displayText(artifact.title)}</p>
          )}
          <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1 pt-0.5 text-[11px] text-hp-text-muted">
            <Badge variant="secondary" className="min-h-[18px] px-1.5 text-[10px] font-semibold">
              {directionLabel}
            </Badge>
            <span className="tabular-nums">{formatBytes(artifact.size_bytes)}</span>
            {artifact.hand_id && (
              <Badge variant="secondary" className="min-h-[18px] max-w-full px-1.5 text-[10px] whitespace-normal wrap-anywhere">
                {displayText(artifact.hand_id)}
              </Badge>
            )}
            <code className="font-mono text-[11px] text-hp-text-muted">
              {displayText(artifact.media_type)}
            </code>
            {!expired && expiryLabel && (
              <time dateTime={artifact.expires_at}>{expiryLabel}</time>
            )}
          </div>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        {canPreview && (
          <Button
            size="sm"
            variant="quiet"
            className="min-h-7 rounded-lg px-2 text-xs"
            disabled={!available || expired}
            onClick={() => openPreview?.(artifact)}
          >
            <Eye size={13.5} aria-hidden="true" />预览
          </Button>
        )}
        <Button
          size="sm"
          variant="secondary"
          className="min-h-7 rounded-lg px-2.5 text-xs"
          disabled={!available || expired || downloadOp.busy}
          onClick={handleDownload}
        >
          <Download size={13.5} aria-hidden="true" />
          {downloadOp.busy ? "下载中…" : "下载"}
        </Button>
        {canWrite && !confirmingDelete && (
          <Button
            size="sm"
            variant="quiet"
            className="ms-auto min-h-7 rounded-lg px-2 text-xs text-hp-text-secondary hover:not-disabled:text-hp-danger"
            disabled={!available || deleteOp.busy}
            onClick={() => setConfirmingDelete(true)}
          >
            <Trash2 size={13.5} aria-hidden="true" />删除
          </Button>
        )}
      </div>

      {downloadOp.busy && (
        <ArtifactTransferProgressBar
          label={`下载进度 ${filename}`}
          progress={downloadProgress}
          fallbackTotal={artifact.size_bytes}
        />
      )}

      {canWrite && confirmingDelete && (
        <div
          role="region"
          aria-label={`确认删除 ${filename}`}
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hp-danger/45 bg-hp-danger-soft px-2.5 py-2 text-xs text-hp-danger"
        >
          <span className="font-medium">确认删除此文件？</span>
          <div className="flex items-center gap-1.5">
            <Button
              size="sm"
              variant="destructive"
              className="min-h-7 rounded-md px-2.5 text-xs"
              disabled={!available || deleteOp.busy}
              onClick={handleConfirmDelete}
            >
              {deleteOp.busy ? "删除中…" : "确认删除"}
            </Button>
            <Button
              size="sm"
              variant="quiet"
              className="min-h-7 rounded-md px-2 text-xs"
              disabled={deleteOp.busy}
              onClick={() => setConfirmingDelete(false)}
            >
              取消
            </Button>
          </div>
        </div>
      )}

      {issue && <p className="text-xs text-hp-warning" role="status">{issue}</p>}
    </li>
  );
}
