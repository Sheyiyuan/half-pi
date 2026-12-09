import { useLayoutEffect, useState, type ReactNode, type Ref } from "react";
import { Button } from "@/components/ui/button";
import { Sheet, SheetClose, SheetContent, SheetTitle } from "@/components/ui/sheet";
import { cn } from "@/lib/utils";

export function DetailOverlay({ title, onBack, children, scrollRef }: {
  title: string;
  onBack: () => void;
  children: ReactNode;
  scrollRef?: Ref<HTMLDivElement>;
}) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null);
  // Keep the sheet in the workbench's viewport scope and any enclosing native modal.
  return <div ref={setContainer} className="contents">
    {container && <Sheet open onOpenChange={open => { if (!open) onBack(); }}>
      <SheetContent side="full" container={container} className="top-[var(--hp-viewport-top,0px)] overflow-hidden"
        onEscapeKeyDown={event => {
          // Legacy confirmations in the sheet still own Escape while their native modal is open.
          const modal = event.target instanceof Element ? event.target.closest<HTMLDialogElement>("dialog[open]") : null;
          if (modal && container.contains(modal)) {
            event.preventDefault();
            modal.dispatchEvent(new Event("cancel", { cancelable: true }));
          }
        }}>
        <header className={cn("flex min-h-12 shrink-0 items-center gap-2.5 px-3", "border-b border-border")}>
          <SheetClose asChild><Button variant="quiet" data-initial-focus>← 返回</Button></SheetClose>
          <SheetTitle className="min-w-0 text-[15px]">{title}</SheetTitle>
        </header>
        <div ref={scrollRef} className="min-h-0 flex-1 overflow-auto overscroll-contain p-3 max-md:px-4"
          data-scroll-anchor tabIndex={-1}>{children}</div>
      </SheetContent>
    </Sheet>}
  </div>;
}

export function useDetailAnchor(open: boolean, element?: HTMLElement | null) {
  useLayoutEffect(() => {
    if (!open || !element) return;
    const top = element.scrollTop;
    return () => { element.scrollTop = top; };
  }, [open, element]);
}
