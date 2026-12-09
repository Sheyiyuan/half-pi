import * as Primitive from "@radix-ui/react-dialog";
import { forwardRef, useState, type ComponentProps, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const DialogOverlay = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Overlay>>(
  function DialogOverlay({ className, ...props }, ref) {
    return <Primitive.Overlay ref={ref} className={cn("fixed inset-0 z-40 bg-[var(--hp-bg-overlay)]", className)} {...props} />;
  },
);

type ContentProps = ComponentPropsWithoutRef<typeof Primitive.Content>;

export type DialogSurfaceProps = ContentProps & {
  container?: ComponentProps<typeof Primitive.Portal>["container"];
  showOverlay?: boolean;
};

export const DialogSurface = forwardRef<HTMLDivElement, DialogSurfaceProps>(function DialogSurface(
  { container, forceMount, showOverlay = true, ...props }, ref,
) {
  return <Primitive.Portal container={container} forceMount={forceMount}>
    {showOverlay && <DialogOverlay />}
    <FocusContent ref={ref} forceMount={forceMount} {...props} />
  </Primitive.Portal>;
});

const FocusContent = forwardRef<HTMLDivElement, ContentProps>(function FocusContent(
  { className, onOpenAutoFocus, onCloseAutoFocus, "aria-label": label, ...props }, ref,
) {
  // A portal mounts this component for each opening, before any of its children can autofocus.
  const [opener] = useState(() => typeof document === "undefined" ? null : document.activeElement);
  return <Primitive.Content
    ref={ref}
    aria-label={label ?? "对话框"}
    className={cn("fixed z-40 min-w-0 border border-hp-border-strong bg-popover text-popover-foreground shadow-lg", className)}
    onOpenAutoFocus={event => {
      onOpenAutoFocus?.(event);
      if (event.defaultPrevented || !(event.target instanceof HTMLElement)) return;
      const initial = event.target.querySelector<HTMLElement>("[data-initial-focus]");
      if (initial) {
        initial.focus({ preventScroll: true });
        if (initial === initial.ownerDocument.activeElement) event.preventDefault();
      }
    }}
    onCloseAutoFocus={event => {
      if (onCloseAutoFocus) {
        onCloseAutoFocus(event);
      } else if (opener instanceof HTMLElement && opener.isConnected && opener !== opener.ownerDocument.body) {
        event.preventDefault();
        opener.focus({ preventScroll: true });
      }
    }}
    {...props}
  />;
});
