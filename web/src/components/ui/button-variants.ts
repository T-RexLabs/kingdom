import { cva } from "class-variance-authority";

export const buttonVariants = cva(
  "ui-button inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md text-sm font-medium transition-[color,background-color,border-color,outline-color,text-decoration-color,fill,stroke,translate] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent disabled:pointer-events-none disabled:opacity-50 cursor-pointer",
  {
    variants: {
      variant: {
        default: "ui-button--default border border-action-border bg-action text-action-foreground hover:bg-action-hover",
        secondary: "ui-button--secondary bg-surface-raised text-foreground hover:bg-border-strong",
        outline: "ui-button--outline border border-border-strong bg-surface text-foreground hover:border-foreground",
        ghost: "ui-button--ghost text-foreground-muted hover:text-foreground hover:bg-surface-raised",
        destructive: "ui-button--destructive bg-status-failed/15 text-status-failed hover:bg-status-failed/25",
      },
      size: {
        default: "min-h-9 px-4 py-1.5",
        sm: "min-h-8 px-3 py-1.5 text-xs",
        lg: "min-h-11 px-6 py-2.5",
        icon: "min-h-9 min-w-9 p-2",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  }
);
