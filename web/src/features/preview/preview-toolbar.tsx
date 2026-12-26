import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** The row under the pane's header: what is shown and how to look at it. */
export function PreviewToolbar({ children }: { children: ReactNode }) {
  return <div className="flex h-11 shrink-0 items-center gap-1.5 border-b border-border px-2.5">{children}</div>;
}

export function ToolbarIconButton({ label, onClick, children }: { label: string; onClick(): void; children: ReactNode }) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      aria-label={label}
      title={label}
      onClick={onClick}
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
