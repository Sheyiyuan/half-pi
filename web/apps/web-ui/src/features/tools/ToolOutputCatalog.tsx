import { ToolCallCardFrame } from "@/components/agent/ToolCallCard";
import { Button } from "@/components/ui/button";
import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { DetailOverlay, useDetailAnchor } from "../../layouts/DetailOverlay";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { ready } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { ToolOutputPager } from "./ToolOutputPager";

export function ToolOutputCatalog({ conversationId, mobile, onOpenChange, scrollContainer }: {
  conversationId: string; mobile: boolean; onOpenChange?: (open: boolean) => void;
  scrollContainer: RefObject<HTMLDivElement | null>;
}) {
  const sdk = useSDK();
  const state = useFaceState();
  const read = useOperation();
  const [expanded, setExpanded] = useState(false);
  const [selected, setSelected] = useState<string>();
  const [cursor, setCursor] = useState<number>();
  const [loaded, setLoaded] = useState(false);
  const distinct = useRef(new Set<number>());
  const outputs = state.toolOutputs[conversationId];
  const available = ready(state);
  useDetailAnchor(mobile && expanded, scrollContainer.current);
  useLayoutEffect(() => {
    if (mobile && expanded) {
      onOpenChange?.(true);
      return () => { onOpenChange?.(false); };
    }
  }, [expanded, mobile, onOpenChange]);
  function page(before?: number) {
    return read.run(async () => {
      const result = await sdk.executions.listToolOutputs(conversationId, before);
      setLoaded(true);
      const next = result.next_before_seq;
      setCursor(next && !distinct.current.has(next) ? next : undefined);
      if (next) distinct.current.add(next);
    });
  }
  function close() { setExpanded(false); }
  const contents = <ToolCallCardFrame>
    <div className="flex flex-wrap items-center gap-2">
      <Button size="sm" disabled={read.busy || !available} onClick={() => {
        distinct.current.clear();
        void page();
      }}>刷新输出目录</Button>
      {cursor !== undefined && <Button size="sm" disabled={read.busy || !available}
        onClick={() => void page(cursor)}>加载更早保留输出</Button>}
    </div>
    {read.issue && <p className="text-sm text-destructive" role="status">{read.issue}</p>}
    {loaded && !outputs?.length && <p className="text-sm text-hp-text-muted">暂无可见的保留输出。</p>}
    {outputs?.map(output => <div key={output.output_id} className="grid min-w-0 gap-2">
      <Button variant="quiet" size="sm" className="justify-self-center" aria-expanded={selected === output.output_id}
        onClick={() => setSelected(selected === output.output_id ? undefined : output.output_id)}>
        消息 {output.message_seq} · <span className="tabular-nums">{output.total_bytes} B</span>
      </Button>
      {selected === output.output_id && <ToolOutputPager conversationId={conversationId} output={output} />}
    </div>)}
  </ToolCallCardFrame>;
  return <div className="grid min-w-0 gap-1.5">
    <Button variant="quiet" size="sm"
      className="min-h-6 justify-self-center rounded-full px-2.5 py-0.5 text-xs text-hp-text-muted hover:not-disabled:text-hp-text-secondary aria-expanded:bg-hp-surface-active aria-expanded:text-foreground"
      aria-expanded={expanded} disabled={!available && !expanded} onClick={() => {
        if (expanded) { close(); return; }
        setExpanded(true);
        if (!loaded) void page();
      }}>保留工具输出</Button>
    {expanded && (mobile ? <DetailOverlay title="保留工具输出" onBack={close}>{contents}</DetailOverlay> : contents)}
  </div>;
}
