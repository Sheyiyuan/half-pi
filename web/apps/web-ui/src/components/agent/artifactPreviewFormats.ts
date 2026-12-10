import { isArtifactPreviewMediaType } from "@half-pi/face-web-sdk";

export type ArtifactSourceLanguage =
  | "go" | "python" | "rust" | "typescript" | "javascript" | "bash" | "json" | "yaml"
  | "ini" | "sql" | "css" | "xml" | "markdown" | "diff";

export type ArtifactPreviewFormat =
  | { kind: "bitmap" | "pdf" | "audio" | "video"; mediaType: string }
  | { kind: "markdown" | "html" | "svg" | "json" | "csv" | "tsv" }
  | { kind: "text"; language?: ArtifactSourceLanguage };

const maxBitmapBytes = 10 * 1024 * 1024;
const maxTextBytes = 2 * 1024 * 1024;
const binaryProbeBytes = 8 * 1024;
const maxTableRows = 200;
const maxTableColumns = 50;

const formatsByMediaType = new Map<string, ArtifactPreviewFormat>([
  ["text/markdown", { kind: "markdown" }],
  ["application/json", { kind: "json" }],
  ["text/csv", { kind: "csv" }],
  ["text/tab-separated-values", { kind: "tsv" }],
  ["application/pdf", { kind: "pdf", mediaType: "application/pdf" }],
  ["audio/mpeg", { kind: "audio", mediaType: "audio/mpeg" }],
  ["audio/wav", { kind: "audio", mediaType: "audio/wav" }],
  ["audio/ogg", { kind: "audio", mediaType: "audio/ogg" }],
  ["video/mp4", { kind: "video", mediaType: "video/mp4" }],
  ["video/webm", { kind: "video", mediaType: "video/webm" }],
]);

const mediaTypesByExtension = new Map([
  ["md", "text/markdown"], ["markdown", "text/markdown"], ["json", "application/json"],
  ["csv", "text/csv"], ["tsv", "text/tab-separated-values"], ["pdf", "application/pdf"],
  ["mp3", "audio/mpeg"], ["wav", "audio/wav"], ["ogg", "audio/ogg"], ["oga", "audio/ogg"],
  ["mp4", "video/mp4"], ["webm", "video/webm"],
]);

const codeLanguagesByExtension = new Map<string, ArtifactSourceLanguage>([
  ["go", "go"], ["py", "python"], ["rs", "rust"], ["ts", "typescript"], ["tsx", "typescript"],
  ["js", "javascript"], ["jsx", "javascript"], ["mjs", "javascript"], ["cjs", "javascript"],
  ["sh", "bash"], ["bash", "bash"], ["yaml", "yaml"], ["yml", "yaml"], ["ini", "ini"], ["toml", "ini"],
  ["sql", "sql"], ["css", "css"], ["xml", "xml"], ["diff", "diff"], ["patch", "diff"],
]);
const codeLanguagesByMediaType = new Map<string, ArtifactSourceLanguage>([
  ["application/javascript", "javascript"], ["text/javascript", "javascript"],
  ["application/typescript", "typescript"], ["text/typescript", "typescript"],
  ["application/x-sh", "bash"], ["text/x-shellscript", "bash"], ["application/yaml", "yaml"], ["text/yaml", "yaml"],
  ["application/toml", "ini"], ["text/x-ini", "ini"], ["application/sql", "sql"], ["text/x-sql", "sql"],
  ["text/css", "css"], ["application/xml", "xml"], ["text/xml", "xml"], ["text/x-diff", "diff"],
  ["text/x-go", "go"], ["text/x-python", "python"], ["text/rust", "rust"], ["text/x-rust", "rust"],
]);

export function normalizeArtifactMediaType(mediaType: string): string {
  return mediaType.split(";", 1)[0]?.trim().toLowerCase() ?? "";
}

export function getArtifactPreviewFormat(filename: string, mediaType: string, sizeBytes: number): ArtifactPreviewFormat | undefined {
  const extension = filename.match(/\.([^.]+)$/)?.[1]?.toLowerCase() ?? "";
  const mime = normalizeArtifactMediaType(mediaType);
  if (mime === "image/svg+xml") return { kind: "svg" };
  if (mime === "text/html" || mime === "application/xhtml+xml") return { kind: "html" };
  if (extension === "svg") return { kind: "svg" };
  if (extension === "html" || extension === "htm") return { kind: "html" };
  if (isArtifactPreviewMediaType(mediaType)) {
    return sizeBytes >= 0 && sizeBytes <= maxBitmapBytes ? { kind: "bitmap", mediaType } : undefined;
  }
  const declared = formatsByMediaType.get(mime);
  if (declared) return declared;

  const inferred = formatsByMediaType.get(mediaTypesByExtension.get(extension) ?? "");
  const mediaLanguage = codeLanguagesByMediaType.get(mime);
  const language = mediaLanguage ?? codeLanguagesByExtension.get(extension);
  const source = language ? { kind: "text", language } as const : { kind: "text" } as const;
  // Mind sends non-bitmap downloads as generic attachments and may report Markdown as plain text.
  if (!mime || mime === "application/octet-stream") {
    return inferred ?? (language || extension === "txt" || extension === "log" || extension === "typ" ? source : undefined);
  }
  if (mime === "text/plain" && inferred && !("mediaType" in inferred)) return inferred;
  if (mime.startsWith("text/") || mediaLanguage) return source;
}

export function artifactSVGDocument(svg: string): string {
  return `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  body { margin: 0; min-height: 100vh; display: grid; place-items: center; }
  body > svg { display: block; max-width: 100%; max-height: 100vh; }
</style>
</head>
<body>${svg}</body>
</html>`;
}

export async function readArtifactPreviewText(blob: Blob): Promise<{ text: string; truncated: boolean } | undefined> {
  const bytes = new Uint8Array(await blob.slice(0, maxTextBytes).arrayBuffer());
  if (bytes.subarray(0, binaryProbeBytes).includes(0)) return undefined;
  const truncated = blob.size > maxTextBytes;
  // Streaming decode keeps a cut-off trailing UTF-8 sequence out of the preview.
  return { text: new TextDecoder().decode(bytes, { stream: truncated }), truncated };
}

export function prettyArtifactJSON(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

export async function hasArtifactPDFSignature(blob: Blob): Promise<boolean> {
  const header = await blob.slice(0, 5).arrayBuffer();
  return new TextDecoder().decode(header) === "%PDF-";
}

export function parseArtifactTable(text: string, delimiter: "," | "\t", inputTruncated = false): { rows: string[][]; truncated: boolean } {
  const rows: string[][] = [];
  let row: string[] = [];
  let fieldStart = 0;
  let inQuotes = false;
  let closingQuote: number | undefined;
  let truncated = inputTruncated;

  function endField(end: number) {
    if (row.length === maxTableColumns) {
      truncated = true;
    } else if (text[fieldStart] === '"') {
      const content = text.slice(fieldStart + 1, closingQuote ?? end).replaceAll('""', '"');
      row.push(closingQuote === undefined ? content : content + text.slice(closingQuote + 1, end));
    } else {
      row.push(text.slice(fieldStart, end));
    }
    closingQuote = undefined;
  }

  for (let i = 0; i < text.length; i++) {
    const character = text[i];
    if (inQuotes) {
      if (character === '"') {
        if (text[i + 1] === '"') {
          i++;
        } else {
          inQuotes = false;
          closingQuote = i;
        }
      }
    } else if (i === fieldStart && character === '"') {
      inQuotes = true;
    } else if (character === delimiter) {
      endField(i);
      fieldStart = i + 1;
    } else if (character === "\r" || character === "\n") {
      endField(i);
      if (character === "\r" && text[i + 1] === "\n") i++;
      fieldStart = i + 1;
      rows.push(row);
      if (rows.length === maxTableRows) return { rows, truncated: truncated || fieldStart < text.length };
      row = [];
    }
  }

  if (!inputTruncated && (fieldStart < text.length || row.length > 0)) {
    endField(text.length);
    rows.push(row);
  }
  return { rows, truncated };
}
