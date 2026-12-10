import { expect, test } from "vitest";
import {
  getArtifactPreviewFormat,
  hasArtifactPDFSignature,
  parseArtifactTable,
  prettyArtifactJSON,
  readArtifactPreviewText,
} from "../components/agent/artifactPreviewFormats";

const generic = "application/octet-stream";
const maxTextBytes = 2 * 1024 * 1024;

test.each(["image/png", "image/jpeg", "image/webp", "image/gif"])("accepts authoritative bitmaps through 10 MiB (%s)", mediaType => {
  const maxBitmapBytes = 10 * 1024 * 1024;
  expect(getArtifactPreviewFormat("chart", mediaType, maxBitmapBytes)).toEqual({ kind: "bitmap", mediaType });
  expect(getArtifactPreviewFormat("chart", mediaType, maxBitmapBytes + 1)).toBeUndefined();
  expect(getArtifactPreviewFormat("chart", mediaType, -1)).toBeUndefined();
});

test.each([
  ["NOTES.MD", generic, "markdown"],
  ["notes.markdown", "text/plain; charset=utf-8", "markdown"],
  ["notes", "Text/Markdown ; charset=utf-8", "markdown"],
  ["data.json", generic, "json"],
  ["data.csv", "application/json", "json"],
  ["data.csv", generic, "csv"],
  ["data", "text/csv; charset=utf-8", "csv"],
  ["data.tsv", generic, "tsv"],
  ["data.csv", "text/tab-separated-values", "tsv"],
  ["plain", "text/plain", "text"],
  ["document.pdf", generic, "pdf"],
  ["document", "application/pdf", "pdf"],
  ["track.mp3", generic, "audio"],
  ["track.wav", generic, "audio"],
  ["track.ogg", generic, "audio"],
  ["track", "audio/mpeg", "audio"],
  ["track", "audio/wav", "audio"],
  ["track", "audio/ogg", "audio"],
  ["clip.mp4", generic, "video"],
  ["clip.webm", generic, "video"],
  ["clip", "video/mp4", "video"],
  ["clip", "video/webm", "video"],
] as const)("routes %s served as %s to %s", (filename, mediaType, kind) => {
  expect(getArtifactPreviewFormat(filename, mediaType, 1024)?.kind).toBe(kind);
});

test.each([
  ["txt", undefined], ["log", undefined], ["typ", undefined], ["py", "python"], ["go", "go"], ["rs", "rust"],
  ["ts", "typescript"], ["tsx", "typescript"], ["js", "javascript"], ["jsx", "javascript"], ["sh", "bash"],
  ["bash", "bash"], ["yaml", "yaml"], ["yml", "yaml"], ["ini", "ini"], ["toml", "ini"], ["sql", "sql"],
  ["css", "css"], ["xml", "xml"], ["diff", "diff"], ["patch", "diff"],
] as const)(
  "previews .%s served as a generic attachment with source language %s", (extension, language) => {
    expect(getArtifactPreviewFormat(`source.${extension}`, generic, 1024)).toEqual({ kind: "text", language });
  },
);

test.each([
  ["payload.svg", "image/png", "svg"],
  ["payload.html", "application/pdf", "html"],
  ["payload.htm", generic, "html"],
  ["payload.png", "image/svg+xml", "svg"],
  ["payload.md", "text/html; charset=utf-8", "html"],
  ["payload", "application/xhtml+xml", "html"],
] as const)("routes active content %s served as %s to %s", (filename, mediaType, kind) => {
  expect(getArtifactPreviewFormat(filename, mediaType, 1024)).toEqual({ kind });
});

test("uses the declared code MIME when the file has no matching extension", () => {
  expect(getArtifactPreviewFormat("query", "application/sql", 1024)).toEqual({ kind: "text", language: "sql" });
  expect(getArtifactPreviewFormat("script.txt", "application/typescript", 1024)).toEqual({ kind: "text", language: "typescript" });
});

test("does not infer safe bitmap MIME from the extension or override other declared binary types", () => {
  expect(getArtifactPreviewFormat("unknown.png", generic, 128)).toBeUndefined();
  expect(getArtifactPreviewFormat("unknown.txt", "application/zip", 128)).toBeUndefined();
  expect(getArtifactPreviewFormat("unknown.pdf", "image/tiff", 128)).toBeUndefined();
  expect(getArtifactPreviewFormat("unknown", generic, 128)).toBeUndefined();
});

test("decodes UTF-8, removes a BOM, and preserves plain text markup", async () => {
  const source = "\uFEFF你好 👋\n# Heading\n<script>alert(1)</script>";
  await expect(readArtifactPreviewText(new Blob([source]))).resolves.toEqual({ text: source.slice(1), truncated: false });
});

test("rejects a NUL byte anywhere in the first 8 KiB", async () => {
  for (const offset of [0, 8191]) {
    await expect(readArtifactPreviewText(new Blob(["x".repeat(offset), "\0rest"]))).resolves.toBeUndefined();
  }
  await expect(readArtifactPreviewText(new Blob(["x".repeat(8192), "\0rest"]))).resolves.toMatchObject({ truncated: false });
});

test("caps text at 2 MiB and drops only the incomplete UTF-8 character at the boundary", async () => {
  const prefix = "x".repeat(maxTextBytes - 2);
  await expect(readArtifactPreviewText(new Blob([prefix, "é"]))).resolves.toEqual({ text: prefix + "é", truncated: false });
  await expect(readArtifactPreviewText(new Blob([prefix, "é!"], { type: "text/plain" }))).resolves.toEqual({ text: prefix + "é", truncated: true });
  await expect(readArtifactPreviewText(new Blob([prefix, "你!"]))).resolves.toEqual({ text: prefix, truncated: true });
});

test("pretty-prints valid JSON and retains malformed JSON verbatim", () => {
  expect(prettyArtifactJSON('{"a":[1,true]}')).toBe('{\n  "a": [\n    1,\n    true\n  ]\n}');
  expect(prettyArtifactJSON("null")).toBe("null");
  expect(prettyArtifactJSON('{"a":\nfoo}')).toBe('{"a":\nfoo}');
  expect(prettyArtifactJSON("")).toBe("");
});

test("checks the PDF header regardless of the payload's declared Blob type", async () => {
  await expect(hasArtifactPDFSignature(new Blob(["%PDF-1.7\n"], { type: generic }))).resolves.toBe(true);
  await expect(hasArtifactPDFSignature(new Blob(["<html>%PDF-1.7</html>"], { type: "application/pdf" }))).resolves.toBe(false);
  await expect(hasArtifactPDFSignature(new Blob(["%PDF"]))).resolves.toBe(false);
});

test("parses RFC 4180 delimiters, escaped quotes, CRLF records and multiline quoted fields", () => {
  expect(parseArtifactTable('name,value,blank\r\n"a,b","line 1\r\nline ""2""",\r\nend,last,\r\n', ",")).toEqual({
    rows: [["name", "value", "blank"], ["a,b", 'line 1\r\nline "2"', ""], ["end", "last", ""]],
    truncated: false,
  });
});

test("parses TSV, bare LF records, final empty cells and a record without a terminator", () => {
  expect(parseArtifactTable('a\tb\n"1\t2"\t\n""\t3', "\t")).toEqual({
    rows: [["a", "b"], ["1\t2", ""], ["", "3"]],
    truncated: false,
  });
  expect(parseArtifactTable("a,", ",").rows).toEqual([["a", ""]]);
  expect(parseArtifactTable("", ",").rows).toEqual([]);
});

test("caps table dimensions at 200 rows and 50 columns and flags only omitted data", () => {
  const columns = Array.from({ length: 50 }, (_, index) => `value${index + 1}`);
  const fullRow = columns.join(",");
  const fullTable = (fullRow + "\r\n").repeat(200);
  const exact = parseArtifactTable(fullTable, ",");
  expect(exact.rows).toHaveLength(200);
  expect(exact.rows.every(cells => cells.length === 50)).toBe(true);
  expect(exact.truncated).toBe(false);

  expect(parseArtifactTable(fullRow + ',"omitted\nfield"\r\nend', ",")).toEqual({ rows: [columns, ["end"]], truncated: true });
  expect(parseArtifactTable(fullTable + "extra", ",")).toEqual({ rows: exact.rows, truncated: true });
});

test("omits a partial record when the text byte cap cuts through a field", () => {
  expect(parseArtifactTable('header,header\r\n1,2\r\n3,"cut\nrecord', ",", true)).toEqual({
    rows: [["header", "header"], ["1", "2"]],
    truncated: true,
  });
});
