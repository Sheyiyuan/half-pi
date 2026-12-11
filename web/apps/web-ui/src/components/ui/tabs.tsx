import * as Primitive from "@radix-ui/react-tabs";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

export const Tabs = Primitive.Root;

export const TabsList = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.List>>(
  function TabsList({ className, ...props }, ref) {
    return <Primitive.List ref={ref} className={cn("flex flex-wrap items-center gap-0.5 border-b border-border", className)} {...props} />;
  },
);

export const TabsTrigger = forwardRef<HTMLButtonElement, ComponentPropsWithoutRef<typeof Primitive.Trigger>>(
  function TabsTrigger({ className, ...props }, ref) {
    return <Primitive.Trigger ref={ref} className={cn(
      "relative inline-flex min-h-10 items-center gap-1.5 border-b-2 border-transparent px-2.5 py-1 text-sm font-medium text-hp-text-secondary outline-none hover:not-disabled:bg-accent focus-visible:z-10 focus-visible:shadow-[var(--hp-focus-ring)] focus-visible:outline-none disabled:opacity-60 data-[state=active]:border-hp-accent data-[state=active]:text-hp-accent-text max-md:min-h-11 max-md:min-w-11",
      className,
    )} {...props} />;
  },
);

export const TabsContent = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<typeof Primitive.Content>>(
  function TabsContent({ className, ...props }, ref) {
    return <Primitive.Content ref={ref} className={cn("min-w-0 outline-none focus-visible:shadow-[var(--hp-focus-ring)] focus-visible:outline-none", className)} {...props} />;
  },
);
