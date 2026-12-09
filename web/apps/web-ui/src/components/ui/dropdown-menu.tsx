import * as Primitive from "@radix-ui/react-dropdown-menu";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const DropdownMenu = Primitive.Root;
export const DropdownMenuTrigger = Primitive.Trigger;
export const DropdownMenuGroup = Primitive.Group;
export const DropdownMenuPortal = Primitive.Portal;

export const DropdownMenuContent = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Content>>(
  function DropdownMenuContent({ className, sideOffset = 4, ...props }, ref) {
    return <Primitive.Portal>
      <Primitive.Content ref={ref} sideOffset={sideOffset} className={cn(
        "z-50 max-h-[var(--radix-dropdown-menu-content-available-height)] min-w-32 overflow-auto rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-popover",
        className,
      )} {...props} />
    </Primitive.Portal>;
  },
);

export const DropdownMenuItem = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Item>>(
  function DropdownMenuItem({ className, ...props }, ref) {
    return <Primitive.Item ref={ref} className={cn(
      "flex min-h-8 cursor-default items-center gap-2 rounded-sm px-2 py-1 text-sm outline-none data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-60 max-md:min-h-11",
      className,
    )} {...props} />;
  },
);

export const DropdownMenuLabel = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Label>>(
  function DropdownMenuLabel({ className, ...props }, ref) {
    return <Primitive.Label ref={ref} className={cn("px-2 py-1 text-xs font-semibold text-hp-text-secondary", className)} {...props} />;
  },
);

export const DropdownMenuSeparator = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Separator>>(
  function DropdownMenuSeparator({ className, ...props }, ref) {
    return <Primitive.Separator ref={ref} className={cn("my-1 h-px bg-border", className)} {...props} />;
  },
);
