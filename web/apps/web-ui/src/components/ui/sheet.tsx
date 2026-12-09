import * as Primitive from "@radix-ui/react-dialog";
import { forwardRef } from "react";
import { cn } from "@/lib/utils";
import { DialogSurface, type DialogSurfaceProps } from "./dialog-surface";

export const Sheet = Primitive.Root;
export const SheetTrigger = Primitive.Trigger;
export const SheetClose = Primitive.Close;
export const SheetPortal = Primitive.Portal;
export { DialogOverlay as SheetOverlay } from "./dialog-surface";
export {
  DialogDescription as SheetDescription, DialogFooter as SheetFooter,
  DialogHeader as SheetHeader, DialogTitle as SheetTitle,
} from "./dialog";

const sides = {
  right: "inset-y-0 right-0 h-dvh w-[min(352px,100%)] border-0 border-s",
  left: "inset-y-0 left-0 h-dvh w-[min(352px,100%)] border-0 border-e",
  bottom: "inset-x-0 bottom-0 max-h-[min(85dvh,var(--hp-viewport-height,100dvh))] rounded-t-xl border-0 border-t pb-[env(safe-area-inset-bottom)]",
  top: "inset-x-0 top-0 max-h-[min(85dvh,var(--hp-viewport-height,100dvh))] rounded-b-xl border-0 border-b pt-[env(safe-area-inset-top)]",
  full: "inset-0 h-[var(--hp-viewport-height,100dvh)] w-full border-0 pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]",
};

type SheetContentProps = DialogSurfaceProps & { side?: keyof typeof sides };

export const SheetContent = forwardRef<HTMLDivElement, SheetContentProps>(function SheetContent(
  { side = "right", className, ...props }, ref,
) {
  return <DialogSurface ref={ref} data-side={side} className={cn("flex flex-col overflow-auto", sides[side], className)} {...props} />;
});
