import { Button } from "@/components/ui/button";
import DOMPurify from "dompurify";
import { Copy, Check } from "lucide-react";
import { Marked } from "marked";
import { createElement, memo, useState, type ReactNode } from "react";
import { displayText } from "../sdk/presentation";

const markdown = new Marked({ renderer: { html: () => "" } });
const tags = [
  "a", "blockquote", "br", "code", "del", "em", "h1", "h2", "h3", "h4", "h5", "h6",
  "hr", "li", "ol", "p", "pre", "strong", "table", "tbody", "td", "th", "thead", "tr", "ul",
];
const tableContainerTags = new Set(["table", "thead", "tbody", "tfoot", "tr"]);
const safeProtocol = /^(?:https?:|mailto:)/i;

export const SafeMarkdown = memo(function SafeMarkdown({ content }: { content: string }) {
  const html = markdown.parse(displayText(content), { async: false });
  const fragment = DOMPurify.sanitize(html, {
    ALLOWED_TAGS: tags,
    ALLOWED_ATTR: ["href", "class", "start"],
    ALLOWED_URI_REGEXP: safeProtocol,
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
    RETURN_DOM_FRAGMENT: true,
  });
  return <div className="markdown min-w-0">{fragment && renderChildren(fragment)}</div>;
});

function renderChildren(node: Node): ReactNode[] {
  const skipTableWhitespace = node instanceof Element && tableContainerTags.has(node.localName);
  return Array.from(node.childNodes, (child, key) => {
    if (skipTableWhitespace && child.nodeType === Node.TEXT_NODE && child.textContent?.trim() === "") return null;
    return renderNode(child, key);
  });
}

function renderNode(node: Node, key: number): ReactNode {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent;
  if (!(node instanceof Element)) return null;
  const tag = node.localName;
  if (tag === "pre") {
    const code = node.querySelector("code");
    const language = code?.getAttribute("class")?.match(/^language-([\w+#.-]{1,32})$/)?.[1];
    return <CodeBlock key={key} code={code?.textContent ?? ""} language={language} />;
  }
  if (tag === "a") {
    const href = node.getAttribute("href");
    return href && safeProtocol.test(href)
      ? <a key={key} href={href} target="_blank" rel="noopener noreferrer">{renderChildren(node)}</a>
      : <span key={key}>{renderChildren(node)}</span>;
  }
  const start = tag === "ol" ? node.getAttribute("start") : null;
  if (tag === "br" || tag === "hr") return createElement(tag, { key });
  return createElement(tag, { key, ...(start === null ? {} : { start: Number(start) }) }, renderChildren(node));
}

function CodeBlock({ code, language }: { code: string; language?: string }) {
  const [status, setStatus] = useState<"idle" | "copied" | "failed">("idle");

  async function copy() {
    try {
      await navigator.clipboard.writeText(code);
      setStatus("copied");
    } catch {
      setStatus("failed");
    }
  }

  return <div className="code-block overflow-hidden rounded-lg border border-border bg-hp-code">
    <div className="flex items-center justify-between border-b border-hp-border-subtle bg-hp-sidebar ps-3 pe-1.5 py-0.5">
      <span className="font-mono text-xs text-hp-text-secondary">{language ?? "纯文本"}</span>
      <Button variant="quiet" size="sm" className="min-h-6 gap-1 px-2 py-0.5 text-xs" onClick={() => void copy()} aria-label="复制代码">
        {status === "copied" ? <Check size={13} /> : <Copy size={13} />}
        <span aria-live="polite">{status === "copied" ? "已复制" : status === "failed" ? "复制失败" : "复制"}</span>
      </Button>
    </div>
    <pre tabIndex={0} className="max-w-full overflow-auto p-3 text-[13px]/relaxed whitespace-pre"><code>{code}</code></pre>
  </div>;
}
