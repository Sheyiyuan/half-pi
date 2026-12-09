import * as Primitive from "@radix-ui/react-dialog";
import { forwardRef, type ComponentProps, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";
import { DialogSurface, type DialogSurfaceProps } from "./dialog-surface";

export const Dialog = Primitive.Root;
export const DialogTrigger = Primitive.Trigger;
export const DialogPortal = Primitive.Portal;
export const DialogClose = Primitive.Close;
export { DialogOverlay } from "./dialog-surface";

export const DialogContent = forwardRef<HTMLDivElement, DialogSurfaceProps>(function DialogContent(
  { className, ...props }, ref,
) {
  return <DialogSurface ref={ref} className={cn(
    "top-1/2 left-1/2 max-h-[min(85dvh,var(--hp-viewport-height,100dvh))] w-[min(440px,calc(100%-24px))] -translate-x-1/2 -translate-y-1/2 overflow-auto rounded-lg p-4",
    className,
  )} {...props} />;
});

export function DialogHeader({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex flex-col gap-1.5", className)} {...props} />;
}

export function DialogFooter({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex flex-wrap items-center justify-end gap-2", className)} {...props} />;
}

export const DialogTitle = forwardRef<HTMLHeadingElement, ComponentPropsWithoutRef<typeof Primitive.Title>>(
  function DialogTitle({ className, ...props }, ref) {
    return <Primitive.Title ref={ref} className={cn("text-base font-semibold text-foreground", className)} {...props} />;
  },
);

export const DialogDescription = forwardRef<HTMLParagraphElement, ComponentPropsWithoutRef<typeof Primitive.Description>>(
  function DialogDescription({ className, ...props }, ref) {
    return <Primitive.Description ref={ref} className={cn("text-sm text-hp-text-secondary", className)} {...props} />;
  },
);
