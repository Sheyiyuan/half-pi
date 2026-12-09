import { useState } from "react";
import { Button } from "@/components/ui/button";
import { displayText } from "../../sdk/presentation";

export function CopyText({ value, label }: { value: string; label: string }) {
  const [status, setStatus] = useState("");
  return <span className="inline-flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
    <Button variant="quiet" size="sm" className="max-w-full whitespace-normal" onClick={() => {
      const clipboard = navigator.clipboard;
      if (!clipboard) { setStatus("无法复制"); return; }
      void clipboard.writeText(displayText(value)).then(() => setStatus("已复制"), () => setStatus("无法复制"));
    }}>{label}</Button>
    <span role="status">{status}</span>
  </span>;
}

export function Warnings({ warnings }: { warnings?: readonly string[] | null }) {
  const items = [...new Set(warnings ?? [])];
  return items.length > 0 && <ul className="list-disc ps-5 text-sm text-hp-warning wrap-anywhere" aria-label="扫描提示">
    {items.map(item => <li key={item}>{displayText(item)}</li>)}
  </ul>;
}
