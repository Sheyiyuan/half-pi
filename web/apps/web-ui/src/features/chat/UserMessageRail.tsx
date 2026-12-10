import { memo, useLayoutEffect, useRef } from "react";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";

export interface UserMessageJump {
  index: number;
  seq: number;
  preview: string;
  replyPreview?: string;
}

export const UserMessageRail = memo(function UserMessageRail({ messages, active, onJump }: {
  messages: readonly UserMessageJump[];
  active?: number;
  onJump: (index: number) => void;
}) {
  const rail = useRef<HTMLOListElement>(null);
  useLayoutEffect(() => {
    const list = rail.current;
    const button = list?.querySelector('[aria-current="location"]');
    if (!list || !button) return;
    const viewport = list.getBoundingClientRect();
    const marker = button.getBoundingClientRect();
    if (marker.top < viewport.top) list.scrollTop += marker.top - viewport.top;
    else if (marker.bottom > viewport.bottom) list.scrollTop += marker.bottom - viewport.bottom;
  }, [active, messages.length]);

  if (!messages.length) return null;
  return <nav aria-label="跳转到用户消息" className="absolute inset-y-0 end-2 z-10 hidden w-5 items-center py-6 md:flex">
    <TooltipProvider delayDuration={220}>
      <ol ref={rail} className="max-h-full w-full overflow-y-auto [scrollbar-width:none]">
        {messages.map(({ index, seq, preview, replyPreview }, ordinal) => {
          const name = `第 ${ordinal + 1} 条用户消息`;
          return <li key={seq}>
            <Tooltip>
              <TooltipTrigger asChild>
                <button type="button" aria-label={name} aria-current={active === seq ? "location" : undefined}
                  className="group flex h-4.5 w-full items-center justify-end rounded-sm pe-0.5 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-hp-accent"
                  onClick={() => onJump(index)}>
                  <span className="h-0.5 w-2 rounded-full bg-hp-text-muted opacity-40 transition-[width,height,opacity,background-color] group-hover:w-3.5 group-hover:opacity-90 group-focus-visible:w-3.5 group-focus-visible:opacity-100 group-aria-[current=location]:h-1 group-aria-[current=location]:w-3.5 group-aria-[current=location]:bg-hp-accent group-aria-[current=location]:opacity-100" />
                </button>
              </TooltipTrigger>
              <TooltipContent side="left" sideOffset={8} className="grid max-w-72 gap-1">
                <div className="flex min-w-0 items-baseline gap-1.5 font-medium">
                  <span className="shrink-0 font-mono text-hp-accent-text">#{ordinal + 1}</span>
                  <span className="min-w-0 truncate">{preview || "用户消息"}</span>
                </div>
                {replyPreview && <span className="line-clamp-2 text-hp-text-secondary">{replyPreview}</span>}
              </TooltipContent>
            </Tooltip>
          </li>;
        })}
      </ol>
    </TooltipProvider>
  </nav>;
});
