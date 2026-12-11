import type { ArtifactTransferProgress } from "@half-pi/face-web-sdk";
import { cn } from "@/lib/utils";
import { formatBytes } from "@/sdk/presentation";

export function resolveTransferProgress(progress: ArtifactTransferProgress | undefined, fallbackTotal?: number) {
  const loaded = Math.max(0, progress?.loaded ?? 0);
  const total = progress?.total !== undefined && progress.total > 0
    ? progress.total
    : (fallbackTotal !== undefined && fallbackTotal > 0 ? fallbackTotal : undefined);
  const percent = progress?.percent !== undefined
    ? Math.min(100, Math.max(0, progress.percent))
    : (total !== undefined ? Math.min(100, Math.max(0, Math.round((loaded / total) * 100))) : undefined);
  return { loaded, total, percent };
}

export function ArtifactTransferProgressBar({
  label,
  progress,
  fallbackTotal,
  showBytes = true,
  className,
}: {
  label: string;
  progress?: ArtifactTransferProgress;
  fallbackTotal?: number;
  showBytes?: boolean;
  className?: string;
}) {
  const { loaded, total, percent } = resolveTransferProgress(progress, fallbackTotal);
  return (
    <div className={cn("grid min-w-0 gap-1", className)}>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        className="h-1.5 w-full overflow-hidden rounded-full bg-hp-surface-active"
      >
        <div
          className="h-1.5 rounded-full bg-hp-accent transition-[width] duration-150"
          style={{ width: `${percent ?? 100}%` }}
        />
      </div>
      {(showBytes || percent !== undefined) && (
        <div className="flex items-center justify-between gap-2 text-[11px] tabular-nums text-hp-text-secondary">
          {showBytes && (
            <span>{total !== undefined ? `${formatBytes(loaded)} / ${formatBytes(total)}` : formatBytes(loaded)}</span>
          )}
          {percent !== undefined && <span className="ms-auto font-medium text-hp-accent-text">{percent}%</span>}
        </div>
      )}
    </div>
  );
}
