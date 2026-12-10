import { ArrowLeft, Copy, Download, X } from "lucide-react";
import { lazy, memo, Suspense, useId, useLayoutEffect, useState } from "react";
import { TransportError, type ArtifactRef, type ArtifactStatus } from "@half-pi/face-web-sdk";
import { SafeMarkdown } from "@/components/SafeMarkdown";
import { Button } from "@/components/ui/button";
import { displayText } from "@/sdk/presentation";
import { useSDK } from "@/sdk/SDKProvider";
import { useOperation } from "@/sdk/useOperation";
import {
  artifactSVGDocument, getArtifactPreviewFormat, hasArtifactPDFSignature, normalizeArtifactMediaType,
  parseArtifactTable, prettyArtifactJSON, readArtifactPreviewText, type ArtifactSourceLanguage,
} from "./artifactPreviewFormats";

type PanelProps = {
  artifact: ArtifactRef;
  onClose: () => void;
  returnToActivity?: boolean;
  status?: ArtifactStatus;
};

type PreviewText = { kind: "markdown" | "html" | "svg" | "json" | "text"; text: string; truncated: boolean; language?: ArtifactSourceLanguage };
type PreviewTable = { kind: "table"; text: string; rows: string[][]; truncated: boolean };
type PreviewMedia = { kind: "bitmap" | "pdf" | "audio" | "video"; url: string };
type Preview = PreviewText | PreviewTable | PreviewMedia;
type PreviewResult = { phase: "ready"; preview: Preview } |
  { phase: "failed"; message: string; unavailable?: boolean } | { phase: "unauthorized" };
type PreviewMode = "source" | "preview";

const HighlightedArtifactSource = lazy(() => import("./HighlightedArtifactSource"));
const previewModes = [["source", "源码"], ["preview", "预览"]] as const;

const gone = "文件已过期或删除。";
const missing = "文件不可用。";
const tooLarge = "文件超过预览大小限制。";
const cannotPreview = "无法预览此文件，请下载查看。";

export function ArtifactPreviewPanel(props: PanelProps) {
  const { artifact, status } = props;
  // Give each revision its own request, rendered content, and action state.
  const key = JSON.stringify([artifact.conversation_id, artifact.artifact_id, artifact.sha256,
    artifact.filename, artifact.media_type, artifact.size_bytes, status === "expired" || status === "deleted"]);
  return <ArtifactPreviewContent key={key} {...props} />;
}

function ArtifactPreviewContent({ artifact, onClose, returnToActivity, status }: PanelProps) {
  const { artifacts } = useSDK();
  const headingId = useId();
  const { artifact_id: id, filename: rawFilename, media_type: metadataType } = artifact;
  const filename = displayText(rawFilename);
  const unavailableMessage = status === "expired" || status === "deleted" ? gone : undefined;
  const [result, setResult] = useState<PreviewResult>();
  const [selectedMode, setSelectedMode] = useState<PreviewMode>();
  const [copyStatus, setCopyStatus] = useState<"copied" | "failed">();
  const download = useOperation();

  useLayoutEffect(() => {
    if (unavailableMessage) return;
    const controller = new AbortController();
    const { signal } = controller;
    let objectURL: string | undefined;
    setResult(undefined);

    async function load() {
      const file = await artifacts.fetchBlob(id, signal);
      if (signal.aborted) return;
      const responseType = normalizeArtifactMediaType(file.mediaType);
      // The attachment endpoint serves most types as octet-stream. Use the artifact metadata in that case.
      const mediaType = responseType === "application/octet-stream" ? metadataType : file.mediaType;
      const format = getArtifactPreviewFormat(rawFilename, mediaType, file.blob.size);
      if (!format) {
        setResult({ phase: "failed", message: cannotPreview });
        return;
      }

      switch (format.kind) {
        case "bitmap":
        case "pdf":
        case "audio":
        case "video": {
          const { blob } = file;
          const valid = format.kind === "bitmap" ? file.mediaType === format.mediaType && blob.type === format.mediaType :
            format.kind === "pdf" ? await hasArtifactPDFSignature(blob) : true;
          if (signal.aborted) return;
          if (!valid) {
            setResult({ phase: "failed", message: cannotPreview });
            return;
          }
          // Only these explicitly selected renderer types have URLs. Text and active markup stay as text.
          objectURL = URL.createObjectURL(blob.type === format.mediaType ? blob : blob.slice(0, blob.size, format.mediaType));
          setResult({ phase: "ready", preview: { kind: format.kind, url: objectURL } });
          return;
        }
        default: {
          const decoded = await readArtifactPreviewText(file.blob);
          if (signal.aborted) return;
          if (!decoded) {
            setResult({ phase: "failed", message: "此文件包含二进制数据，无法作为文本预览。" });
            return;
          }
          const { text, truncated } = decoded;
          if (format.kind === "csv" || format.kind === "tsv") {
            const table = parseArtifactTable(text, format.kind === "csv" ? "," : "\t", truncated);
            setResult({ phase: "ready", preview: { kind: "table", text, ...table } });
          } else {
            setResult({ phase: "ready", preview: { kind: format.kind, truncated,
              text: format.kind === "json" && !truncated ? prettyArtifactJSON(text) : text,
              language: format.kind === "text" ? format.language : undefined } });
          }
        }
      }
    }

    void load().catch(error => {
      if (signal.aborted) return;
      if (error instanceof TransportError) {
        if (error.code === "unauthorized" || error.status === 401) {
          setResult({ phase: "unauthorized" });
          return;
        }
        if (error.code === "artifact_gone" || error.status === 410) {
          setResult({ phase: "failed", message: gone, unavailable: true });
          return;
        }
        if (error.code === "artifact_not_found" || error.status === 404) {
          setResult({ phase: "failed", message: missing, unavailable: true });
          return;
        }
        if (error.code === "artifact_too_large") {
          setResult({ phase: "failed", message: tooLarge });
          return;
        }
      }
      setResult({ phase: "failed", message: "无法加载文件预览。" });
    });
    return () => {
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [artifacts, id, metadataType, rawFilename, unavailableMessage]);

  const preview = result?.phase === "ready" ? result.preview : undefined;
  const mode = selectedMode ?? (preview?.kind === "markdown" ? "preview" : "source");
  const showModeSwitch = preview?.kind === "markdown" || preview?.kind === "html" || preview?.kind === "svg";
  const copyText = preview && "text" in preview ? preview.text : undefined;
  const message = unavailableMessage ?? (result?.phase === "failed" ? result.message : undefined);
  const downloadDisabled = Boolean(unavailableMessage) || result?.phase === "unauthorized" ||
    (result?.phase === "failed" && result.unavailable);
  const CloseIcon = returnToActivity ? ArrowLeft : X;

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopyStatus("copied");
    } catch {
      setCopyStatus("failed");
    }
  }

  return <section aria-labelledby={headingId} className="flex min-h-0 min-w-0 flex-1 flex-col bg-hp-sidebar">
    <header className="flex min-h-[52px] shrink-0 items-center gap-2 border-b border-border px-3 py-2">
      <h2 id={headingId} title={filename} className="min-w-0 flex-1 truncate text-[15px] font-semibold">{filename}</h2>
      {copyText !== undefined && <Button variant="quiet" size="sm" aria-label="复制预览内容" onClick={() => void copy(copyText)}>
        <Copy size={15} aria-hidden="true" />
        <span aria-live="polite">{copyStatus === "copied" ? "已复制" : copyStatus === "failed" ? "复制失败" : "复制"}</span>
      </Button>}
      <Button variant="quiet" size="sm" disabled={downloadDisabled || download.busy}
        onClick={() => void download.run(() => artifacts.download(id), code => {
          if (code === "artifact_gone") return gone;
          if (code === "artifact_not_found") return missing;
          if (code === "artifact_too_large") return "文件超过下载大小限制。";
          return code === "unauthorized" ? "" : "下载失败，请重试。";
        })}>
        <Download size={15} aria-hidden="true" />{download.busy ? "下载中…" : "下载"}
      </Button>
      <Button variant="quiet" size="icon" aria-label={returnToActivity ? "返回活动" : "关闭预览"}
        data-initial-focus onClick={onClose}><CloseIcon size={18} aria-hidden="true" /></Button>
    </header>
    {showModeSwitch && <div className="shrink-0 px-4 pt-3">
      <div role="group" aria-label="文件显示模式"
        className="inline-flex gap-0.5 rounded-md border border-border bg-hp-code p-0.5">
        {previewModes.map(([value, label]) => <Button key={value} size="sm" variant="quiet"
          className="rounded-sm px-3 aria-pressed:bg-hp-elevated aria-pressed:text-hp-text aria-pressed:shadow-xs"
          aria-pressed={mode === value} onClick={() => setSelectedMode(value)}>{label}</Button>)}
      </div>
    </div>}
    {download.issue && <p className="shrink-0 px-4 pt-3 text-sm text-hp-warning" role="alert">{download.issue}</p>}
    <div className="min-h-0 flex-1 overflow-auto p-4">
      {message ? <p className="text-sm text-hp-warning" role="alert">{message}</p> :
        preview ? <PreviewBody preview={preview} filename={filename} mode={mode} /> :
          !result && <p className="text-sm text-hp-text-secondary" role="status">正在加载预览…</p>}
    </div>
  </section>;
}

function PreviewBody({ preview, filename, mode }: { preview: Preview; filename: string; mode: PreviewMode }) {
  switch (preview.kind) {
    case "bitmap":
      return <div className="flex h-full items-center justify-center">
        <img src={preview.url} alt={filename} className="max-h-full max-w-full object-contain" />
      </div>;
    case "pdf":
      return <div className="flex h-full min-h-48 flex-col gap-2">
        <p className="text-sm text-hp-text-secondary">如果浏览器无法显示 PDF，可以下载查看。</p>
        <iframe src={preview.url} title={filename} className="min-h-0 w-full flex-1 rounded-md border border-border bg-card" />
      </div>;
    case "audio":
      return <audio src={preview.url} controls preload="metadata" className="mx-auto w-full" aria-label={filename} />;
    case "video":
      return <div className="flex h-full items-center justify-center">
        <video src={preview.url} controls preload="metadata" className="max-h-full max-w-full rounded-md" aria-label={filename} />
      </div>;
    case "table": {
      const [header, ...body] = preview.rows;
      const columns = preview.rows.reduce((max, row) => Math.max(max, row.length), 0);
      return <>
        {preview.truncated && <p className="mb-3 text-sm text-hp-text-secondary" role="status">
          表格预览已截断，最多读取 2 MiB，显示 200 行和 50 列。
        </p>}
        {header ? <table aria-label={filename} className="w-full border-separate border-spacing-0 text-start text-sm">
          <thead className="sticky top-0 bg-secondary">
            <tr>{Array.from({ length: columns }, (_, i) => <th key={i} scope="col"
              className="border-b border-border px-3 py-2 text-start font-semibold whitespace-pre-wrap">{displayText(header[i] ?? "")}</th>)}</tr>
          </thead>
          <tbody>{body.map((row, i) => <tr key={i}>
            {Array.from({ length: columns }, (_, column) => <td key={column}
              className="border-b border-border px-3 py-2 align-top whitespace-pre-wrap">{displayText(row[column] ?? "")}</td>)}
          </tr>)}</tbody>
        </table> : <p className="text-sm text-hp-text-secondary">表格没有内容。</p>}
      </>;
    }
    default: {
      const framed = mode === "preview" && (preview.kind === "html" || preview.kind === "svg");
      const language = preview.kind === "html" || preview.kind === "svg" ? "xml" :
        preview.kind === "text" ? preview.language : preview.kind;
      return <div className={framed ? "flex h-full min-h-48 flex-col" : undefined}>
        {preview.truncated && <p className="mb-3 text-sm text-hp-text-secondary" role="status">文件超过 2 MiB，仅显示开头内容。</p>}
        {framed ? <iframe sandbox="" title={filename}
          srcDoc={preview.kind === "svg" ? artifactSVGDocument(preview.text) : preview.text}
          className="min-h-0 w-full flex-1 rounded-md border border-border bg-card" /> :
          preview.kind === "markdown" && mode === "preview" ? <SafeMarkdown content={preview.text} /> :
            <SourcePreview text={preview.text} language={language} />}
      </div>;
    }
  }
}

const SourcePreview = memo(function SourcePreview({ text, language }: { text: string; language?: ArtifactSourceLanguage }) {
  const source = displayText(text);
  const plain = <code>{source}</code>;
  return <pre tabIndex={0} className="overflow-auto rounded-md border border-border bg-hp-code p-3 font-mono text-[13px] leading-relaxed">
    {language ? <Suspense fallback={plain}>
      <HighlightedArtifactSource source={source} language={language} />
    </Suspense> : plain}
  </pre>;
});
