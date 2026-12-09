import { cva, type VariantProps } from "class-variance-authority";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

export const badgeVariants = cva(
  "inline-flex min-h-[19px] min-w-5 shrink-0 items-center justify-center whitespace-nowrap rounded-sm border border-transparent px-1 text-[11px] font-semibold tabular-nums",
  {
    variants: {
      variant: {
        default: "bg-card text-card-foreground",
        secondary: "bg-secondary text-hp-text-secondary",
        accent: "bg-hp-accent-soft text-hp-accent-text",
        success: "bg-hp-success-soft text-hp-success",
        warning: "bg-hp-warning-soft text-hp-warning",
        danger: "bg-hp-danger-soft text-hp-danger",
        outline: "border-border text-foreground",
      },
    },
    defaultVariants: { variant: "default" },
  },
);

export function Badge({ className, variant, ...props }: ComponentProps<"span"> & VariantProps<typeof badgeVariants>) {
  return <span className={cn(badgeVariants({ variant }), className)} {...props} />;
}
