import * as Primitive from "@radix-ui/react-select";
import { Check, ChevronDown, ChevronUp } from "lucide-react";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const Select = Primitive.Root;
export const SelectGroup = Primitive.Group;
export const SelectValue = Primitive.Value;

export const SelectTrigger = forwardRef<HTMLButtonElement, ComponentPropsWithoutRef<typeof Primitive.Trigger>>(
  function SelectTrigger({ className, children, ...props }, ref) {
    return <Primitive.Trigger ref={ref} className={cn(
      "inline-flex min-h-9 min-w-0 items-center justify-between gap-2 rounded-sm border border-hp-border-strong bg-hp-canvas px-2.5 py-1.5 text-foreground focus-visible:shadow-[var(--hp-focus-ring)] aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-60 data-placeholder:text-muted-foreground max-md:min-h-11 max-md:min-w-11",
      className,
    )} {...props}>
      {children}
      <Primitive.Icon asChild><ChevronDown size={16} className="shrink-0 text-hp-text-secondary" aria-hidden /></Primitive.Icon>
    </Primitive.Trigger>;
  },
);

export const SelectContent = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Content>>(
  function SelectContent({ className, children, position = "popper", sideOffset = 4, ...props }, ref) {
    return <Primitive.Portal>
      <Primitive.Content ref={ref} position={position} sideOffset={sideOffset} className={cn(
        "z-50 flex max-h-[var(--radix-select-content-available-height)] min-w-32 flex-col overflow-hidden rounded-md border border-border bg-popover text-popover-foreground shadow-popover",
        position === "popper" && "min-w-[max(8rem,var(--radix-select-trigger-width))]",
        className,
      )} {...props}>
        <Primitive.ScrollUpButton className="flex cursor-default justify-center py-1"><ChevronUp size={16} aria-hidden /></Primitive.ScrollUpButton>
        <Primitive.Viewport className="min-h-0 p-1">{children}</Primitive.Viewport>
        <Primitive.ScrollDownButton className="flex cursor-default justify-center py-1"><ChevronDown size={16} aria-hidden /></Primitive.ScrollDownButton>
      </Primitive.Content>
    </Primitive.Portal>;
  },
);

export const SelectLabel = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Label>>(
  function SelectLabel({ className, ...props }, ref) {
    return <Primitive.Label ref={ref} className={cn("px-2 py-1 text-xs font-semibold text-hp-text-secondary", className)} {...props} />;
  },
);

export const SelectItem = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Item>>(
  function SelectItem({ className, children, ...props }, ref) {
    return <Primitive.Item ref={ref} className={cn(
      "relative flex min-h-8 cursor-default items-center rounded-sm py-1 ps-2 pe-8 text-sm outline-none data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-60 max-md:min-h-11",
      className,
    )} {...props}>
      <Primitive.ItemText>{children}</Primitive.ItemText>
      <Primitive.ItemIndicator className="absolute end-2 inline-flex"><Check size={16} aria-hidden /></Primitive.ItemIndicator>
    </Primitive.Item>;
  },
);

export const SelectSeparator = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Separator>>(
  function SelectSeparator({ className, ...props }, ref) {
    return <Primitive.Separator ref={ref} className={cn("my-1 h-px bg-border", className)} {...props} />;
  },
);
