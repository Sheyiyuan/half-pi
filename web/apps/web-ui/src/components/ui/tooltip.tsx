import * as Primitive from "@radix-ui/react-tooltip";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const TooltipProvider = Primitive.Provider;
export const Tooltip = Primitive.Root;
export const TooltipTrigger = Primitive.Trigger;

export const TooltipContent = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Content>>(
  function TooltipContent({ className, sideOffset = 6, ...props }, ref) {
    return <Primitive.Portal>
      <Primitive.Content ref={ref} sideOffset={sideOffset} className={cn(
        "z-50 max-w-[min(18rem,var(--radix-tooltip-content-available-width))] rounded-sm border border-border bg-popover px-2 py-1 text-xs text-popover-foreground shadow-popover",
        className,
      )} {...props} />
    </Primitive.Portal>;
  },
);
