import * as Primitive from "@radix-ui/react-switch";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const Switch = forwardRef<HTMLButtonElement, ComponentPropsWithoutRef<typeof Primitive.Root>>(
  function Switch({ className, ...props }, ref) {
    return <Primitive.Root ref={ref} className={cn(
      "group inline-flex shrink-0 items-center justify-center rounded-full focus-visible:shadow-[var(--hp-focus-ring)] disabled:cursor-not-allowed disabled:opacity-60 max-md:min-h-11 max-md:min-w-11",
      className,
    )} {...props}>
      <span className="inline-flex h-5 w-9 items-center rounded-full border border-hp-border-strong bg-hp-surface-active p-0.5 transition-colors group-data-[state=checked]:border-primary group-data-[state=checked]:bg-primary">
        <Primitive.Thumb className="block size-3.5 rounded-full bg-hp-border-strong shadow-xs transition-transform data-[state=checked]:translate-x-4 data-[state=checked]:bg-primary-foreground rtl:data-[state=checked]:-translate-x-4" />
      </span>
    </Primitive.Root>;
  },
);
