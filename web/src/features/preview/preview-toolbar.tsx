import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * The row under the pane's header: what is shown and how to look at it. Its
 * controls can tell how wide the row is, so a narrow pane keeps what matters.
 */
export function PreviewToolbar({ children }: { children: ReactNode }) {
  return (
    <div className="@container shrink-0 border-b border-border">
      <div className="flex h-11 items-center gap-1.5 px-2.5">{children}</div>
    </div>
  );
}

export function ToolbarIconButton({
  label,
  onClick,
  disabled,
  children,
}: {
  label: string;
  onClick(): void;
  disabled?: boolean;
  children: ReactNode;
}) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      aria-label={label}
      title={label}
      onClick={onClick}
      disabled={disabled}
      className="min-h-8 min-w-8 shrink-0 p-1.5"
    >
      {children}
    </Button>
  );
}

/** Marks something published during this visit that the pane hasn't shown yet. */
export function UnseenDot({ className }: { className?: string }) {
  return (
    <span className={cn("h-2 w-2 shrink-0 rounded-full bg-accent", className)}>
      <span className="sr-only">New version</span>
    </span>
  );
}
