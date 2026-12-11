import { MAX_CHAT_ARTIFACT_IDS, type ArtifactRef, type ArtifactTransferProgress } from "@half-pi/face-web-sdk";
import { ArrowUp, CircleAlert, Clock3, LoaderCircle, Paperclip, Square, X } from "lucide-react";
import {
  useLayoutEffect, useRef, useState,
  type ClipboardEvent, type DragEvent, type FormEvent, type KeyboardEvent, type ReactNode,
} from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { canPreviewArtifactRef, getArtifactFileVisual } from "./artifactFileVisuals";
import { useArtifactPreview } from "./ArtifactPreviewContext";
import { resolveTransferProgress } from "./ArtifactTransferProgressBar";

import { displayText, formatBytes } from "@/sdk/presentation";
import type { BusySendBehavior } from "@/sdk/uiPrefs";

export interface ComposerAttachment {
  readonly id: string;
  readonly filename: string;
  readonly mediaType?: string;
  readonly sizeBytes: number;
  readonly status: "staged" | "uploading" | "ready" | "error";
  readonly uploadProgress?: ArtifactTransferProgress;
  readonly artifactId?: string;
  readonly artifact?: ArtifactRef;
  readonly thumbnailUrl?: string;
  readonly error?: string;
}

export interface PromptComposerProps {
  text: string;
  recoveryText?: string;
  canChat: boolean;
  available: boolean;
  mobile: boolean;
  visible?: boolean;
  sending?: boolean;
  active?: boolean;
  canStop?: boolean;
  stopping?: boolean;
  controls?: ReactNode;
  footerAccessory?: ReactNode;
  canAttach?: boolean;
  attachments?: readonly ComposerAttachment[];
  attachmentIssue?: string;
  onAddFiles?: (files: readonly File[]) => void;
  onRemoveAttachment?: (id: string) => void;
  queuedText?: string;
  queuedMode?: "followup" | "interrupt";
  queuePaused?: boolean;
  busySendBehavior?: BusySendBehavior;
  steerSupported?: boolean;
  steering?: boolean;
  pendingSteers?: readonly { steerId: string; content: string }[];
  onCancelQueue?: () => void;
  onEditQueue?: () => void;
  onChange: (text: string) => void;
  onSend: () => void;
  onStop: () => void;
}

function hasDraggedFiles(event: DragEvent): boolean {
  const transfer = event.dataTransfer;
  return Boolean(transfer && (Array.from(transfer.types ?? []).includes("Files") || (transfer.files?.length ?? 0) > 0));
}

export function PromptComposer({
  text, recoveryText, canChat, available, mobile, visible = true, sending, active, canStop,
  stopping, controls, footerAccessory, canAttach = false, attachments, attachmentIssue, onAddFiles, onRemoveAttachment,
  onChange, onSend, onStop, queuedText, queuedMode, queuePaused,
  busySendBehavior = "block", steerSupported, steering, pendingSteers, onCancelQueue, onEditQueue,
}: PromptComposerProps) {
  const composing = useRef(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const openPreview = useArtifactPreview();
  const dragDepth = useRef(0);
  const [dragging, setDragging] = useState(false);
  const [dismissedRecovery, setDismissedRecovery] = useState<string>();
  const showRecovery = recoveryText && recoveryText !== text && recoveryText !== dismissedRecovery;
  const hasText = Boolean(text.trim());
  const hasAttachments = Boolean(attachments?.length);
  const attachmentsReady = !attachments?.some(item => item.status === "uploading" || item.status === "error");
  const effectiveBusyBehavior = busySendBehavior === "steer" && (!steerSupported || hasAttachments) ? "followup" : busySendBehavior;
  const busyLabel = effectiveBusyBehavior === "steer" ? "插话" : effectiveBusyBehavior === "followup" ? "排队发送" :
    effectiveBusyBehavior === "interrupt" && hasText && canStop && !stopping ? "停止并发送" : undefined;
  const canSend = canChat && available && hasText && attachmentsReady && !steering && (active
    ? !queuedText && !!busyLabel && (effectiveBusyBehavior !== "steer" || (canStop && !stopping))
    : !sending && (!queuedText || queuePaused));
  const pendingSteer = active && pendingSteers?.at(-1);
  const acceptDrop = canAttach && available && !(sending && !active);

  useLayoutEffect(() => {
    if (!visible || !input.current) return;
    input.current.style.height = "auto";
    input.current.style.height = `${input.current.scrollHeight}px`;
  }, [text, mobile, canChat, visible]);

  function send(event: FormEvent) {
    event.preventDefault();
    if (canSend && !composing.current) onSend();
  }

  function keyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (mobile || event.key !== "Enter" || event.shiftKey ||
      composing.current || event.nativeEvent.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    if (canSend) onSend();
  }

  function paste(event: ClipboardEvent<HTMLTextAreaElement>) {
    if (!acceptDrop || !onAddFiles) return;
    const data = event.clipboardData;
    const itemFiles = Array.from(data?.items ?? [])
      .flatMap(item => item.kind === "file" ? [item.getAsFile()].filter((file): file is File => Boolean(file)) : []);
    const files = itemFiles.length ? itemFiles : Array.from(data?.files ?? []);
    if (!files.length) return;
    if (!data?.getData("text/plain")) event.preventDefault();
    onAddFiles(files);
  }

  function dragEnter(event: DragEvent<HTMLFormElement>) {
    if (!acceptDrop || !hasDraggedFiles(event)) return;
    event.preventDefault();
    dragDepth.current += 1;
    setDragging(true);
  }

  function dragOver(event: DragEvent<HTMLFormElement>) {
    if (!acceptDrop || !hasDraggedFiles(event)) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = "copy";
    if (!dragging) setDragging(true);
  }

  function dragLeave(event: DragEvent<HTMLFormElement>) {
    if (!acceptDrop || !dragging) return;
    event.preventDefault();
    dragDepth.current = Math.max(0, dragDepth.current - 1);
    if (dragDepth.current === 0) setDragging(false);
  }

  function drop(event: DragEvent<HTMLFormElement>) {
    if (!acceptDrop || !hasDraggedFiles(event)) return;
    event.preventDefault();
    dragDepth.current = 0;
    setDragging(false);
    const files = Array.from(event.dataTransfer?.files ?? []);
    if (files.length) onAddFiles?.(files);
  }

  if (!canChat) return null;

  const statusHint = sending && !active ? "正在提交…" : !available ? "草稿保留在此标签页" :
    !controls && !canAttach && !mobile && (!active || effectiveBusyBehavior !== "block") ? "Enter 发送 · Shift + Enter 换行" : "";

  return <form
    data-dropping={dragging || undefined}
    className={cn(
      "grid min-w-0 overflow-hidden rounded-2xl border border-border bg-card shadow-sm transition-[border-color,box-shadow,background-color] focus-within:border-hp-accent focus-within:shadow-md",
      dragging && "border-hp-accent bg-hp-accent-soft ring-2 ring-hp-accent/20",
    )}
    onSubmit={send}
    onDragEnter={dragEnter}
    onDragOver={dragOver}
    onDragLeave={dragLeave}
    onDrop={drop}
    aria-label="消息输入区">
    {showRecovery && <details className="mx-2.5 mt-2.5 rounded-xl bg-hp-warning-soft px-3 py-0.5 text-sm text-hp-warning">
      <summary className="cursor-pointer py-1.5 max-md:min-h-11 max-md:py-3">查看待确认的草稿</summary>
      <p className="max-h-32 overflow-auto pb-1.5 whitespace-pre-wrap wrap-anywhere">{recoveryText}</p>
      {!text && <Button variant="quiet" size="sm" className="mb-1.5" onClick={() => {
        onChange(recoveryText);
        setDismissedRecovery(recoveryText);
      }}>恢复到输入框</Button>}
    </details>}
    {queuedText && <div className="mx-2.5 mt-2.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 rounded-xl border border-hp-border-subtle bg-hp-sidebar px-3 py-2">
      <Clock3 size={14} className="text-hp-accent-text" aria-hidden="true" />
      <div className="min-w-[8rem] flex-1">
        <p className="text-xs font-medium" role="status">{queuePaused ? "自动发送已暂停，可编辑后重新发送" :
          queuedMode === "interrupt" ? "正在停止当前回复，结束后自动发送" : "已排队，本轮结束后自动发送"}</p>
        <p className="truncate text-xs text-hp-text-secondary">{displayText(queuedText)}</p>
      </div>
      <div className="flex gap-0.5">
        <Button variant="quiet" size="sm" className="rounded-lg text-xs" onClick={() => { onEditQueue?.(); input.current?.focus(); }}>编辑</Button>
        <Button variant="quiet" size="sm" className="rounded-lg text-xs" onClick={onCancelQueue}>取消排队</Button>
      </div>
    </div>}
    {pendingSteer && <div className="mx-2.5 mt-2.5 min-w-0 rounded-xl border border-hp-border-subtle bg-hp-sidebar px-3 py-2" role="status">
      <p className="text-xs font-medium">已插话，将在当前步骤后生效</p>
      <p className="truncate text-xs text-hp-text-secondary">{displayText(pendingSteer.content)}</p>
    </div>}
    {hasAttachments && <ul aria-label="已添加附件" className="mx-2.5 mt-2.5 flex min-w-0 list-none flex-wrap items-center gap-1.5 p-0">
      {attachments!.map(item => {
        const safeName = displayText(item.filename) || "未命名文件";
        const failed = item.status === "error";
        const uploading = item.status === "uploading";
        const visual = getArtifactFileVisual(item.filename, item.mediaType, item.sizeBytes);
        const FileIcon = visual.Icon;
        const previewable = Boolean(openPreview && item.status === "ready" && item.artifact && canPreviewArtifactRef(item.artifact));
        const uploadProgress = uploading ? resolveTransferProgress(item.uploadProgress, item.sizeBytes) : undefined;
        const content = <>
          {item.thumbnailUrl && !failed ? <span className="relative size-8 shrink-0 overflow-hidden rounded-md border border-hp-border-subtle bg-card">
            <img src={item.thumbnailUrl} alt={safeName} className="size-full object-cover" />
            {uploading && <span className="absolute inset-0 flex items-center justify-center bg-hp-canvas/70">
              <LoaderCircle size={13} className="text-hp-accent motion-safe:animate-spin" aria-hidden="true" />
            </span>}
          </span> : <span className={cn(
            "flex size-6 shrink-0 items-center justify-center rounded-md border border-hp-border-subtle bg-card",
            failed ? "border-hp-danger/35 text-hp-danger" :
              uploading ? "text-hp-accent" :
                visual.category === "spreadsheet" ? "text-hp-success" :
                  visual.category === "pdf" ? "text-hp-warning" :
                    "text-hp-accent-text",
          )} aria-hidden="true">
            {failed ? <CircleAlert size={13.5} /> :
              uploading ? <LoaderCircle size={13.5} className="motion-safe:animate-spin" /> :
                <FileIcon size={13.5} />}
          </span>}
          <span className="grid min-w-0 gap-1">
            <span className="max-w-[22ch] min-w-0 truncate font-medium leading-tight" title={safeName}>{safeName}</span>
            <span className="flex items-center gap-1 text-[11px] leading-tight">
              <Badge variant="secondary" className="min-h-3.5 px-1 py-0 text-[9.5px] font-semibold">{visual.badge}</Badge>
              <span className={cn("shrink-0 tabular-nums", failed ? "text-hp-danger" : "text-hp-text-muted")}>
                {formatBytes(item.sizeBytes)}
              </span>
              {uploading && <span className="shrink-0 text-hp-accent-text">上传中…</span>}
              {uploading && uploadProgress?.percent !== undefined && (
                <span className="shrink-0 font-medium tabular-nums text-hp-accent-text">{uploadProgress.percent}%</span>
              )}
              {item.status === "staged" && <span className="shrink-0 text-hp-text-muted">待上传</span>}
              {item.status === "ready" && <span className="sr-only">已就绪</span>}
              {failed && <span className="shrink-0 font-medium" role="status">{item.error ?? "上传失败"}</span>}
            </span>
            {uploading && (
              <span
                role="progressbar"
                aria-label={`上传进度 ${safeName}`}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={uploadProgress?.percent}
                className="block h-1.5 w-full overflow-hidden rounded-full bg-hp-surface-active"
              >
                <span
                  className="block h-1.5 rounded-full bg-hp-accent transition-[width] duration-150"
                  style={{ width: `${uploadProgress?.percent ?? 100}%` }}
                />
              </span>
            )}
          </span>
        </>;
        return <li key={item.id} data-status={item.status} data-file-category={visual.category} className={cn(
          "flex max-w-full min-w-0 items-center gap-1.5 rounded-xl border px-2 py-1.5 text-xs",
          failed ? "border-hp-danger/45 bg-hp-danger-soft text-hp-danger" :
            uploading ? "border-hp-accent/35 bg-hp-sidebar text-hp-text-secondary" :
              "border-hp-border-subtle bg-hp-sidebar text-foreground",
        )}>
          <div
            role={previewable ? "button" : undefined}
            tabIndex={previewable ? 0 : undefined}
            aria-label={previewable ? `预览附件 ${safeName}` : undefined}
            className={cn(
              "flex min-w-0 items-center gap-2 rounded-md text-start",
              previewable && "cursor-pointer transition-opacity hover:opacity-85 focus-visible:outline-none focus-visible:shadow-[var(--hp-focus-ring)]",
            )}
            onClick={previewable ? () => openPreview!(item.artifact!) : undefined}
            onKeyDown={previewable ? event => {
              if (event.key === "Enter" || event.key === " ") {
                event.preventDefault();
                openPreview!(item.artifact!);
              }
            } : undefined}
          >
            {content}
          </div>
          <button type="button" aria-label={`移除附件 ${safeName}`}
            className="ms-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-full text-hp-text-muted hover:bg-hp-surface-active hover:text-foreground max-md:size-6"
            onClick={() => onRemoveAttachment?.(item.id)}>
            <X size={12} aria-hidden="true" />
          </button>
        </li>;
      })}
    </ul>}
    {attachmentIssue && <p className="mx-3 mt-1.5 text-xs text-hp-warning" role="status">{attachmentIssue}</p>}
    <Textarea className="max-h-[min(26dvh,192px)] min-h-[52px] resize-none rounded-none border-0 bg-transparent px-4 pt-3.5 pb-1.5 text-[14.5px]/relaxed focus-visible:shadow-none max-md:max-h-[min(21dvh,130px)] max-md:text-base" ref={input} rows={2} value={text} onChange={event => onChange(event.target.value)}
      aria-label="消息" placeholder={active ? "编辑下一条消息…" : "输入消息…"} onKeyDown={keyDown} onPaste={paste}
      onCompositionStart={() => { composing.current = true; }}
      onCompositionEnd={() => { composing.current = false; }}
      onBlur={() => { composing.current = false; }} />
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-1.5 px-2.5 pb-2.5 pt-1">
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        {canAttach && <>
          <input ref={fileInput} type="file" multiple className="sr-only" tabIndex={-1} aria-hidden="true"
            disabled={!acceptDrop}
            onChange={event => {
              const selected = event.currentTarget.files ? Array.from(event.currentTarget.files) : [];
              event.currentTarget.value = "";
              if (selected.length) onAddFiles?.(selected);
            }} />
          <Button variant="quiet" size="sm"
            className="min-h-7 gap-1 rounded-full border-transparent bg-hp-sidebar px-2.5 py-0.5 text-xs font-normal text-hp-text-secondary hover:not-disabled:bg-hp-surface-hover hover:not-disabled:text-foreground"
            disabled={!acceptDrop || (attachments?.length ?? 0) >= MAX_CHAT_ARTIFACT_IDS}
            aria-label="添加附件"
            onClick={() => fileInput.current?.click()}>
            <Paperclip size={13} aria-hidden="true" />
            <span className="max-sm:sr-only">附件</span>
          </Button>
        </>}
        {controls}
        {statusHint && <span className="px-1.5 text-xs text-hp-text-muted">{statusHint}</span>}
      </div>
      <div className="ms-auto flex min-w-0 flex-wrap items-center justify-end gap-1.5">
        {footerAccessory}
        {active ? <div className="flex shrink-0 flex-wrap justify-end gap-1.5">
          <Button variant="secondary" size="sm" className="min-h-8 rounded-full px-3 text-xs" onClick={onStop} disabled={!canStop || stopping}>
            <Square size={12} className="fill-current" aria-hidden="true" />{stopping ? "停止确认中…" : "停止"}
          </Button>
          {!queuedText && busyLabel &&
            <Button type="submit" variant="primary" size="sm" className="min-h-8 rounded-full px-3.5 text-xs" disabled={!canSend}>{busyLabel}</Button>}
        </div> : <Button type="submit" variant="primary" size="sm" className="min-h-8 rounded-full px-3.5 text-xs" disabled={!canSend}>
          <ArrowUp size={15} aria-hidden="true" />发送
        </Button>}
      </div>
    </div>
  </form>;
}
