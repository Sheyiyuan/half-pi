import * as Primitive from "@radix-ui/react-popover";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const Popover = Primitive.Root;
export const PopoverTrigger = Primitive.Trigger;
export const PopoverAnchor = Primitive.Anchor;

export const PopoverContent = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Content>>(
  function PopoverContent({ align = "center", sideOffset = 6, className, ...props }, ref) {
    return <Primitive.Portal>
      <Primitive.Content ref={ref} align={align} sideOffset={sideOffset} className={cn(
        "z-50 max-h-[var(--radix-popover-content-available-height)] w-72 max-w-[var(--radix-popover-content-available-width)] overflow-auto rounded-md border border-border bg-popover p-3 text-popover-foreground shadow-popover",
        className,
      )} {...props} />
    </Primitive.Portal>;
  },
);
