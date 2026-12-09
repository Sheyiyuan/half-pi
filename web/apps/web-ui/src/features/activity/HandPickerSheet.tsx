import { useState } from "react";
import { Dialog, DialogContent, DialogPortal } from "@/components/ui/dialog";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import { HandsView } from "./HandsView";

export function HandPickerSheet({ mobile, anchor, onClose }: {
  mobile: boolean;
  anchor: HTMLElement | null;
  onClose: () => void;
}) {
  const [browse, setBrowse] = useState(false);
  const container = anchor?.closest<HTMLElement>(".workbench");
  const onOpenChange = (open: boolean) => { if (!open) onClose(); };
  const restoreFocus = (event: Event) => {
    if (anchor?.isConnected) {
      event.preventDefault();
      anchor.focus({ preventScroll: true });
    }
  };
  const panelClass = "overflow-hidden [&>.activity-panel]:border-0 [&>.activity-panel]:bg-popover";
  if (mobile) {
    return <Sheet open onOpenChange={onOpenChange}>
      <SheetContent side="bottom" aria-label="切换设备" container={container}
        className={panelClass} onCloseAutoFocus={restoreFocus}>
        <HandsView picker onClose={onClose} />
      </SheetContent>
    </Sheet>;
  }

  const bounds = anchor?.getBoundingClientRect();
  return <Dialog open modal={false} onOpenChange={onOpenChange}>
    <DialogPortal container={container}>
      <div className="fixed inset-0 z-40 bg-transparent" aria-hidden="true" />
    </DialogPortal>
    <DialogContent aria-label="切换设备" container={container} showOverlay={false} onCloseAutoFocus={restoreFocus}
      className={cn("right-3 top-[58px] left-auto flex w-[min(360px,calc(100%-24px))] flex-col translate-x-0 translate-y-0 p-0", panelClass)}
      style={bounds ? {
        top: bounds.bottom + 6,
        right: Math.max(12, window.innerWidth - bounds.right),
        maxHeight: `min(85dvh, calc(100dvh - ${bounds.bottom + 18}px))`,
      } : undefined}>
      <HandsView picker={!browse} onClose={onClose} onBrowse={!browse ? () => setBrowse(true) : undefined} />
    </DialogContent>
  </Dialog>;
}
