import type { LanguageFn } from "highlight.js";
import hljs from "highlight.js/lib/core";
import bash from "highlight.js/lib/languages/bash";
import css from "highlight.js/lib/languages/css";
import diff from "highlight.js/lib/languages/diff";
import go from "highlight.js/lib/languages/go";
import ini from "highlight.js/lib/languages/ini";
import javascript from "highlight.js/lib/languages/javascript";
import json from "highlight.js/lib/languages/json";
import markdown from "highlight.js/lib/languages/markdown";
import python from "highlight.js/lib/languages/python";
import rust from "highlight.js/lib/languages/rust";
import sql from "highlight.js/lib/languages/sql";
import typescript from "highlight.js/lib/languages/typescript";
import xml from "highlight.js/lib/languages/xml";
import yaml from "highlight.js/lib/languages/yaml";
import type { ArtifactSourceLanguage } from "./artifactPreviewFormats";
import "./HighlightedArtifactSource.css";

const languages: Record<ArtifactSourceLanguage, LanguageFn> = {
  bash, css, diff, go, ini, javascript, json, markdown, python, rust, sql, typescript, xml, yaml,
};
for (const [name, grammar] of Object.entries(languages)) hljs.registerLanguage(name, grammar);

export default function HighlightedArtifactSource({ source, language }: { source: string; language: ArtifactSourceLanguage }) {
  const markup = hljs.highlight(source, { language }).value;
  // Highlight.js escapes source text and generates its own token spans.
  return <code className={`hljs language-${language}`} dangerouslySetInnerHTML={{ __html: markup }} />;
}
