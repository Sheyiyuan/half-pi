import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { cn } from "@/lib/utils";

const quiet = "border-transparent bg-transparent text-hp-text-secondary hover:not-disabled:bg-accent hover:not-disabled:text-accent-foreground";

export const buttonVariants = cva(
  "relative inline-flex shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-md border font-medium tabular-nums outline-none transition-colors focus-visible:z-10 focus-visible:shadow-[var(--hp-focus-ring)] focus-visible:outline-none disabled:cursor-default disabled:opacity-60 max-md:min-h-11 max-md:min-w-11 [&_svg]:shrink-0",
  {
    variants: {
      variant: {
        default: "border-border bg-card text-card-foreground hover:not-disabled:bg-accent",
        primary: "border-primary bg-primary text-primary-foreground hover:not-disabled:border-hp-accent-hover hover:not-disabled:bg-hp-accent-hover",
        quiet,
        ghost: quiet,
        secondary: "border-transparent bg-secondary text-secondary-foreground hover:not-disabled:bg-accent",
        destructive: "border-hp-danger bg-hp-danger-soft text-destructive hover:not-disabled:bg-hp-surface-active",
        outline: "border-hp-border-strong bg-transparent text-foreground hover:not-disabled:bg-accent",
      },
      size: {
        default: "min-h-[34px] px-2.5 py-1",
        sm: "min-h-7 px-2 py-0.5 text-sm",
        lg: "min-h-11 px-4 py-2",
        icon: "size-[34px] p-0",
        "icon-sm": "size-7 p-0",
      },
    },
    defaultVariants: { variant: "default", size: "default" },
  },
);

type ButtonProps = ComponentPropsWithoutRef<"button"> & VariantProps<typeof buttonVariants> & {
  asChild?: boolean;
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { asChild, variant, size, type, className, ...props }, ref,
) {
  const Component = asChild ? Slot : "button";
  return <Component ref={ref} type={type ?? (asChild ? undefined : "button")}
    className={cn(buttonVariants({ variant, size }), className)} {...props} />;
});
