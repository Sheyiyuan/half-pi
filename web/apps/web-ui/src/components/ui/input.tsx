import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const Input = forwardRef<HTMLInputElement, ComponentPropsWithoutRef<"input">>(function Input(
  { className, ...props }, ref,
) {
  return <input ref={ref} className={cn(
    "min-h-9 w-full min-w-0 rounded-sm border border-hp-border-strong bg-hp-canvas px-2.5 py-1.5 text-foreground placeholder:text-muted-foreground focus-visible:shadow-[var(--hp-focus-ring)] aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-60 read-only:bg-muted max-md:min-h-11",
    className,
  )} {...props} />;
});
