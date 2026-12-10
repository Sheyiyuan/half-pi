import { isArtifactPreviewMediaType, type ArtifactRef } from "@half-pi/face-web-sdk";
import {
  File, FileArchive, FileAudio, FileCode, FileJson, FileSpreadsheet, FileText, FileType, FileVideo, Image,
  type LucideIcon,
} from "lucide-react";
import { getArtifactPreviewFormat, normalizeArtifactMediaType, type ArtifactSourceLanguage } from "./artifactPreviewFormats";

export type ArtifactVisualCategory =
  | "bitmap" | "svg" | "spreadsheet" | "json" | "markdown"
  | "code" | "pdf" | "audio" | "video" | "archive" | "text" | "binary";

export interface ArtifactFileVisual {
  readonly category: ArtifactVisualCategory;
  readonly Icon: LucideIcon;
  readonly badge: string;
}

const maxLocalThumbnailBytes = 50 * 1024 * 1024;

const languageBadges: Record<ArtifactSourceLanguage, string> = {
  go: "GO",
  python: "PY",
  rust: "RS",
  typescript: "TS",
  javascript: "JS",
  bash: "SH",
  json: "JSON",
  yaml: "YAML",
  ini: "CONF",
  sql: "SQL",
  css: "CSS",
  xml: "XML",
  markdown: "MD",
  diff: "DIFF",
};

const codeExtensionBadges = new Map<string, string>([
  ["typ", "TYP"],
  ["rs", "RS"],
  ["toml", "TOML"],
  ["c", "C"],
  ["h", "H"],
  ["cpp", "CPP"],
  ["hpp", "HPP"],
  ["java", "JAVA"],
  ["kt", "KT"],
  ["swift", "SWIFT"],
  ["rb", "RB"],
  ["lua", "LUA"],
  ["zig", "ZIG"],
]);

const codeBasenameBadges = new Map<string, string>([
  ["makefile", "MAKE"],
  ["dockerfile", "DOCKER"],
]);

const bitmapBadges: Record<string, string> = {
  "image/png": "PNG",
  "image/jpeg": "JPEG",
  "image/webp": "WEBP",
  "image/gif": "GIF",
};

const archiveExtensions = new Set(["zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar"]);
const archiveMediaTypes = new Set([
  "application/zip", "application/x-zip-compressed", "application/gzip",
  "application/x-gzip", "application/x-tar", "application/x-7z-compressed",
]);

function fileExtension(filename: string): string {
  return filename.match(/\.([^.]+)$/)?.[1]?.toLowerCase() ?? "";
}

export function isSafeLocalBitmap(mediaType: string, sizeBytes: number): boolean {
  const normalized = normalizeArtifactMediaType(mediaType);
  return isArtifactPreviewMediaType(normalized) && sizeBytes > 0 && sizeBytes <= maxLocalThumbnailBytes;
}

export function canPreviewArtifactRef(artifact: ArtifactRef): boolean {
  const format = getArtifactPreviewFormat(artifact.filename, artifact.media_type, artifact.size_bytes);
  return Boolean(format && (format.kind !== "bitmap" || artifact.previewable));
}

export function getArtifactFileVisual(filename: string, mediaType = "", sizeBytes = 0): ArtifactFileVisual {
  const mime = normalizeArtifactMediaType(mediaType);
  const ext = fileExtension(filename);
  const base = filename.split(/[\\/]/).at(-1)?.toLowerCase() ?? "";
  const format = getArtifactPreviewFormat(filename, mime, Math.max(0, sizeBytes));

  if (isArtifactPreviewMediaType(mime) || ["png", "jpg", "jpeg", "webp", "gif"].includes(ext)) {
    const badge = bitmapBadges[mime] ?? (ext === "jpg" ? "JPEG" : ext.toUpperCase() || "图片");
    return { category: "bitmap", Icon: Image, badge };
  }

  const customCodeBadge = codeExtensionBadges.get(ext) ?? codeBasenameBadges.get(base);
  if (customCodeBadge && (!format || format.kind === "text")) {
    return { category: "code", Icon: FileCode, badge: customCodeBadge };
  }

  switch (format?.kind) {
    case "svg":
      return { category: "svg", Icon: Image, badge: "SVG" };
    case "csv":
      return { category: "spreadsheet", Icon: FileSpreadsheet, badge: "CSV" };
    case "tsv":
      return { category: "spreadsheet", Icon: FileSpreadsheet, badge: "TSV" };
    case "json":
      return { category: "json", Icon: FileJson, badge: "JSON" };
    case "markdown":
      return { category: "markdown", Icon: FileText, badge: "MD" };
    case "html":
      return { category: "code", Icon: FileCode, badge: "HTML" };
    case "pdf":
      return { category: "pdf", Icon: FileType, badge: "PDF" };
    case "audio":
      return { category: "audio", Icon: FileAudio, badge: ext ? ext.toUpperCase() : "音频" };
    case "video":
      return { category: "video", Icon: FileVideo, badge: ext ? ext.toUpperCase() : "视频" };
    case "text":
      if (format.language) {
        return { category: "code", Icon: FileCode, badge: languageBadges[format.language] };
      }
      return { category: "text", Icon: FileText, badge: ext === "log" ? "LOG" : "TXT" };
  }

  if (["xlsx", "xls", "ods", "parquet"].includes(ext)) {
    return { category: "spreadsheet", Icon: FileSpreadsheet, badge: ext.toUpperCase() };
  }
  if (mime.startsWith("audio/")) {
    return { category: "audio", Icon: FileAudio, badge: "音频" };
  }
  if (mime.startsWith("video/")) {
    return { category: "video", Icon: FileVideo, badge: "视频" };
  }
  if (archiveMediaTypes.has(mime) || archiveExtensions.has(ext)) {
    return { category: "archive", Icon: FileArchive, badge: ext ? ext.toUpperCase() : "压缩包" };
  }
  if (ext === "pdf") {
    return { category: "pdf", Icon: FileType, badge: "PDF" };
  }

  const fallbackBadge = ext && /^[a-z0-9]{1,5}$/.test(ext) ? ext.toUpperCase() : "文件";
  return { category: "binary", Icon: File, badge: fallbackBadge };
}
